package tfstate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// SensitivePath is one entry of a v4 sensitive_attributes list: a sequence of
// steps from the root of an instance's attributes to a sensitive value.
type SensitivePath []PathStep

// PathStep is a single step in a SensitivePath. Attr steps descend into an
// object attribute; index steps descend into a list element (integer Index)
// or a map element (string Key).
type PathStep struct {
	// Attr is set for get_attr steps.
	Attr string
	// Key is set for index steps whose key is a string.
	Key string
	// Index is set for index steps whose key is an integer.
	Index int
	// IsIndex distinguishes an index step from a get_attr step, and
	// IsString distinguishes a map key from a list index.
	IsIndex  bool
	IsString bool
}

type rawPathStep struct {
	Type  string          `json:"type"`
	Value json.RawMessage `json:"value"`
}

// parseSensitivePath decodes one path from a sensitive_attributes entry. The
// wire form is a list of {"type":"get_attr"|"index","value":...} objects
// where index values are JSON numbers for lists and JSON strings for maps.
func parseSensitivePath(raw json.RawMessage) (SensitivePath, error) {
	var steps []rawPathStep
	if err := json.Unmarshal(raw, &steps); err != nil {
		return nil, fmt.Errorf("decoding path: %w", err)
	}
	path := make(SensitivePath, 0, len(steps))
	for i, rs := range steps {
		val := bytes.TrimSpace(rs.Value)
		switch rs.Type {
		case "get_attr":
			var name string
			if err := json.Unmarshal(val, &name); err != nil {
				return nil, fmt.Errorf("step %d: get_attr value is not a string: %w", i, err)
			}
			path = append(path, PathStep{Attr: name})
		case "index":
			// Index keys are cty-JSON encoded with a dynamic type, which
			// wraps the value as {"value":0,"type":"number"} or
			// {"value":"k","type":"string"}. Unwrap that form, and also
			// accept a bare number or string for robustness.
			if len(val) > 0 && val[0] == '{' {
				var wrapped struct {
					Value json.RawMessage `json:"value"`
					Type  json.RawMessage `json:"type"`
				}
				if err := json.Unmarshal(val, &wrapped); err != nil {
					return nil, fmt.Errorf("step %d: index key: %w", i, err)
				}
				val = bytes.TrimSpace(wrapped.Value)
			}
			if len(val) > 0 && val[0] == '"' {
				var key string
				if err := json.Unmarshal(val, &key); err != nil {
					return nil, fmt.Errorf("step %d: index key: %w", i, err)
				}
				path = append(path, PathStep{Key: key, IsIndex: true, IsString: true})
				continue
			}
			var n json.Number
			if err := json.Unmarshal(val, &n); err != nil {
				return nil, fmt.Errorf("step %d: index value %s is neither string nor number", i, val)
			}
			idx, err := n.Int64()
			if err != nil {
				return nil, fmt.Errorf("step %d: index value %s is not an integer", i, val)
			}
			path = append(path, PathStep{Index: int(idx), IsIndex: true})
		default:
			return nil, fmt.Errorf("step %d: unknown step type %q", i, rs.Type)
		}
	}
	return path, nil
}

// String renders the path in dotted form. Attribute steps and simple map
// keys are joined with dots, list indices render as [0], and map keys that
// are not simple identifiers render as ["key"] with JSON string escaping so
// the rendering is unambiguous.
func (p SensitivePath) String() string {
	var b strings.Builder
	for _, s := range p {
		switch {
		case !s.IsIndex:
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(s.Attr)
		case s.IsString && isSimpleKey(s.Key):
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(s.Key)
		case s.IsString:
			b.WriteByte('[')
			b.WriteString(strconv.Quote(s.Key))
			b.WriteByte(']')
		default:
			b.WriteByte('[')
			b.WriteString(strconv.Itoa(s.Index))
			b.WriteByte(']')
		}
	}
	return b.String()
}

// isSimpleKey reports whether a map key can be rendered bare after a dot
// without losing the ability to split the path back apart.
func isSimpleKey(k string) bool {
	if k == "" {
		return false
	}
	for _, r := range k {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// redact replaces the value at path within attrs with RedactedValue. attrs is
// the decoded attributes object and is modified in place.
//
// Attributes with a dynamic type (for example terraform_data.input) are
// stored as {"type":...,"value":...} wrappers that the sensitive path does
// not mention, so the walk unwraps those transparently. If a path still
// cannot be followed to its end, the deepest value that was reached is
// redacted instead: over-redacting an anomalous state is preferable to
// leaking a value that was marked sensitive. Paths that stop at a null or
// absent attribute redact nothing because there is nothing to hide.
func redact(attrs map[string]any, path SensitivePath) {
	if len(path) == 0 || attrs == nil {
		return
	}
	var (
		node    any = attrs
		setNode func(any)
	)
	for i, step := range path {
		child, setChild, ok := descend(node, step)
		if !ok {
			if i > 0 && node != nil && setNode != nil {
				setNode(RedactedValue)
			}
			return
		}
		if i == len(path)-1 {
			setChild(RedactedValue)
			return
		}
		node, setNode = child, setChild
	}
}

// descend applies one path step to node. It returns the child value and a
// function that replaces that child in its parent. ok is false when the step
// does not apply to node.
func descend(node any, step PathStep) (child any, set func(any), ok bool) {
	for {
		switch p := node.(type) {
		case map[string]any:
			key, isAttrOrKey := step.Attr, !step.IsIndex
			if step.IsIndex && step.IsString {
				key, isAttrOrKey = step.Key, true
			}
			if isAttrOrKey {
				if c, found := p[key]; found {
					return c, func(v any) { p[key] = v }, true
				}
			}
			if inner, isDynamic := dynamicValue(p); isDynamic {
				node = inner
				continue
			}
			return nil, nil, false
		case []any:
			if !step.IsIndex || step.IsString || step.Index < 0 || step.Index >= len(p) {
				return nil, nil, false
			}
			return p[step.Index], func(v any) { p[step.Index] = v }, true
		default:
			return nil, nil, false
		}
	}
}

// dynamicValue recognises the cty JSON encoding of a dynamically typed value,
// an object with exactly the keys "type" and "value", and returns the inner
// value. The walk only reaches this when the step did not match a key
// directly, so a genuine attribute object with those two keys is still
// addressed correctly by its own paths.
func dynamicValue(m map[string]any) (any, bool) {
	if len(m) != 2 {
		return nil, false
	}
	v, hasValue := m["value"]
	_, hasType := m["type"]
	if !hasValue || !hasType {
		return nil, false
	}
	return v, true
}
