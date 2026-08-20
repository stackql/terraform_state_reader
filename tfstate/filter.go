package tfstate

import (
	"fmt"
	"strings"
)

// Options controls which records are produced and whether sensitive values
// are exposed. The zero value emits everything with sensitive values
// redacted.
type Options struct {
	// IncludeSensitive emits sensitive attribute and output values as
	// stored. When false (the default) they are replaced by RedactedValue.
	IncludeSensitive bool
	// Kinds restricts the record kinds emitted. nil means all.
	Kinds []Kind
	// Modes restricts resource records to the listed modes ("managed",
	// "data"). nil means both.
	Modes []string
	// TypeGlobs restricts resource records to types matching any pattern,
	// for example "aws_*" or "google_compute_*". nil means all.
	TypeGlobs []string
	// AddressGlobs restricts resource records to addresses matching any
	// pattern, for example "module.vpc.*". nil means all.
	AddressGlobs []string
}

// Glob patterns support * (any run of characters, including dots and
// brackets) and ? (any single character). Character classes are not
// supported because [ and ] are common in resource addresses.
type filter struct {
	kinds     map[Kind]bool
	modes     map[string]bool
	typeGlobs []string
	addrGlobs []string
}

func (o Options) compile() (*filter, error) {
	f := &filter{}
	if len(o.Kinds) > 0 {
		f.kinds = make(map[Kind]bool, len(o.Kinds))
		for _, k := range o.Kinds {
			switch k {
			case KindMeta, KindResource, KindOutput:
				f.kinds[k] = true
			default:
				return nil, fmt.Errorf("unknown kind %q", k)
			}
		}
	}
	if len(o.Modes) > 0 {
		f.modes = make(map[string]bool, len(o.Modes))
		for _, m := range o.Modes {
			switch m {
			case ModeManaged, ModeData:
				f.modes[m] = true
			default:
				return nil, fmt.Errorf("unknown mode %q", m)
			}
		}
	}
	f.typeGlobs = o.TypeGlobs
	f.addrGlobs = o.AddressGlobs
	return f, nil
}

func (f *filter) wantKind(k Kind) bool      { return f.kinds == nil || f.kinds[k] }
func (f *filter) wantMode(m string) bool    { return f.modes == nil || f.modes[m] }
func (f *filter) wantType(t string) bool    { return matchAny(f.typeGlobs, t) }
func (f *filter) wantAddress(a string) bool { return matchAny(f.addrGlobs, a) }

func matchAny(globs []string, s string) bool {
	if len(globs) == 0 {
		return true
	}
	for _, g := range globs {
		if globMatch(g, s) {
			return true
		}
	}
	return false
}

// globMatch matches s against pattern using * and ? only. It is iterative
// with backtracking on the most recent star, which is linear in practice.
func globMatch(pattern, s string) bool {
	if !strings.ContainsAny(pattern, "*?") {
		return pattern == s
	}
	pi, si := 0, 0
	starP, starS := -1, -1
	for si < len(s) {
		switch {
		case pi < len(pattern) && pattern[pi] == '*':
			starP, starS = pi, si
			pi++
		case pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == s[si]):
			pi++
			si++
		case starP >= 0:
			starS++
			si = starS
			pi = starP + 1
		default:
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}
