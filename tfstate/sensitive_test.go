package tfstate

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestParseSensitivePath(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{"single attr", `[{"type":"get_attr","value":"result"}]`, "result", false},
		{"nested attrs", `[{"type":"get_attr","value":"a"},{"type":"get_attr","value":"b"}]`, "a.b", false},
		{"list index wrapped", `[{"type":"get_attr","value":"rules"},{"type":"index","value":{"value":0,"type":"number"}},{"type":"get_attr","value":"password"}]`, "rules[0].password", false},
		{"list index bare", `[{"type":"get_attr","value":"rules"},{"type":"index","value":2}]`, "rules[2]", false},
		{"map key wrapped simple", `[{"type":"get_attr","value":"tags"},{"type":"index","value":{"value":"secret","type":"string"}}]`, "tags.secret", false},
		{"map key bare simple", `[{"type":"get_attr","value":"tags"},{"type":"index","value":"secret"}]`, "tags.secret", false},
		{"map key with dot", `[{"type":"get_attr","value":"tags"},{"type":"index","value":"a.b"}]`, `tags["a.b"]`, false},
		{"map key with space", `[{"type":"get_attr","value":"tags"},{"type":"index","value":"a b"}]`, `tags["a b"]`, false},
		{"map key with quote", `[{"type":"get_attr","value":"tags"},{"type":"index","value":"a\"b"}]`, `tags["a\"b"]`, false},
		{"map key empty", `[{"type":"get_attr","value":"tags"},{"type":"index","value":""}]`, `tags[""]`, false},
		{"map key hyphen", `[{"type":"get_attr","value":"tags"},{"type":"index","value":"my-key_1"}]`, "tags.my-key_1", false},
		{"index first", `[{"type":"index","value":0}]`, "[0]", false},
		{"empty path", `[]`, "", false},
		{"unknown step", `[{"type":"splat","value":"x"}]`, "", true},
		{"attr not string", `[{"type":"get_attr","value":1}]`, "", true},
		{"index bool", `[{"type":"index","value":true}]`, "", true},
		{"index float", `[{"type":"index","value":1.5}]`, "", true},
		{"not array", `{"type":"get_attr"}`, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := parseSensitivePath(json.RawMessage(tc.raw))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", p.String())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if p.String() != tc.want {
				t.Errorf("got %q, want %q", p.String(), tc.want)
			}
		})
	}
}

func TestRedact(t *testing.T) {
	attrs := func() map[string]any {
		return map[string]any{
			"top":   "secret",
			"list":  []any{"a", "b"},
			"obj":   map[string]any{"inner": "x", "deep": map[string]any{"leaf": "y"}},
			"null":  nil,
			"dyn":   map[string]any{"type": "string", "value": map[string]any{"k": "v"}},
			"typed": map[string]any{"type": "t", "value": "v"},
		}
	}
	mustPath := func(s string) SensitivePath {
		p, err := parseSensitivePath(json.RawMessage(s))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	tests := []struct {
		name string
		path string
		want map[string]any
	}{
		{
			"top level",
			`[{"type":"get_attr","value":"top"}]`,
			func() map[string]any { m := attrs(); m["top"] = RedactedValue; return m }(),
		},
		{
			"list element",
			`[{"type":"get_attr","value":"list"},{"type":"index","value":1}]`,
			func() map[string]any { m := attrs(); m["list"].([]any)[1] = RedactedValue; return m }(),
		},
		{
			"nested object",
			`[{"type":"get_attr","value":"obj"},{"type":"get_attr","value":"deep"},{"type":"get_attr","value":"leaf"}]`,
			func() map[string]any {
				m := attrs()
				m["obj"].(map[string]any)["deep"].(map[string]any)["leaf"] = RedactedValue
				return m
			}(),
		},
		{
			"map key",
			`[{"type":"get_attr","value":"obj"},{"type":"index","value":"inner"}]`,
			func() map[string]any { m := attrs(); m["obj"].(map[string]any)["inner"] = RedactedValue; return m }(),
		},
		{
			"missing attr is a no-op",
			`[{"type":"get_attr","value":"nope"}]`,
			attrs(),
		},
		{
			"through null is a no-op",
			`[{"type":"get_attr","value":"null"},{"type":"get_attr","value":"x"}]`,
			attrs(),
		},
		{
			"list index out of range redacts the list",
			`[{"type":"get_attr","value":"list"},{"type":"index","value":7}]`,
			func() map[string]any { m := attrs(); m["list"] = RedactedValue; return m }(),
		},
		{
			"path beyond scalar redacts the scalar",
			`[{"type":"get_attr","value":"top"},{"type":"get_attr","value":"more"}]`,
			func() map[string]any { m := attrs(); m["top"] = RedactedValue; return m }(),
		},
		{
			"dynamic wrapper is unwrapped",
			`[{"type":"get_attr","value":"dyn"},{"type":"get_attr","value":"k"}]`,
			func() map[string]any {
				m := attrs()
				m["dyn"].(map[string]any)["value"].(map[string]any)["k"] = RedactedValue
				return m
			}(),
		},
		{
			"explicit value key on wrapper is addressed directly",
			`[{"type":"get_attr","value":"typed"},{"type":"get_attr","value":"value"}]`,
			func() map[string]any { m := attrs(); m["typed"].(map[string]any)["value"] = RedactedValue; return m }(),
		},
		{
			"string index into list redacts the list",
			`[{"type":"get_attr","value":"list"},{"type":"index","value":"k"}]`,
			func() map[string]any { m := attrs(); m["list"] = RedactedValue; return m }(),
		},
		{
			"empty path is a no-op",
			`[]`,
			attrs(),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := attrs()
			redact(m, mustPath(tc.path))
			if !reflect.DeepEqual(m, tc.want) {
				t.Errorf("got  %v\nwant %v", m, tc.want)
			}
		})
	}
	t.Run("nil attrs", func(t *testing.T) {
		redact(nil, mustPath(`[{"type":"get_attr","value":"x"}]`))
	})
}
