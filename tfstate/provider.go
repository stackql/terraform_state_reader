package tfstate

import (
	"strconv"
	"strings"
)

// Provider is a provider configuration address parsed from the raw string
// stored in state. Raw is always the original string.
type Provider struct {
	// Hostname is the registry host, for example registry.terraform.io or
	// registry.opentofu.org. Empty for the legacy provider.NAME form.
	Hostname string `json:"hostname"`
	// Namespace is the registry namespace, for example hashicorp. Empty for
	// the legacy form.
	Namespace string `json:"namespace"`
	// Name is the provider's local name, for example aws.
	Name string `json:"name"`
	// Alias is the configuration alias, empty for the default configuration.
	Alias string `json:"alias"`
	// Raw is the provider string exactly as it appears in state.
	Raw string `json:"raw"`
}

// ParseProvider normalises the provider strings found in v4 state:
//
//	provider["registry.terraform.io/hashicorp/aws"]
//	provider["registry.terraform.io/hashicorp/aws"].west
//	module.child.provider["registry.terraform.io/hashicorp/aws"].west
//	provider.aws
//	provider.aws.west
//
// Unrecognised input yields a Provider with only Raw set. Parsing never
// fails; the raw string is always preserved for the consumer.
func ParseProvider(raw string) Provider {
	p := Provider{Raw: raw}
	s := raw

	// Provider configurations can be scoped to a module
	// (module.x.provider[...]); the module path is not part of the provider
	// identity so drop it.
	if i := lastProviderToken(s); i >= 0 {
		s = s[i:]
	}

	switch {
	case strings.HasPrefix(s, "provider["):
		end := strings.IndexByte(s, ']')
		if end < 0 {
			return p
		}
		quoted := s[len("provider["):end]
		src, err := strconv.Unquote(quoted)
		if err != nil {
			// Tolerate unquoted source strings, which never appear in real
			// state but cost nothing to accept.
			src = quoted
		}
		p.Hostname, p.Namespace, p.Name = splitSource(src)
		rest := s[end+1:]
		if strings.HasPrefix(rest, ".") {
			p.Alias = rest[1:]
		}
	case strings.HasPrefix(s, "provider."):
		parts := strings.SplitN(s[len("provider."):], ".", 2)
		p.Name = parts[0]
		if len(parts) == 2 {
			p.Alias = parts[1]
		}
	}
	return p
}

// lastProviderToken returns the offset of the final "provider[" or
// "provider." token that starts either at the beginning of s or after a dot,
// or -1 if there is none.
func lastProviderToken(s string) int {
	best := -1
	for i := 0; i+len("provider") < len(s); i++ {
		if i > 0 && s[i-1] != '.' {
			continue
		}
		if !strings.HasPrefix(s[i:], "provider") {
			continue
		}
		switch s[i+len("provider")] {
		case '[', '.':
			best = i
		}
	}
	return best
}

// splitSource splits hostname/namespace/name. Short forms are resolved the
// way Terraform resolves them: namespace/name defaults the hostname to
// registry.terraform.io and a bare name additionally defaults the namespace
// to hashicorp. State files always carry the full form, so this is mainly
// for robustness.
func splitSource(src string) (hostname, namespace, name string) {
	parts := strings.Split(src, "/")
	switch len(parts) {
	case 3:
		return parts[0], parts[1], parts[2]
	case 2:
		return "registry.terraform.io", parts[0], parts[1]
	case 1:
		return "registry.terraform.io", "hashicorp", parts[0]
	default:
		// More than three segments is not a valid source; keep the last
		// three so the name is still right and let the consumer see Raw.
		n := len(parts)
		return strings.Join(parts[:n-2], "/"), parts[n-2], parts[n-1]
	}
}
