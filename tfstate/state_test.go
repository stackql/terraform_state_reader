package tfstate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openFixture(t *testing.T, rel string) *os.File {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "testdata", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		fixture string
		want    error
		contain string
	}{
		{"edge/v3.tfstate", ErrUnsupportedVersion, "found version 3"},
		{"edge/v5.tfstate", ErrUnsupportedVersion, "found version 5"},
		{"edge/encrypted.tfstate", ErrEncryptedState, ""},
		{"edge/malformed.tfstate", ErrNotTerraformState, ""},
		{"edge/not_json.txt", ErrNotTerraformState, "not a JSON object"},
		{"edge/empty_file.tfstate", ErrNotTerraformState, "empty"},
		{"edge/trailing_garbage.tfstate", ErrNotTerraformState, "unexpected data"},
		{"edge/no_version.tfstate", ErrNotTerraformState, "no top-level version"},
	}
	for _, tc := range tests {
		t.Run(tc.fixture, func(t *testing.T) {
			_, err := Parse(openFixture(t, tc.fixture))
			if !errors.Is(err, tc.want) {
				t.Fatalf("got error %v, want errors.Is %v", err, tc.want)
			}
			if tc.contain != "" && !strings.Contains(err.Error(), tc.contain) {
				t.Errorf("error %q does not contain %q", err, tc.contain)
			}
		})
	}
}

func TestParseBadIndexKey(t *testing.T) {
	_, err := Parse(openFixture(t, "edge/bad_index_key.tfstate"))
	if err == nil || !strings.Contains(err.Error(), "index_key") {
		t.Fatalf("expected index_key error, got %v", err)
	}
	// Structural errors inside a v4 state are not one of the sentinels.
	for _, s := range []error{ErrNotTerraformState, ErrUnsupportedVersion, ErrEncryptedState} {
		if errors.Is(err, s) {
			t.Errorf("error should not match sentinel %v", s)
		}
	}
}

func TestParseInlineErrors(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want error
	}{
		{"array", `[]`, ErrNotTerraformState},
		{"string", `"state"`, ErrNotTerraformState},
		{"whitespace", "  \n\t ", ErrNotTerraformState},
		{"version string", `{"version":"4"}`, ErrNotTerraformState},
		{"version float", `{"version":4.5}`, ErrNotTerraformState},
		{"version zero", `{"version":0}`, ErrUnsupportedVersion},
		{"version negative", `{"version":-1}`, ErrUnsupportedVersion},
		{"encrypted wins over version", `{"version":4,"encrypted_data":"x"}`, ErrEncryptedState},
		{"encrypted null ignored", `{"version":3,"encrypted_data":null}`, ErrUnsupportedVersion},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(tc.in))
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestParseMinimal(t *testing.T) {
	st, err := Parse(strings.NewReader(`{"version":4}`))
	if err != nil {
		t.Fatal(err)
	}
	if st.FormatVersion != 4 || st.Serial != 0 || len(st.Resources) != 0 || len(st.Outputs) != 0 {
		t.Errorf("unexpected state %+v", st)
	}
}

func TestParseTerraformFixture(t *testing.T) {
	st, err := Parse(openFixture(t, "terraform/1.5.7.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	if st.TerraformVersion != "1.5.7" {
		t.Errorf("terraform_version = %q", st.TerraformVersion)
	}
	if len(st.Resources) != 15 {
		t.Errorf("resources = %d, want 15", len(st.Resources))
	}
	if len(st.Outputs) != 5 {
		t.Errorf("outputs = %d, want 5", len(st.Outputs))
	}
	for i := 1; i < len(st.Outputs); i++ {
		if st.Outputs[i-1].Name > st.Outputs[i].Name {
			t.Errorf("outputs not sorted: %s before %s", st.Outputs[i-1].Name, st.Outputs[i].Name)
		}
	}
	var found bool
	for _, r := range st.Resources {
		if r.Type == "null_resource" && r.Name == "tainted" {
			found = true
			if r.Instances[0].Status != "tainted" {
				t.Errorf("status = %q, want tainted", r.Instances[0].Status)
			}
		}
		if r.Type == "null_resource" && r.Name == "keyed" {
			keys := map[any]bool{}
			for _, inst := range r.Instances {
				keys[inst.IndexKey] = true
			}
			for _, k := range []string{"alpha", "with.dot", `with"quote`, "with space"} {
				if !keys[k] {
					t.Errorf("missing for_each key %q", k)
				}
			}
		}
		if r.Type == "null_resource" && r.Name == "counted" {
			for i, inst := range r.Instances {
				if inst.IndexKey != i {
					t.Errorf("counted[%d] index key = %v", i, inst.IndexKey)
				}
			}
		}
	}
	if !found {
		t.Error("null_resource.tainted not found")
	}
}

func TestParseKitchenSink(t *testing.T) {
	st, err := Parse(openFixture(t, "edge/kitchen_sink.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Serial != 18446744073709551615 {
		t.Errorf("serial = %d", st.Serial)
	}
	var flat *Instance
	for i := range st.Resources {
		if st.Resources[i].Name == "legacy_alias" {
			flat = &st.Resources[i].Instances[0]
		}
	}
	if flat == nil {
		t.Fatal("legacy_alias not found")
	}
	if flat.Attributes != nil || flat.AttributesFlat["id"] != "i-flat" {
		t.Errorf("expected flatmap attributes, got %s / %v", flat.Attributes, flat.AttributesFlat)
	}
}
