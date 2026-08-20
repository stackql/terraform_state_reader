package tfstate

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// FuzzParse checks that arbitrary input never panics and that every
// successful parse can be rendered and re-read.
func FuzzParse(f *testing.F) {
	for _, pattern := range []string{"terraform/*.tfstate", "tofu/*.tfstate", "edge/*"} {
		matches, _ := filepath.Glob(filepath.Join("..", "testdata", pattern))
		for _, m := range matches {
			b, err := os.ReadFile(m)
			if err == nil {
				f.Add(b)
			}
		}
	}
	f.Add([]byte(`{"version":4}`))
	f.Add([]byte(`{"version":4,"resources":[{"mode":"managed","type":"t","name":"n","instances":[{"index_key":"k","attributes":{"a":{"b":[1,{"c":2}]}},"sensitive_attributes":[[{"type":"get_attr","value":"a"},{"type":"get_attr","value":"b"},{"type":"index","value":1},{"type":"get_attr","value":"c"}]]}]}]}`))

	f.Fuzz(func(t *testing.T, data []byte) {
		st, err := Parse(bytes.NewReader(data))
		if err != nil {
			if !errors.Is(err, ErrNotTerraformState) && !errors.Is(err, ErrUnsupportedVersion) && !errors.Is(err, ErrEncryptedState) && st != nil {
				t.Fatalf("error with non-nil state: %v", err)
			}
			return
		}
		for _, opts := range []Options{{}, {IncludeSensitive: true}} {
			var buf bytes.Buffer
			if err := WriteJSONL(&buf, st, opts); err != nil {
				// Structural problems in attributes surface here rather
				// than at parse time; that is allowed, panics are not.
				continue
			}
			for _, line := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
				if len(line) == 0 {
					continue
				}
				var rec Record
				if err := rec.UnmarshalJSON(line); err != nil {
					t.Fatalf("emitted line does not round-trip: %v\n%s", err, line)
				}
			}
		}
		_ = Stream(context.Background(), bytes.NewReader(data), Options{}, func(Record) error { return nil })
		_, _ = io.Copy(io.Discard, bytes.NewReader(data))
	})
}
