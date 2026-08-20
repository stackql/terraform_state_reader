package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(rel string) string {
	return filepath.Join("..", "..", "testdata", filepath.FromSlash(rel))
}

func runCLI(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func lines(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func TestCLIFile(t *testing.T) {
	code, out, errs := runCLI(t, "", fixture("terraform/1.5.7.tfstate"))
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, errs)
	}
	if errs != "" {
		t.Errorf("unexpected stderr: %s", errs)
	}
	got := lines(out)
	if len(got) != 27 {
		t.Errorf("got %d lines, want 27", len(got))
	}
	for _, l := range got {
		if !json.Valid([]byte(l)) {
			t.Errorf("invalid JSON: %s", l)
		}
	}
	if !strings.HasPrefix(got[0], `{"kind":"meta"`) {
		t.Errorf("first line is not meta: %s", got[0])
	}
	want, err := os.ReadFile(fixture("golden/terraform/1.5.7.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if out != string(want) {
		t.Error("CLI output differs from golden")
	}
}

func TestCLIStdin(t *testing.T) {
	data, err := os.ReadFile(fixture("tofu/1.6.3.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{}, {"-"}} {
		code, out, errs := runCLI(t, string(data), args...)
		if code != exitOK {
			t.Fatalf("args %v: exit %d, stderr %s", args, code, errs)
		}
		if len(lines(out)) != 27 {
			t.Errorf("args %v: got %d lines", args, len(lines(out)))
		}
	}
}

func TestCLIFilters(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		lines int
		check func(t *testing.T, out string)
	}{
		{"kinds meta", []string{"--kinds", "meta"}, 1, nil},
		{"kinds resource,output", []string{"--kinds", "resource,output"}, 26, nil},
		{"mode data", []string{"--mode", "data", "--kinds", "resource"}, 1, func(t *testing.T, out string) {
			if !strings.Contains(out, `"address":"data.local_file.plain"`) {
				t.Error("expected data source")
			}
		}},
		{"type glob", []string{"--type", "random_*", "--kinds", "resource"}, 2, nil},
		{"type repeat", []string{"--type", "random_pet", "--type", "local_file", "--kinds", "resource"}, 3, nil},
		{"address glob", []string{"--address", "module.outer.*", "--kinds", "resource"}, 4, nil},
		{"include sensitive", []string{"--include-sensitive", "--kinds", "output"}, 5, func(t *testing.T, out string) {
			if strings.Contains(out, `"<sensitive>"`) {
				t.Error("values still redacted")
			}
		}},
		{"redacted by default", []string{"--kinds", "output"}, 5, func(t *testing.T, out string) {
			if !strings.Contains(out, `"name":"password","value":"<sensitive>"`) {
				t.Error("password not redacted")
			}
		}},
		{"single dash flags", []string{"-kinds", "meta"}, 1, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := append(append([]string{}, tc.args...), fixture("terraform/1.15.8.tfstate"))
			code, out, errs := runCLI(t, "", args...)
			if code != exitOK {
				t.Fatalf("exit %d, stderr %s", code, errs)
			}
			if n := len(lines(out)); n != tc.lines {
				t.Errorf("got %d lines, want %d\n%s", n, tc.lines, out)
			}
			if tc.check != nil {
				tc.check(t, out)
			}
		})
	}
}

func TestCLIPretty(t *testing.T) {
	code, out, errs := runCLI(t, "", "--pretty", "--kinds", "meta", fixture("edge/empty.tfstate"))
	if code != exitOK {
		t.Fatalf("exit %d, stderr %s", code, errs)
	}
	if !strings.HasPrefix(out, "{\n  \"kind\": \"meta\",\n") {
		t.Errorf("not indented: %q", out)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatal(err)
	}
}

func TestCLISummary(t *testing.T) {
	code, out, errs := runCLI(t, "", "--summary", fixture("terraform/1.5.7.tfstate"))
	if code != exitOK {
		t.Fatalf("exit %d, stderr %s", code, errs)
	}
	if out != "" {
		t.Errorf("summary must not write to stdout, got %q", out)
	}
	for _, want := range []string{"terraform_version=1.5.7", "resources=15 instances=21 outputs=5", "null_resource", "data.local_file", "total"} {
		if !strings.Contains(errs, want) {
			t.Errorf("summary missing %q:\n%s", want, errs)
		}
	}
	code, _, errs = runCLI(t, "", "--summary", "--type", "random_*", fixture("terraform/1.5.7.tfstate"))
	if code != exitOK || !strings.Contains(errs, "2  total") {
		t.Errorf("filtered summary: exit %d\n%s", code, errs)
	}
}

func TestCLIErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		stdin   string
		code    int
		contain string
	}{
		{"missing file", []string{fixture("edge/does_not_exist.tfstate")}, "", exitError, "opening"},
		{"v3", []string{fixture("edge/v3.tfstate")}, "", exitError, "unsupported state format version"},
		{"encrypted", []string{fixture("edge/encrypted.tfstate")}, "", exitError, "encrypted"},
		{"not json", []string{fixture("edge/not_json.txt")}, "", exitError, "not terraform state"},
		{"empty stdin", []string{}, "", exitError, "empty"},
		{"two paths", []string{"a", "b"}, "", exitUsage, "at most one path"},
		{"bad kind", []string{"--kinds", "bogus", fixture("edge/empty.tfstate")}, "", exitUsage, "unknown kind"},
		{"bad mode", []string{"--mode", "bogus", fixture("edge/empty.tfstate")}, "", exitUsage, "unknown mode"},
		{"unknown flag", []string{"--bogus"}, "", exitUsage, "bogus"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errs := runCLI(t, tc.stdin, tc.args...)
			if code != tc.code {
				t.Errorf("exit %d, want %d (stderr %s)", code, tc.code, errs)
			}
			if out != "" {
				t.Errorf("stdout should be empty on error, got %q", out)
			}
			if !strings.Contains(errs, tc.contain) {
				t.Errorf("stderr %q does not contain %q", errs, tc.contain)
			}
		})
	}
}

func TestCLIHelpAndVersion(t *testing.T) {
	code, _, errs := runCLI(t, "", "--help")
	if code != exitOK || !strings.Contains(errs, "usage:") {
		t.Errorf("help: exit %d, stderr %s", code, errs)
	}
	code, out, _ := runCLI(t, "", "--version")
	if code != exitOK || !strings.HasPrefix(out, "terraform_state_reader ") {
		t.Errorf("version: exit %d, stdout %s", code, out)
	}
}
