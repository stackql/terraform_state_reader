// Command terraform_state_reader reads a Terraform or OpenTofu v4 state file
// and prints its contents as JSONL records.
//
//	terraform_state_reader [flags] [path]
//
// path is a state file; "-" or omitted reads stdin. Records go to stdout,
// errors to stderr. Exit codes: 0 success, 1 parse or IO error, 2 usage
// error.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/stackql/terraform_state_reader/tfstate"
)

// version is set by goreleaser via -ldflags.
var version = "dev"

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// multiFlag collects a repeatable string flag.
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

type config struct {
	path             string
	kinds            string
	mode             string
	types            multiFlag
	addresses        multiFlag
	includeSensitive bool
	pretty           bool
	summary          bool
	showVersion      bool
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cfg, fs, err := parseFlags(args, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		fmt.Fprintln(stderr, "error:", err)
		fs.SetOutput(stderr)
		fs.Usage()
		return exitUsage
	}
	if cfg.showVersion {
		fmt.Fprintln(stdout, "terraform_state_reader", version)
		return exitOK
	}

	opts, err := buildOptions(cfg)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return exitUsage
	}

	in, closeIn, err := openInput(cfg.path, stdin)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return exitError
	}
	defer closeIn()

	st, err := tfstate.Parse(in)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return exitError
	}

	if cfg.summary {
		return printSummary(stderr, st, opts)
	}
	if cfg.pretty {
		return writePretty(stdout, stderr, st, opts)
	}
	if err := tfstate.WriteJSONL(stdout, st, opts); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return exitError
	}
	return exitOK
}

func parseFlags(args []string, stderr io.Writer) (*config, *flag.FlagSet, error) {
	cfg := &config{}
	fs := flag.NewFlagSet("terraform_state_reader", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.kinds, "kinds", "", "comma separated record kinds to emit: meta,resource,output (default all)")
	fs.StringVar(&cfg.mode, "mode", "", "resource mode to emit: managed or data (default both)")
	fs.Var(&cfg.types, "type", "glob on resource type, repeatable (for example aws_*)")
	fs.Var(&cfg.addresses, "address", "glob on resource address, repeatable (for example module.vpc.*)")
	fs.BoolVar(&cfg.includeSensitive, "include-sensitive", false, "emit sensitive values instead of redacting them")
	fs.BoolVar(&cfg.pretty, "pretty", false, "indented JSON instead of JSONL (debugging only)")
	fs.BoolVar(&cfg.summary, "summary", false, "print counts by type to stderr and exit")
	fs.BoolVar(&cfg.showVersion, "version", false, "print version and exit")
	fs.Usage = func() {
		out := fs.Output()
		fmt.Fprintln(out, "usage: terraform_state_reader [flags] [path]")
		fmt.Fprintln(out)
		fmt.Fprintln(out, "  path  state file; \"-\" or omitted reads stdin")
		fmt.Fprintln(out)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return cfg, fs, err
	}
	switch fs.NArg() {
	case 0:
		cfg.path = "-"
	case 1:
		cfg.path = fs.Arg(0)
	default:
		return cfg, fs, fmt.Errorf("expected at most one path argument, got %d", fs.NArg())
	}
	return cfg, fs, nil
}

func buildOptions(cfg *config) (tfstate.Options, error) {
	opts := tfstate.Options{
		IncludeSensitive: cfg.includeSensitive,
		TypeGlobs:        cfg.types,
		AddressGlobs:     cfg.addresses,
	}
	if cfg.kinds != "" {
		for _, k := range strings.Split(cfg.kinds, ",") {
			k = strings.TrimSpace(k)
			switch tfstate.Kind(k) {
			case tfstate.KindMeta, tfstate.KindResource, tfstate.KindOutput:
				opts.Kinds = append(opts.Kinds, tfstate.Kind(k))
			default:
				return opts, fmt.Errorf("unknown kind %q (want meta, resource or output)", k)
			}
		}
	}
	if cfg.mode != "" {
		switch cfg.mode {
		case tfstate.ModeManaged, tfstate.ModeData:
			opts.Modes = []string{cfg.mode}
		default:
			return opts, fmt.Errorf("unknown mode %q (want managed or data)", cfg.mode)
		}
	}
	return opts, nil
}

func openInput(path string, stdin io.Reader) (io.Reader, func(), error) {
	if path == "-" {
		return bufio.NewReader(stdin), func() {}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("opening %s: %w", path, err)
	}
	return bufio.NewReader(f), func() { _ = f.Close() }, nil
}

// writePretty prints each record as indented JSON. The output is a stream of
// objects rather than an array, matching the JSONL mode line for line.
func writePretty(stdout, stderr io.Writer, st *tfstate.State, opts tfstate.Options) int {
	bw := bufio.NewWriter(stdout)
	enc := json.NewEncoder(bw)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	for rec, err := range st.Records(opts) {
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return exitError
		}
		if err := enc.Encode(rec); err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return exitError
		}
	}
	if err := bw.Flush(); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return exitError
	}
	return exitOK
}

// printSummary writes instance counts grouped by mode and type to stderr,
// respecting the mode, type and address filters.
func printSummary(stderr io.Writer, st *tfstate.State, opts tfstate.Options) int {
	opts.Kinds = []tfstate.Kind{tfstate.KindMeta, tfstate.KindResource}
	counts := map[string]int{}
	var meta *tfstate.MetaRecord
	total := 0
	for rec, err := range st.Records(opts) {
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return exitError
		}
		switch rec.Kind {
		case tfstate.KindMeta:
			meta = rec.Meta
		case tfstate.KindResource:
			key := rec.Resource.Type
			if rec.Resource.Mode == tfstate.ModeData {
				key = "data." + key
			}
			counts[key]++
			total++
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	w := bufio.NewWriter(stderr)
	if meta != nil {
		fmt.Fprintf(w, "format_version=%d terraform_version=%s serial=%d lineage=%s\n",
			meta.FormatVersion, meta.TerraformVersion, meta.Serial, meta.Lineage)
		fmt.Fprintf(w, "resources=%d instances=%d outputs=%d\n",
			meta.ResourceCount, meta.InstanceCount, meta.OutputCount)
	}
	for _, k := range keys {
		fmt.Fprintf(w, "%8d  %s\n", counts[k], k)
	}
	fmt.Fprintf(w, "%8d  total (after filters)\n", total)
	if err := w.Flush(); err != nil {
		return exitError
	}
	return exitOK
}
