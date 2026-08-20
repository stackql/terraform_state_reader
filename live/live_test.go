//go:build live

// Package live holds end-to-end tests that run real terraform and tofu
// binaries against testdata/live with a local state file, then verify the
// reader and the CLI against the state they wrote. They are excluded from
// the default test path because they need the binaries and network access
// for provider downloads. Run with:
//
//	go test -tags live ./live/...
//
// TFSR_LIVE_TOOLS is a comma separated list of binaries to use (paths or
// names on PATH). The default is "terraform,tofu"; binaries that are not
// found are skipped, and the test fails if none are found. Set
// TFSR_LIVE_REQUIRE=1 to fail instead of skip when a listed binary is
// missing, which is what CI does.
package live

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stackql/terraform_state_reader/tfstate"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		// Only the configuration is copied; leftovers from local runs stay
		// behind.
		if !strings.HasSuffix(path, ".tf") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func tools(t *testing.T) []string {
	t.Helper()
	list := os.Getenv("TFSR_LIVE_TOOLS")
	if list == "" {
		list = "terraform,tofu"
	}
	require := os.Getenv("TFSR_LIVE_REQUIRE") != ""
	var found []string
	for _, name := range strings.Split(list, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		path, err := exec.LookPath(name)
		if err != nil {
			if require {
				t.Fatalf("required tool %q not found: %v", name, err)
			}
			t.Logf("skipping %q: %v", name, err)
			continue
		}
		found = append(found, path)
	}
	if len(found) == 0 {
		t.Fatal("no terraform or tofu binary found; set TFSR_LIVE_TOOLS or install one")
	}
	return found
}

func runTool(t *testing.T, dir, bin string, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"TF_IN_AUTOMATION=1",
		"TF_INPUT=0",
		"NO_COLOR=1",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s failed: %v\n%s", filepath.Base(bin), strings.Join(args, " "), err, out)
	}
	return string(out)
}

func buildCLI(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "terraform_state_reader")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/terraform_state_reader")
	cmd.Dir = repoRoot(t)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func TestLive(t *testing.T) {
	cli := buildCLI(t)
	for _, bin := range tools(t) {
		bin := bin
		name := strings.TrimSuffix(filepath.Base(bin), ".exe")
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			copyTree(t, filepath.Join(repoRoot(t), "testdata", "live"), dir)

			version := strings.TrimSpace(strings.SplitN(runTool(t, dir, bin, "version"), "\n", 2)[0])
			t.Logf("using %s (%s)", bin, version)

			runTool(t, dir, bin, "init", "-no-color")
			runTool(t, dir, bin, "apply", "-no-color", "-auto-approve")
			runTool(t, dir, bin, "taint", "-no-color", "null_resource.tainted")
			t.Cleanup(func() {
				// Nothing remote was created, but destroy anyway so the
				// provider lifecycle is exercised end to end.
				cmd := exec.Command(bin, "destroy", "-no-color", "-auto-approve")
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "TF_IN_AUTOMATION=1", "TF_INPUT=0")
				_ = cmd.Run()
			})

			statePath := filepath.Join(dir, "terraform.tfstate")
			checkLibrary(t, statePath)
			checkCLI(t, cli, statePath)
		})
	}
}

func checkLibrary(t *testing.T, statePath string) {
	t.Helper()
	f, err := os.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	st, err := tfstate.Parse(f)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if st.FormatVersion != 4 {
		t.Errorf("format version %d", st.FormatVersion)
	}
	if st.TerraformVersion == "" || st.Lineage == "" || st.Serial == 0 {
		t.Errorf("meta incomplete: version=%q lineage=%q serial=%d", st.TerraformVersion, st.Lineage, st.Serial)
	}

	recs := map[string]*tfstate.ResourceRecord{}
	outs := map[string]*tfstate.OutputRecord{}
	var meta *tfstate.MetaRecord
	for rec, err := range st.Records(tfstate.Options{}) {
		if err != nil {
			t.Fatal(err)
		}
		switch rec.Kind {
		case tfstate.KindMeta:
			meta = rec.Meta
		case tfstate.KindResource:
			recs[rec.Resource.Address] = rec.Resource
		case tfstate.KindOutput:
			outs[rec.Output.Name] = rec.Output
		}
	}
	if meta == nil {
		t.Fatal("no meta record")
	}
	if meta.ResourceCount != 15 || meta.InstanceCount != 21 || meta.OutputCount != 5 {
		t.Errorf("meta counts = %+v", meta)
	}

	// Every address the configuration is expected to produce.
	wantAddrs := []string{
		"null_resource.plain",
		"null_resource.aliased",
		"null_resource.tainted",
		"null_resource.counted[0]",
		"null_resource.counted[1]",
		"null_resource.counted[2]",
		`null_resource.keyed["alpha"]`,
		`null_resource.keyed["with.dot"]`,
		`null_resource.keyed["with\"quote"]`,
		`null_resource.keyed["with space"]`,
		"null_resource.marked",
		"terraform_data.nested",
		"random_password.secret",
		"random_pet.name",
		"local_sensitive_file.secret",
		"local_file.plain",
		"data.local_file.plain",
		"module.outer.null_resource.outer",
		"module.outer.module.inner.null_resource.inner",
		"module.outer.module.inner.module.leaf.null_resource.leaf[0]",
		"module.outer.module.inner.module.leaf.null_resource.leaf[1]",
	}
	for _, a := range wantAddrs {
		if recs[a] == nil {
			t.Errorf("missing record %s", a)
		}
	}
	if len(recs) != len(wantAddrs) {
		t.Errorf("got %d resource records, want %d", len(recs), len(wantAddrs))
	}

	if r := recs["null_resource.tainted"]; r != nil && r.Status != "tainted" {
		t.Errorf("tainted status = %q", r.Status)
	}
	if r := recs["null_resource.aliased"]; r != nil {
		if r.Provider.Alias != "secondary" || r.Provider.Name != "null" || r.Provider.Namespace != "hashicorp" {
			t.Errorf("aliased provider = %+v", r.Provider)
		}
		if r.Provider.Hostname != "registry.terraform.io" && r.Provider.Hostname != "registry.opentofu.org" {
			t.Errorf("unexpected provider hostname %q", r.Provider.Hostname)
		}
	}
	if r := recs["data.local_file.plain"]; r != nil {
		if r.Mode != tfstate.ModeData || r.Attributes["content"] != "hello" {
			t.Errorf("data source record = %+v", r)
		}
	}
	if r := recs["null_resource.counted[1]"]; r != nil && r.IndexKey != 1 {
		t.Errorf("index_key = %#v", r.IndexKey)
	}
	if r := recs[`null_resource.keyed["with\"quote"]`]; r != nil && r.IndexKey != `with"quote` {
		t.Errorf("index_key = %#v", r.IndexKey)
	}
	if r := recs["module.outer.module.inner.module.leaf.null_resource.leaf[0]"]; r != nil {
		if r.Module != "module.outer.module.inner.module.leaf" {
			t.Errorf("module = %q", r.Module)
		}
		if len(r.Dependencies) == 0 {
			t.Errorf("expected dependencies on leaf, got none")
		}
	}
	if r := recs["random_password.secret"]; r != nil {
		// Provider-schema-declared sensitivity (random_password.result) is
		// only recorded in state by newer terraform and tofu; older versions
		// (for example terraform 1.5.x, tofu 1.6.x) leave sensitive_attributes
		// empty for it. Config-marked values (sensitive(), sensitive outputs)
		// are stable across all versions and are asserted strictly below. The
		// reader's contract is to redact exactly what the state marks, so the
		// assertion here follows the state.
		if contains(r.SensitivePaths, "result") {
			if r.Attributes["result"] != tfstate.RedactedValue {
				t.Errorf("result marked sensitive but not redacted: %v", r.Attributes["result"])
			}
		} else {
			if v, _ := r.Attributes["result"].(string); v == "" || v == tfstate.RedactedValue {
				t.Errorf("result not marked in state but missing or redacted: %v", r.Attributes["result"])
			}
		}
	}
	if r := recs["local_sensitive_file.secret"]; r != nil {
		if r.Attributes["content"] != tfstate.RedactedValue {
			t.Errorf("content not redacted: %v", r.Attributes["content"])
		}
		if !contains(r.Dependencies, "random_password.secret") {
			t.Errorf("dependencies = %v", r.Dependencies)
		}
	}
	if r := recs["null_resource.marked"]; r != nil {
		if !contains(r.SensitivePaths, "triggers.secret") {
			t.Errorf("sensitive_paths = %v", r.SensitivePaths)
		}
		triggers, _ := r.Attributes["triggers"].(map[string]any)
		if triggers["secret"] != tfstate.RedactedValue || triggers["public"] != "visible" {
			t.Errorf("triggers = %v", triggers)
		}
	}
	if r := recs["terraform_data.nested"]; r != nil {
		if !contains(r.SensitivePaths, "input.rules[0].password") {
			t.Errorf("sensitive_paths = %v", r.SensitivePaths)
		}
		b, _ := json.Marshal(r.Attributes["input"])
		if bytes.Contains(b, []byte(`"p1"`)) {
			t.Errorf("nested sensitive value leaked: %s", b)
		}
		if !bytes.Contains(b, []byte(`"not-secret"`)) {
			t.Errorf("non-sensitive sibling was removed: %s", b)
		}
		if !bytes.Contains(b, []byte("9007199254740993")) {
			t.Errorf("large integer lost precision: %s", b)
		}
	}

	if o := outs["password"]; o == nil || !o.Sensitive || o.Value != tfstate.RedactedValue {
		t.Errorf("password output = %+v", o)
	}
	if o := outs["pet"]; o == nil || o.Sensitive || o.Value == "" {
		t.Errorf("pet output = %+v", o)
	}
	if o := outs["keyed_ids"]; o != nil {
		m, _ := o.Value.(map[string]any)
		if len(m) != 4 {
			t.Errorf("keyed_ids = %v", o.Value)
		}
	}

	// With sensitive values included the password must match the file the
	// provider wrote, proving the value round-trips unchanged.
	secret, err := os.ReadFile(filepath.Join(filepath.Dir(statePath), "secret.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for rec, err := range st.Records(tfstate.Options{IncludeSensitive: true, Kinds: []tfstate.Kind{tfstate.KindOutput}}) {
		if err != nil {
			t.Fatal(err)
		}
		if rec.Output.Name == "password" && rec.Output.Value != string(secret) {
			t.Errorf("password output %q != secret.txt %q", rec.Output.Value, secret)
		}
	}
}

func checkCLI(t *testing.T, cli, statePath string) {
	t.Helper()
	run := func(args ...string) (string, string, error) {
		cmd := exec.Command(cli, args...)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		return out.String(), errb.String(), err
	}

	out, errs, err := run(statePath)
	if err != nil {
		t.Fatalf("cli: %v\n%s", err, errs)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 27 {
		t.Errorf("cli emitted %d lines, want 27", len(lines))
	}
	for _, l := range lines {
		var rec tfstate.Record
		if err := json.Unmarshal([]byte(l), &rec); err != nil {
			t.Errorf("cli line does not decode as Record: %v\n%s", err, l)
		}
	}
	if strings.Contains(out, "private") {
		// The v4 private blob must never be emitted. null_resource has no
		// attribute containing that word so a plain search is enough here.
		t.Errorf("output mentions private")
	}

	// stdin path.
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(cli, "--kinds", "meta")
	cmd.Stdin = bytes.NewReader(data)
	stdinOut, err := cmd.Output()
	if err != nil {
		t.Fatalf("cli stdin: %v", err)
	}
	if !bytes.HasPrefix(stdinOut, []byte(`{"kind":"meta"`)) {
		t.Errorf("stdin output = %s", stdinOut)
	}

	// Summary goes to stderr, nothing to stdout.
	out, errs, err = run("--summary", statePath)
	if err != nil || out != "" || !strings.Contains(errs, "null_resource") {
		t.Errorf("summary: err=%v stdout=%q stderr=%q", err, out, errs)
	}

	// Exit code 1 on a bad file.
	_, _, err = run(filepath.Join(filepath.Dir(statePath), "main.tf"))
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Errorf("expected exit 1 for non-state input, got %v", err)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
