package tfstate

import (
	"strings"
	"testing"
)

func TestGlobMatch(t *testing.T) {
	tests := []struct {
		pattern, s string
		want       bool
	}{
		{"aws_subnet", "aws_subnet", true},
		{"aws_subnet", "aws_subnets", false},
		{"aws_*", "aws_subnet", true},
		{"aws_*", "google_compute", false},
		{"*", "", true},
		{"*", "anything", true},
		{"", "", true},
		{"", "x", false},
		{"module.vpc.*", "module.vpc.aws_subnet.private[0]", true},
		{"module.vpc.*", "module.vpcx.aws_subnet.private", false},
		{"*.private[0]", "module.vpc.aws_subnet.private[0]", true},
		{"*.private[*]", `aws_subnet.private["a.b"]`, true},
		{"*private*", "aws_subnet.private", true},
		{"a?c", "abc", true},
		{"a?c", "ac", false},
		{"a*b*c", "aXXbYYc", true},
		{"a*b*c", "aXXbYY", false},
		{"**", "x", true},
		{"data.*", "data.aws_ami.x", true},
		{"data.*", "aws_ami.x", false},
		{"[0]", "[0]", true},
	}
	for _, tc := range tests {
		if got := globMatch(tc.pattern, tc.s); got != tc.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", tc.pattern, tc.s, got, tc.want)
		}
	}
}

func TestOptionsFilters(t *testing.T) {
	st, err := Parse(openFixture(t, "tofu/1.6.3.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	collect := func(opts Options) (kinds map[Kind]int, addrs []string) {
		kinds = map[Kind]int{}
		for rec, err := range st.Records(opts) {
			if err != nil {
				t.Fatal(err)
			}
			kinds[rec.Kind]++
			if rec.Kind == KindResource {
				addrs = append(addrs, rec.Resource.Address)
			}
		}
		return kinds, addrs
	}

	t.Run("all", func(t *testing.T) {
		kinds, _ := collect(Options{})
		if kinds[KindMeta] != 1 || kinds[KindResource] != 21 || kinds[KindOutput] != 5 {
			t.Errorf("counts = %v", kinds)
		}
	})
	t.Run("kinds", func(t *testing.T) {
		kinds, _ := collect(Options{Kinds: []Kind{KindOutput}})
		if kinds[KindMeta] != 0 || kinds[KindResource] != 0 || kinds[KindOutput] != 5 {
			t.Errorf("counts = %v", kinds)
		}
	})
	t.Run("mode data", func(t *testing.T) {
		_, addrs := collect(Options{Modes: []string{ModeData}})
		if len(addrs) != 1 || addrs[0] != "data.local_file.plain" {
			t.Errorf("addrs = %v", addrs)
		}
	})
	t.Run("mode managed", func(t *testing.T) {
		_, addrs := collect(Options{Modes: []string{ModeManaged}})
		if len(addrs) != 20 {
			t.Errorf("got %d managed, want 20", len(addrs))
		}
	})
	t.Run("type glob", func(t *testing.T) {
		_, addrs := collect(Options{TypeGlobs: []string{"random_*", "local_sensitive_file"}})
		if len(addrs) != 3 {
			t.Errorf("addrs = %v", addrs)
		}
	})
	t.Run("address glob", func(t *testing.T) {
		_, addrs := collect(Options{AddressGlobs: []string{"module.outer.module.inner.*"}})
		if len(addrs) != 3 {
			t.Errorf("addrs = %v", addrs)
		}
		for _, a := range addrs {
			if !strings.HasPrefix(a, "module.outer.module.inner.") {
				t.Errorf("unexpected %s", a)
			}
		}
	})
	t.Run("address glob with key", func(t *testing.T) {
		_, addrs := collect(Options{AddressGlobs: []string{`null_resource.keyed["with*"]`}})
		if len(addrs) != 3 {
			t.Errorf("addrs = %v", addrs)
		}
	})
	t.Run("filters combine with and", func(t *testing.T) {
		_, addrs := collect(Options{Modes: []string{ModeData}, TypeGlobs: []string{"null_*"}})
		if len(addrs) != 0 {
			t.Errorf("addrs = %v", addrs)
		}
	})
	t.Run("bad kind", func(t *testing.T) {
		for _, err := range st.Records(Options{Kinds: []Kind{"bogus"}}) {
			if err == nil {
				t.Fatal("expected error for unknown kind")
			}
			return
		}
		t.Fatal("no records yielded")
	})
	t.Run("bad mode", func(t *testing.T) {
		for _, err := range st.Records(Options{Modes: []string{"bogus"}}) {
			if err == nil {
				t.Fatal("expected error for unknown mode")
			}
			return
		}
		t.Fatal("no records yielded")
	})
}
