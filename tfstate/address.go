package tfstate

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Resource modes as they appear in state.
const (
	ModeManaged = "managed"
	ModeData    = "data"
)

// Address is a parsed resource instance address such as
// module.vpc.aws_subnet.private[0] or data.aws_ami.ubuntu.
type Address struct {
	// Module is the module path prefix without a trailing dot, for example
	// "module.vpc" or "module.a.module.b". Empty for the root module.
	Module string
	// Mode is ModeManaged or ModeData.
	Mode string
	Type string
	Name string
	// IndexKey is nil, an int or a string.
	IndexKey any
}

// String renders the address in Terraform's canonical form.
func (a Address) String() string {
	return formatAddress(a.Module, a.Mode, a.Type, a.Name, a.IndexKey)
}

// formatAddress builds [module.path.][data.]type.name[index].
func formatAddress(module, mode, typ, name string, indexKey any) string {
	var b strings.Builder
	if module != "" {
		b.WriteString(module)
		b.WriteByte('.')
	}
	if mode == ModeData {
		b.WriteString("data.")
	}
	b.WriteString(typ)
	b.WriteByte('.')
	b.WriteString(name)
	b.WriteString(formatIndexKey(indexKey))
	return b.String()
}

// formatIndexKey renders an index key as [0] for integers and ["key"] for
// strings, with Terraform's escaping for quotes and backslashes.
func formatIndexKey(key any) string {
	switch k := key.(type) {
	case nil:
		return ""
	case int:
		return "[" + strconv.Itoa(k) + "]"
	case int64:
		return "[" + strconv.FormatInt(k, 10) + "]"
	case string:
		return "[" + strconv.Quote(k) + "]"
	default:
		// Callers only ever pass the types above; anything else is a
		// programming error but must not panic in library code.
		return "[" + fmt.Sprint(k) + "]"
	}
}

// ParseAddress parses a resource instance address into its parts. It accepts
// the same forms that formatAddress produces: an optional module path, an
// optional data. prefix, type, name and an optional [index].
func ParseAddress(s string) (Address, error) {
	var a Address
	rest := s
	if rest == "" {
		return a, errors.New("empty address")
	}

	// Peel off module.<name> pairs. Module names cannot contain dots, so a
	// plain split is safe here.
	var mods []string
	for strings.HasPrefix(rest, "module.") {
		after := rest[len("module."):]
		dot := strings.IndexByte(after, '.')
		if dot <= 0 {
			return a, fmt.Errorf("address %q: module path without resource", s)
		}
		name := after[:dot]
		if idx := strings.IndexByte(name, '['); idx >= 0 {
			// Module instance keys (module.x["k"]) are part of the module
			// path for our purposes; include them verbatim. The key may
			// contain dots, so find the closing bracket properly.
			end := closingBracket(after, idx)
			if end < 0 {
				return a, fmt.Errorf("address %q: unterminated module index", s)
			}
			name = after[:end+1]
			dot = end + 1
			if dot >= len(after) || after[dot] != '.' {
				return a, fmt.Errorf("address %q: module path without resource", s)
			}
		}
		mods = append(mods, "module."+name)
		rest = after[dot+1:]
	}
	a.Module = strings.Join(mods, ".")

	a.Mode = ModeManaged
	if strings.HasPrefix(rest, "data.") {
		a.Mode = ModeData
		rest = rest[len("data."):]
	}

	dot := strings.IndexByte(rest, '.')
	if dot <= 0 {
		return a, fmt.Errorf("address %q: expected type.name", s)
	}
	a.Type = rest[:dot]
	rest = rest[dot+1:]

	bracket := strings.IndexByte(rest, '[')
	if bracket < 0 {
		if rest == "" {
			return a, fmt.Errorf("address %q: missing resource name", s)
		}
		a.Name = rest
		return a, nil
	}
	a.Name = rest[:bracket]
	if a.Name == "" {
		return a, fmt.Errorf("address %q: missing resource name", s)
	}
	key, err := parseIndexKeyLiteral(rest[bracket:])
	if err != nil {
		return a, fmt.Errorf("address %q: %w", s, err)
	}
	a.IndexKey = key
	return a, nil
}

// closingBracket returns the offset of the ] that closes the [ at s[open],
// skipping over a quoted string key (which may itself contain brackets and
// escaped quotes), or -1 if there is none.
func closingBracket(s string, open int) int {
	i := open + 1
	if i < len(s) && s[i] == '"' {
		i++
		for i < len(s) {
			switch s[i] {
			case '\\':
				i += 2
				continue
			case '"':
				if i+1 < len(s) && s[i+1] == ']' {
					return i + 1
				}
				return -1
			}
			i++
		}
		return -1
	}
	for ; i < len(s); i++ {
		if s[i] == ']' {
			return i
		}
	}
	return -1
}

// parseIndexKeyLiteral parses [0] or ["key"], which must span the whole input.
func parseIndexKeyLiteral(s string) (any, error) {
	if len(s) < 3 || s[0] != '[' || s[len(s)-1] != ']' {
		return nil, errors.New("malformed index")
	}
	inner := s[1 : len(s)-1]
	if inner[0] == '"' {
		key, err := strconv.Unquote(inner)
		if err != nil {
			return nil, fmt.Errorf("malformed string index %s: %w", inner, err)
		}
		return key, nil
	}
	n, err := strconv.Atoi(inner)
	if err != nil {
		return nil, fmt.Errorf("malformed integer index %s", inner)
	}
	return n, nil
}
