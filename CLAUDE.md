# CLAUDE.md

Guidance for Claude Code (and humans) working in this repository.

## What this project is

`terraform_state_reader` is a small Go module that reads Terraform and OpenTofu state (tfstate v4) from a byte stream and emits a normalised, flattened representation of what is in it, one record per line as JSONL.

It exists to be vendored into StackQL and exposed as an MCP tool that surfaces the last known state of infrastructure so an agent can compare it against live StackQL queries. It is also a standalone CLI so the parser can be built, tested and used without StackQL.

This repository is the reader only. Mapping Terraform resource types to StackQL resources and running drift comparisons live in the consuming application, not here. Keep this module narrow.

## Hard constraints

- Input is an `io.Reader`. The core package never opens files, never touches the network and never knows where the bytes came from. Local file, stdin, S3, GCS, Azure Blob, HTTP: all the caller's problem. The CLI handles local files and stdin. Cloud reads are handled by piping (`aws s3 cp s3://bucket/key - | terraform_state_reader`) or by the calling application.
- Core package is stdlib only. No `hashicorp/terraform`, no `opentofu/opentofu` (both are `internal/` and the former is BUSL), no `terraform-json`, no `terraform-exec`. We parse raw state, we do not shell out to a binary.
- Supports state format version 4 only (Terraform 0.12+ and all OpenTofu versions). Older versions return `ErrUnsupportedVersion` with the version found. Unknown future versions also fail clearly rather than best-effort parsing.
- OpenTofu encrypted state (presence of `encrypted_data` at the top level) returns `ErrEncryptedState`. We do not decrypt.
- Sensitive attributes are redacted by default. Exposing them requires an explicit opt-in at the API and CLI level.
- No panics in library code. Errors are wrapped with context and returned.
- Public API is semver'd. Once v1.0.0 is tagged, breaking changes need a major bump. Keep the surface small so that is easy to honour.

## Module and layout

Module path: `github.com/stackql/terraform_state_reader`

Go version: 1.23 or later (uses `iter.Seq2` for record iteration).

Licence: MIT.

```
.
├── CLAUDE.md
├── README.md
├── LICENSE
├── go.mod
├── tfstate/                  core library, stdlib only
│   ├── state.go              v4 structs and Parse
│   ├── record.go             Record types and flattening
│   ├── address.go            resource address construction and parsing
│   ├── provider.go           provider string normalisation
│   ├── sensitive.go          sensitive path parsing and redaction
│   ├── filter.go             Options and filter predicates
│   ├── jsonl.go              WriteJSONL
│   ├── errors.go             sentinel errors
│   └── *_test.go
├── cmd/terraform_state_reader/
│   └── main.go               CLI, flag parsing, stdin/file handling
├── testdata/
│   ├── terraform/            fixtures written by terraform, by version
│   ├── tofu/                 fixtures written by tofu, by version
│   ├── edge/                 v3, encrypted, malformed, empty, huge index keys
│   └── golden/               expected JSONL output per fixture
└── .github/workflows/        test, lint, goreleaser
```

Do not add packages without a reason. If something is only needed by the CLI it goes under `cmd/`, not `tfstate/`.

## Public API

This is the contract StackQL will import. Keep it to this shape unless there is a strong reason.

```go
package tfstate // import "github.com/stackql/terraform_state_reader/tfstate"

// Parse reads an entire v4 state from r into memory.
func Parse(r io.Reader) (*State, error)

// Records iterates flattened records, applying opts (filters, redaction).
func (s *State) Records(opts Options) iter.Seq2[Record, error]

// Stream parses r and calls emit for each record without retaining the
// full record set. v1 buffers the input state; the signature is stable so
// a token-streaming decoder can be substituted later without API change.
func Stream(ctx context.Context, r io.Reader, opts Options, emit func(Record) error) error

// WriteJSONL writes records from s to w, one JSON object per line.
func WriteJSONL(w io.Writer, s *State, opts Options) error

type Options struct {
    IncludeSensitive bool      // default false: sensitive values replaced with RedactedValue
    Kinds            []Kind    // nil means all
    Modes            []string  // "managed", "data"; nil means both
    TypeGlobs        []string  // e.g. "aws_*", "google_compute_*"
    AddressGlobs     []string  // e.g. "module.vpc.*"
}

var (
    ErrNotTerraformState  error
    ErrUnsupportedVersion error // wraps version number
    ErrEncryptedState     error
)
```

`State` exposes the parsed top-level fields (`FormatVersion`, `TerraformVersion`, `Serial`, `Lineage`) plus typed `Resources` and `Outputs`. Callers that want the raw structure can use those; callers that want flat records use `Records`.

## Record schema (JSONL)

One JSON object per line, discriminated by `kind`. Field order matters for readability in the CLI but consumers must not rely on it. Omit empty optional fields.

```jsonl
{"kind":"meta","format_version":4,"terraform_version":"1.9.5","serial":42,"lineage":"5a2b...","resource_count":18,"instance_count":23,"output_count":3}
{"kind":"resource","address":"module.vpc.aws_subnet.private[0]","module":"module.vpc","mode":"managed","type":"aws_subnet","name":"private","index_key":0,"provider":{"hostname":"registry.terraform.io","namespace":"hashicorp","name":"aws","alias":"","raw":"provider[\"registry.terraform.io/hashicorp/aws\"]"},"schema_version":1,"status":"","attributes":{"id":"subnet-0abc","vpc_id":"vpc-0def","cidr_block":"10.0.1.0/24"},"sensitive_paths":["tags.secret"],"dependencies":["module.vpc.aws_vpc.main"]}
{"kind":"output","name":"vpc_id","value":"vpc-0def","type":"string","sensitive":false}
```

Rules:

- `address` is the full Terraform resource instance address: `[module.<path>.]<mode prefix><type>.<name>[index]`. Data sources get the `data.` prefix. Integer index keys render as `[0]`, string keys as `["key"]`.
- `provider` is parsed from the raw v4 provider string. Handle both `provider["hostname/namespace/name"]` and the aliased form `provider["..."].alias`, and the legacy short form `provider.aws` that appears in some older v4 files. `raw` is always preserved.
- `attributes` is the instance `attributes` object as-is, except redaction. Do not rename keys. Do not convert case. The consumer does any mapping.
- `sensitive_paths` is derived from the v4 `sensitive_attributes` field, which is a list of paths where each path is a list of steps of the form `{"type":"get_attr","value":"name"}` or `{"type":"index","value":0}`. Render each as a dotted path with integer indices in brackets (`tags.secret`, `rules[0].password`). Verify this against fixtures; the encoding has been stable but check `edge/` cases. When `IncludeSensitive` is false, walk each path and replace the leaf with `RedactedValue` (`"<sensitive>"`). `sensitive_paths` is emitted either way so the consumer knows what was redacted.
- `status` carries `tainted` when present, otherwise omitted.
- The v4 `private` field (opaque provider blob) is dropped. Never emit it.
- `check_results` is ignored in v1.
- Outputs marked `sensitive: true` have `value` redacted under the same opt-in.

## CLI

Binary name `terraform_state_reader`. Flags only, no subcommands in v1.

```
terraform_state_reader [flags] [path]

  path           state file; "-" or omitted reads stdin
  --kinds        comma list: meta,resource,output (default all)
  --mode         managed|data (default both)
  --type         glob on resource type, repeatable
  --address      glob on address, repeatable
  --include-sensitive
  --pretty       indented JSON instead of JSONL (debugging only)
  --summary      print counts by type to stderr and exit 0
```

Exit codes: 0 success, 1 parse or IO error, 2 usage error. Errors go to stderr, records go to stdout, never mixed.

The CLI is for testing and ad hoc use. It is not the integration surface. Do not grow it into a drift tool.

## Testing

- `go test -race ./...` must pass. No network in tests.
- Fixtures in `testdata/` are sanitised real states. Generate them with both `terraform` and `tofu` across at least two minor versions each. A Makefile target (`make fixtures`) regenerates them against LocalStack or the `null`/`local`/`random` providers; it is not part of the default test path.
- Golden tests: each fixture has an expected JSONL file under `testdata/golden/`. Update goldens only when the change in output is intentional, and say so in the commit.
- Table tests for address construction, provider parsing and sensitive path rendering. These are where the edge cases live.
- Edge fixtures: v3 state (must return `ErrUnsupportedVersion`), tofu encrypted state (must return `ErrEncryptedState`), empty state (`resources: []`), state with `count` and `for_each` instances, string index keys containing dots and quotes, module depth of 3+, aliased providers, tainted instances, nested sensitive paths.
- Fuzz the parser entry point with `go test -fuzz` on a short budget in CI.

## Code conventions

- `gofmt`, `go vet`, `golangci-lint` with the default linters plus `errorlint`, `gocritic`. Zero warnings.
- Wrap errors with `fmt.Errorf("...: %w", err)`. Sentinel errors are checked with `errors.Is`.
- Accept `context.Context` only where there is cancellable IO. `Parse` does not take one; `Stream` does.
- Prefer plain structs and functions over interfaces in this package. The consumer defines interfaces if it needs them.
- Unexported by default. Export only what is in the public API section above.
- Comments are complete sentences and explain why, not what.

## Writing and docs

- Plain ASCII punctuation. No em dashes, no `--` as punctuation, use `-`. No unicode arrows, write `->`.
- Australian spelling in prose (normalise, serialise, behaviour, licence).
- Matter of fact. No marketing language in README, comments or commit messages.
- README covers: what it is, install, CLI usage, library usage (a ten-line example), record schema, what is not supported.

## Release

- goreleaser builds static binaries for linux/darwin/windows on amd64 and arm64.
- Tag `vX.Y.Z`. Pre-1.0 is fine while the schema settles; aim to cut v1.0.0 once StackQL is consuming it.
- `go.mod` stays at zero non-stdlib dependencies for the `tfstate` package. The CLI may add a flag library if it earns its keep, but the stdlib `flag` package is probably enough.

## How StackQL consumes this

```go
import "github.com/stackql/terraform_state_reader/tfstate"

st, err := tfstate.Parse(r) // r is whatever the caller opened
if err != nil { ... }
for rec, err := range st.Records(tfstate.Options{Modes: []string{"managed"}}) {
    if err != nil { ... }
    // hand rec to the MCP tool response or the drift engine
}
```

The consumer owns: fetching the bytes, resource type mapping to StackQL fully qualified resources, identifier extraction for WHERE clauses, attribute name mapping, and drift comparison. If you find yourself adding any of those here, stop and put them in the consumer.

## Things to not do

- Do not add remote backend clients (S3, GCS, Azure) to this module. Pipe or let the caller fetch.
- Do not add a `show -json` compatibility layer. Different format, different purpose.
- Do not attempt to infer which tool wrote the state. `terraform_version` is set by both terraform and tofu and is not a reliable discriminator. Emit what is there.
- Do not rename, re-case or reshape attribute keys.
- Do not emit sensitive values without the explicit flag.
