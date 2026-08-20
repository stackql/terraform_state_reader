package tfstate

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files from current output")

// goldenFixtures lists every fixture that must parse successfully, as a glob
// relative to testdata. Each has two goldens: redacted (default) and with
// sensitive values included.
var goldenFixtures = []string{
	"terraform/*.tfstate",
	"tofu/*.tfstate",
	"edge/empty.tfstate",
	"edge/minimal.tfstate",
	"edge/kitchen_sink.tfstate",
}

func TestGolden(t *testing.T) {
	for _, pattern := range goldenFixtures {
		matches, err := filepath.Glob(filepath.Join("..", "testdata", pattern))
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) == 0 {
			t.Fatalf("no fixtures match %s", pattern)
		}
		for _, path := range matches {
			path := path
			rel, _ := filepath.Rel(filepath.Join("..", "testdata"), path)
			name := strings.TrimSuffix(filepath.ToSlash(rel), ".tfstate")
			for _, variant := range []struct {
				suffix string
				opts   Options
			}{
				{"", Options{}},
				{".sensitive", Options{IncludeSensitive: true}},
			} {
				t.Run(name+variant.suffix, func(t *testing.T) {
					got := renderFixture(t, path, variant.opts)
					goldenPath := filepath.Join("..", "testdata", "golden", name+variant.suffix+".jsonl")
					if *update {
						if err := os.MkdirAll(filepath.Dir(goldenPath), 0o755); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(goldenPath, got, 0o644); err != nil {
							t.Fatal(err)
						}
						return
					}
					want, err := os.ReadFile(goldenPath)
					if err != nil {
						t.Fatalf("reading golden (run with -update to create): %v", err)
					}
					// Goldens are committed with LF endings; tolerate CRLF
					// checkouts on Windows.
					want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
					if !bytes.Equal(got, want) {
						t.Errorf("output differs from %s\n%s", goldenPath, diffLines(want, got))
					}
				})
			}
		}
	}
}

func renderFixture(t *testing.T, path string, opts Options) []byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	st, err := Parse(f)
	if err != nil {
		t.Fatalf("Parse(%s): %v", path, err)
	}
	var buf bytes.Buffer
	if err := WriteJSONL(&buf, st, opts); err != nil {
		t.Fatalf("WriteJSONL(%s): %v", path, err)
	}
	return buf.Bytes()
}

// diffLines reports the first differing line so failures are readable
// without a diff tool.
func diffLines(want, got []byte) string {
	wl := strings.Split(string(want), "\n")
	gl := strings.Split(string(got), "\n")
	for i := 0; i < len(wl) || i < len(gl); i++ {
		var w, g string
		if i < len(wl) {
			w = wl[i]
		}
		if i < len(gl) {
			g = gl[i]
		}
		if w != g {
			return "line " + strconv.Itoa(i+1) + ":\n  want: " + w + "\n  got:  " + g
		}
	}
	return "no differing line found (length mismatch)"
}
