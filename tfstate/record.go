package tfstate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
)

// Kind discriminates the record types emitted by Records.
type Kind string

// Record kinds. The string values are what appears in the "kind" field.
const (
	KindMeta     Kind = "meta"
	KindResource Kind = "resource"
	KindOutput   Kind = "output"
)

// Record is one flattened line of output. Exactly one of Meta, Resource or
// Output is non-nil, matching Kind.
type Record struct {
	Kind     Kind
	Meta     *MetaRecord
	Resource *ResourceRecord
	Output   *OutputRecord
}

// MetaRecord summarises the state file. The counts describe the whole state,
// not the filtered record stream.
type MetaRecord struct {
	FormatVersion    uint64 `json:"format_version"`
	TerraformVersion string `json:"terraform_version"`
	Serial           uint64 `json:"serial"`
	Lineage          string `json:"lineage"`
	ResourceCount    int    `json:"resource_count"`
	InstanceCount    int    `json:"instance_count"`
	OutputCount      int    `json:"output_count"`
}

// ResourceRecord is one resource instance.
type ResourceRecord struct {
	// Address is the full instance address, for example
	// module.vpc.aws_subnet.private[0] or data.aws_ami.ubuntu.
	Address string `json:"address"`
	// Module is the module path, empty for the root module.
	Module string `json:"module,omitempty"`
	Mode   string `json:"mode"`
	Type   string `json:"type"`
	Name   string `json:"name"`
	// IndexKey is nil, an int or a string.
	IndexKey any      `json:"index_key,omitempty"`
	Provider Provider `json:"provider"`
	// SchemaVersion is the provider schema version of the attributes.
	SchemaVersion uint64 `json:"schema_version"`
	// Status is "tainted" when the instance is tainted, otherwise omitted.
	Status string `json:"status,omitempty"`
	// Attributes is the instance attributes object as stored, with sensitive
	// leaves replaced by RedactedValue unless Options.IncludeSensitive is
	// set. Keys are never renamed. Numbers are json.Number so large values
	// round-trip exactly.
	Attributes map[string]any `json:"attributes"`
	// SensitivePaths lists the dotted paths that are sensitive, whether or
	// not they were redacted.
	SensitivePaths []string `json:"sensitive_paths,omitempty"`
	Dependencies   []string `json:"dependencies,omitempty"`
}

// OutputRecord is one root module output.
type OutputRecord struct {
	Name string `json:"name"`
	// Value is the output value, or RedactedValue when the output is
	// sensitive and Options.IncludeSensitive is not set.
	Value any `json:"value"`
	// Type is the raw type constraint as stored in state.
	Type      json.RawMessage `json:"type,omitempty"`
	Sensitive bool            `json:"sensitive"`
}

// MarshalJSON emits the record as a single object with "kind" first followed
// by the fields of the active payload.
func (r Record) MarshalJSON() ([]byte, error) {
	var payload any
	switch r.Kind {
	case KindMeta:
		payload = r.Meta
	case KindResource:
		payload = r.Resource
	case KindOutput:
		payload = r.Output
	default:
		return nil, fmt.Errorf("record has unknown kind %q", r.Kind)
	}
	if isNilPointer(payload) {
		return nil, fmt.Errorf("record of kind %q has no payload", r.Kind)
	}
	body, err := marshalNoEscape(payload)
	if err != nil {
		return nil, err
	}
	body = bytes.TrimSpace(body)
	var b bytes.Buffer
	b.Grow(len(body) + 24)
	b.WriteString(`{"kind":`)
	b.WriteString(`"` + string(r.Kind) + `"`)
	if len(body) > 2 {
		b.WriteByte(',')
		b.Write(body[1:])
	} else {
		b.WriteByte('}')
	}
	return b.Bytes(), nil
}

// UnmarshalJSON decodes a record previously produced by MarshalJSON, so that
// consumers reading JSONL can round-trip through the same type.
func (r *Record) UnmarshalJSON(data []byte) error {
	var head struct {
		Kind Kind `json:"kind"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	*r = Record{Kind: head.Kind}
	switch head.Kind {
	case KindMeta:
		r.Meta = &MetaRecord{}
		return dec.Decode(r.Meta)
	case KindResource:
		r.Resource = &ResourceRecord{}
		if err := dec.Decode(r.Resource); err != nil {
			return err
		}
		// index_key decodes as json.Number; normalise to int.
		if n, ok := r.Resource.IndexKey.(json.Number); ok {
			i, err := n.Int64()
			if err != nil {
				return fmt.Errorf("index_key: %w", err)
			}
			r.Resource.IndexKey = int(i)
		}
		return nil
	case KindOutput:
		r.Output = &OutputRecord{}
		return dec.Decode(r.Output)
	default:
		return fmt.Errorf("unknown record kind %q", head.Kind)
	}
}

func isNilPointer(v any) bool {
	switch p := v.(type) {
	case *MetaRecord:
		return p == nil
	case *ResourceRecord:
		return p == nil
	case *OutputRecord:
		return p == nil
	}
	return v == nil
}

// marshalNoEscape marshals without HTML escaping so that RedactedValue and
// attribute values containing <, > or & are emitted verbatim.
func marshalNoEscape(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Records iterates the flattened records of s in a stable order: one meta
// record, then resource instances in state order, then outputs sorted by
// name. opts controls filtering and redaction. Iteration yields an error
// instead of a record when an instance's attributes cannot be decoded.
func (s *State) Records(opts Options) iter.Seq2[Record, error] {
	return func(yield func(Record, error) bool) {
		f, err := opts.compile()
		if err != nil {
			yield(Record{}, err)
			return
		}
		if f.wantKind(KindMeta) {
			if !yield(Record{Kind: KindMeta, Meta: s.meta()}, nil) {
				return
			}
		}
		if f.wantKind(KindResource) {
			for i := range s.Resources {
				res := &s.Resources[i]
				if !f.wantMode(res.Mode) || !f.wantType(res.Type) {
					continue
				}
				for j := range res.Instances {
					inst := &res.Instances[j]
					addr := formatAddress(res.Module, res.Mode, res.Type, res.Name, inst.IndexKey)
					if !f.wantAddress(addr) {
						continue
					}
					rec, err := buildResourceRecord(res, inst, addr, opts.IncludeSensitive)
					if err != nil {
						err = fmt.Errorf("%s: %w", addr, err)
						if !yield(Record{}, err) {
							return
						}
						continue
					}
					if !yield(Record{Kind: KindResource, Resource: rec}, nil) {
						return
					}
				}
			}
		}
		if f.wantKind(KindOutput) {
			for i := range s.Outputs {
				rec, err := buildOutputRecord(&s.Outputs[i], opts.IncludeSensitive)
				if err != nil {
					err = fmt.Errorf("output %s: %w", s.Outputs[i].Name, err)
					if !yield(Record{}, err) {
						return
					}
					continue
				}
				if !yield(Record{Kind: KindOutput, Output: rec}, nil) {
					return
				}
			}
		}
	}
}

func (s *State) meta() *MetaRecord {
	m := &MetaRecord{
		FormatVersion:    s.FormatVersion,
		TerraformVersion: s.TerraformVersion,
		Serial:           s.Serial,
		Lineage:          s.Lineage,
		ResourceCount:    len(s.Resources),
		OutputCount:      len(s.Outputs),
	}
	for i := range s.Resources {
		m.InstanceCount += len(s.Resources[i].Instances)
	}
	return m
}

func buildResourceRecord(res *Resource, inst *Instance, addr string, includeSensitive bool) (*ResourceRecord, error) {
	attrs, err := decodeAttributes(inst)
	if err != nil {
		return nil, err
	}
	rec := &ResourceRecord{
		Address:       addr,
		Module:        res.Module,
		Mode:          res.Mode,
		Type:          res.Type,
		Name:          res.Name,
		IndexKey:      inst.IndexKey,
		Provider:      ParseProvider(res.Provider),
		SchemaVersion: inst.SchemaVersion,
		Status:        inst.Status,
		Attributes:    attrs,
	}
	if len(inst.SensitiveAttributes) > 0 {
		rec.SensitivePaths = make([]string, 0, len(inst.SensitiveAttributes))
		for _, p := range inst.SensitiveAttributes {
			rec.SensitivePaths = append(rec.SensitivePaths, p.String())
			if !includeSensitive {
				redact(attrs, p)
			}
		}
	}
	if len(inst.Dependencies) > 0 {
		rec.Dependencies = append([]string(nil), inst.Dependencies...)
	}
	return rec, nil
}

// decodeAttributes returns a fresh decoded copy of the instance attributes so
// that redaction never mutates the parsed State and repeated calls to
// Records are independent. Numbers decode as json.Number.
func decodeAttributes(inst *Instance) (map[string]any, error) {
	if inst.Attributes == nil {
		if inst.AttributesFlat == nil {
			return map[string]any{}, nil
		}
		m := make(map[string]any, len(inst.AttributesFlat))
		for k, v := range inst.AttributesFlat {
			m[k] = v
		}
		return m, nil
	}
	dec := json.NewDecoder(bytes.NewReader(inst.Attributes))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("decoding attributes: %w", err)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

func buildOutputRecord(out *Output, includeSensitive bool) (*OutputRecord, error) {
	rec := &OutputRecord{
		Name:      out.Name,
		Type:      out.Type,
		Sensitive: out.Sensitive,
	}
	if out.Sensitive && !includeSensitive {
		rec.Value = RedactedValue
		return rec, nil
	}
	if len(out.Value) == 0 {
		return rec, nil
	}
	dec := json.NewDecoder(bytes.NewReader(out.Value))
	dec.UseNumber()
	if err := dec.Decode(&rec.Value); err != nil {
		return nil, fmt.Errorf("decoding value: %w", err)
	}
	return rec, nil
}

// Stream parses r and calls emit for each record. It stops at the first
// error, whether from parsing, from emit, or from ctx being cancelled, and
// returns it.
//
// The current implementation buffers the whole state before emitting; the
// signature is stable so a token-streaming decoder can replace it later
// without an API change.
func Stream(ctx context.Context, r io.Reader, opts Options, emit func(Record) error) error {
	if emit == nil {
		return errors.New("tfstate: Stream requires a non-nil emit function")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	st, err := Parse(r)
	if err != nil {
		return err
	}
	for rec, err := range st.Records(opts) {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := emit(rec); err != nil {
			return err
		}
	}
	return nil
}
