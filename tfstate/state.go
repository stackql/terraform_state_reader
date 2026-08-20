// Package tfstate reads Terraform and OpenTofu state (format version 4) and
// emits a flattened, normalised view of it as records.
//
// The package is stdlib only, never opens files or sockets itself, and parses
// the raw state JSON rather than shelling out to a binary. Input arrives as
// an io.Reader and the caller decides where the bytes come from.
package tfstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// SupportedFormatVersion is the only state format version this package reads.
const SupportedFormatVersion = 4

// State is a parsed v4 state file. Resources and Outputs are the typed
// top-level collections; use Records for the flattened view.
type State struct {
	FormatVersion    uint64
	TerraformVersion string
	Serial           uint64
	Lineage          string
	Resources        []Resource
	Outputs          []Output
}

// Resource is one entry of the v4 resources array, which groups all instances
// of a single resource block.
type Resource struct {
	// Module is the module path, for example "module.vpc" or
	// "module.a.module.b". Empty for the root module.
	Module string
	// Mode is "managed" or "data".
	Mode string
	// Type is the resource type, for example "aws_subnet".
	Type string
	// Name is the resource's local name.
	Name string
	// Provider is the raw provider configuration address as written in state.
	Provider string
	// Each is "list" or "map" when the resource uses count or for_each,
	// otherwise empty.
	Each string
	// Instances holds the instance objects for this resource.
	Instances []Instance
}

// Instance is one instance of a resource, for example a single element of a
// count or for_each.
type Instance struct {
	// IndexKey is nil for single instances, an int for count and a string
	// for for_each.
	IndexKey any
	// Status is "tainted" when set, otherwise empty.
	Status string
	// SchemaVersion is the provider schema version the attributes were
	// written with.
	SchemaVersion uint64
	// Attributes is the raw JSON attributes object. It is nil when the
	// instance uses the legacy flatmap encoding (see AttributesFlat).
	Attributes json.RawMessage
	// AttributesFlat holds the legacy flatmap attributes for instances that
	// have not been upgraded from Terraform 0.11. Usually nil.
	AttributesFlat map[string]string
	// SensitiveAttributes lists the paths within Attributes that the
	// provider or configuration marked sensitive.
	SensitiveAttributes []SensitivePath
	// Dependencies lists the addresses this instance depends on.
	Dependencies []string
	// CreateBeforeDestroy mirrors the lifecycle flag stored in state.
	CreateBeforeDestroy bool
}

// Output is a root module output value.
type Output struct {
	Name string
	// Value is the raw JSON value.
	Value json.RawMessage
	// Type is the raw JSON type constraint, for example "string" or
	// ["list","string"].
	Type      json.RawMessage
	Sensitive bool
}

// The raw v4 wire structures. These are decoded and then converted to the
// exported types so that the exported surface is not tied to the JSON shape.
type rawState struct {
	Version          json.RawMessage      `json:"version"`
	TerraformVersion string               `json:"terraform_version"`
	Serial           json.Number          `json:"serial"`
	Lineage          string               `json:"lineage"`
	Outputs          map[string]rawOutput `json:"outputs"`
	Resources        []rawResource        `json:"resources"`
	EncryptedData    json.RawMessage      `json:"encrypted_data"`
}

type rawOutput struct {
	Value     json.RawMessage `json:"value"`
	Type      json.RawMessage `json:"type"`
	Sensitive bool            `json:"sensitive"`
}

type rawResource struct {
	Module    string        `json:"module"`
	Mode      string        `json:"mode"`
	Type      string        `json:"type"`
	Name      string        `json:"name"`
	Provider  string        `json:"provider"`
	Each      string        `json:"each"`
	Instances []rawInstance `json:"instances"`
}

type rawInstance struct {
	IndexKey            json.RawMessage   `json:"index_key"`
	Status              string            `json:"status"`
	SchemaVersion       json.Number       `json:"schema_version"`
	Attributes          json.RawMessage   `json:"attributes"`
	AttributesFlat      map[string]string `json:"attributes_flat"`
	SensitiveAttributes []json.RawMessage `json:"sensitive_attributes"`
	Dependencies        []string          `json:"dependencies"`
	CreateBeforeDestroy bool              `json:"create_before_destroy"`
}

// Parse reads an entire v4 state from r into memory and returns it.
//
// It returns ErrNotTerraformState when the input is not a state-shaped JSON
// object, ErrEncryptedState for OpenTofu encrypted state, and
// ErrUnsupportedVersion for any format version other than 4. All errors are
// wrapped with context and can be tested with errors.Is.
func Parse(r io.Reader) (*State, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("reading state: %w", err)
	}
	return parseBytes(data)
}

func parseBytes(data []byte) (*State, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: input is empty", ErrNotTerraformState)
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: input is not a JSON object", ErrNotTerraformState)
	}

	var raw rawState
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		// A decode error anywhere means no field can be trusted, including
		// the version, so classify the whole input as not-state.
		return nil, fmt.Errorf("%w: %w", ErrNotTerraformState, err)
	}
	if err := ensureEOF(dec); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotTerraformState, err)
	}

	if len(raw.EncryptedData) > 0 && !bytes.Equal(raw.EncryptedData, []byte("null")) {
		return nil, fmt.Errorf("%w: encrypted_data is present", ErrEncryptedState)
	}
	rawVersion := bytes.TrimSpace(raw.Version)
	if len(rawVersion) == 0 || bytes.Equal(rawVersion, []byte("null")) {
		return nil, fmt.Errorf("%w: no top-level version field", ErrNotTerraformState)
	}
	version, err := strconv.ParseInt(string(rawVersion), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: version %s is not an integer", ErrNotTerraformState, rawVersion)
	}
	if version != SupportedFormatVersion {
		return nil, fmt.Errorf("%w: found version %d, want %d", ErrUnsupportedVersion, version, SupportedFormatVersion)
	}

	st := &State{
		FormatVersion:    uint64(version),
		TerraformVersion: raw.TerraformVersion,
		Lineage:          raw.Lineage,
	}
	if raw.Serial != "" {
		serial, err := parseUint(raw.Serial)
		if err != nil {
			return nil, fmt.Errorf("serial: %w", err)
		}
		st.Serial = serial
	}

	st.Resources = make([]Resource, 0, len(raw.Resources))
	for i, rr := range raw.Resources {
		res, err := convertResource(rr)
		if err != nil {
			return nil, fmt.Errorf("resources[%d] (%s.%s): %w", i, rr.Type, rr.Name, err)
		}
		st.Resources = append(st.Resources, res)
	}

	st.Outputs = make([]Output, 0, len(raw.Outputs))
	for name, ro := range raw.Outputs {
		st.Outputs = append(st.Outputs, Output{
			Name:      name,
			Value:     ro.Value,
			Type:      ro.Type,
			Sensitive: ro.Sensitive,
		})
	}
	// Outputs are a JSON object and therefore unordered; sort so that the
	// record stream is deterministic.
	sort.Slice(st.Outputs, func(i, j int) bool { return st.Outputs[i].Name < st.Outputs[j].Name })

	return st, nil
}

// ensureEOF rejects trailing data after the state object.
func ensureEOF(dec *json.Decoder) error {
	var extra json.RawMessage
	err := dec.Decode(&extra)
	if err == nil {
		return errors.New("unexpected data after state object")
	}
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func convertResource(rr rawResource) (Resource, error) {
	res := Resource{
		Module:   rr.Module,
		Mode:     rr.Mode,
		Type:     rr.Type,
		Name:     rr.Name,
		Provider: rr.Provider,
		Each:     rr.Each,
	}
	if res.Mode == "" {
		// Tolerate a missing mode by assuming managed, which is what the
		// upstream decoders do.
		res.Mode = ModeManaged
	}
	if res.Type == "" || res.Name == "" {
		return res, errors.New("resource has no type or name")
	}
	res.Instances = make([]Instance, 0, len(rr.Instances))
	for i, ri := range rr.Instances {
		inst, err := convertInstance(ri)
		if err != nil {
			return res, fmt.Errorf("instances[%d]: %w", i, err)
		}
		res.Instances = append(res.Instances, inst)
	}
	return res, nil
}

func convertInstance(ri rawInstance) (Instance, error) {
	inst := Instance{
		Status:              ri.Status,
		AttributesFlat:      ri.AttributesFlat,
		Dependencies:        ri.Dependencies,
		CreateBeforeDestroy: ri.CreateBeforeDestroy,
	}
	if ri.SchemaVersion != "" {
		v, err := parseUint(ri.SchemaVersion)
		if err != nil {
			return inst, fmt.Errorf("schema_version: %w", err)
		}
		inst.SchemaVersion = v
	}
	key, err := parseIndexKey(ri.IndexKey)
	if err != nil {
		return inst, fmt.Errorf("index_key: %w", err)
	}
	inst.IndexKey = key

	attrs := bytes.TrimSpace(ri.Attributes)
	if len(attrs) > 0 && !bytes.Equal(attrs, []byte("null")) {
		if attrs[0] != '{' {
			return inst, errors.New("attributes is not a JSON object")
		}
		inst.Attributes = attrs
	}

	for i, rp := range ri.SensitiveAttributes {
		p, err := parseSensitivePath(rp)
		if err != nil {
			return inst, fmt.Errorf("sensitive_attributes[%d]: %w", i, err)
		}
		inst.SensitiveAttributes = append(inst.SensitiveAttributes, p)
	}
	return inst, nil
}

// parseIndexKey decodes an index_key, which is absent, an integer or a
// string. Anything else is rejected.
func parseIndexKey(raw json.RawMessage) (any, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		return s, nil
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, fmt.Errorf("expected integer or string, got %s", raw)
	}
	i, err := n.Int64()
	if err != nil {
		return nil, fmt.Errorf("expected integer or string, got %s", raw)
	}
	return int(i), nil
}

func parseUint(n json.Number) (uint64, error) {
	s := n.String()
	if strings.ContainsAny(s, ".eE") {
		// Terraform never writes these as floats, but a hand-edited 1.0 is
		// harmless; anything fractional or negative is not.
		f, err := n.Float64()
		if err != nil || f < 0 || f != float64(uint64(f)) {
			return 0, fmt.Errorf("%q is not a non-negative integer", s)
		}
		return uint64(f), nil
	}
	u, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a non-negative integer", s)
	}
	return u, nil
}
