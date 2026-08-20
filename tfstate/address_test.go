package tfstate

import (
	"reflect"
	"testing"
)

func TestFormatAddress(t *testing.T) {
	tests := []struct {
		name                     string
		module, mode, typ, rname string
		key                      any
		want                     string
	}{
		{"root managed", "", "managed", "aws_vpc", "main", nil, "aws_vpc.main"},
		{"root data", "", "data", "aws_ami", "ubuntu", nil, "data.aws_ami.ubuntu"},
		{"count", "", "managed", "aws_subnet", "private", 0, "aws_subnet.private[0]"},
		{"count large", "", "managed", "aws_subnet", "private", 12, "aws_subnet.private[12]"},
		{"for_each", "", "managed", "aws_subnet", "private", "a", `aws_subnet.private["a"]`},
		{"for_each dots", "", "managed", "aws_subnet", "private", "a.b", `aws_subnet.private["a.b"]`},
		{"for_each quote", "", "managed", "aws_subnet", "private", `a"b`, `aws_subnet.private["a\"b"]`},
		{"for_each backslash", "", "managed", "aws_subnet", "private", `a\b`, `aws_subnet.private["a\\b"]`},
		{"for_each unicode", "", "managed", "aws_subnet", "private", "é", `aws_subnet.private["é"]`},
		{"for_each empty", "", "managed", "aws_subnet", "private", "", `aws_subnet.private[""]`},
		{"module", "module.vpc", "managed", "aws_subnet", "private", 0, "module.vpc.aws_subnet.private[0]"},
		{"module deep", "module.a.module.b.module.c", "data", "aws_ami", "x", nil, "module.a.module.b.module.c.data.aws_ami.x"},
		{"module keyed", `module.a["k"].module.b[1]`, "managed", "null_resource", "x", nil, `module.a["k"].module.b[1].null_resource.x`},
		{"int64 key", "", "managed", "t", "n", int64(3), "t.n[3]"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := formatAddress(tc.module, tc.mode, tc.typ, tc.rname, tc.key)
			if got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestParseAddressRoundTrip(t *testing.T) {
	tests := []Address{
		{Mode: ModeManaged, Type: "aws_vpc", Name: "main"},
		{Mode: ModeData, Type: "aws_ami", Name: "ubuntu"},
		{Mode: ModeManaged, Type: "aws_subnet", Name: "private", IndexKey: 0},
		{Mode: ModeManaged, Type: "aws_subnet", Name: "private", IndexKey: 42},
		{Mode: ModeManaged, Type: "aws_subnet", Name: "private", IndexKey: "a.b"},
		{Mode: ModeManaged, Type: "aws_subnet", Name: "private", IndexKey: `q"uote`},
		{Mode: ModeManaged, Type: "aws_subnet", Name: "private", IndexKey: `back\slash`},
		{Mode: ModeManaged, Type: "aws_subnet", Name: "private", IndexKey: "with space"},
		{Mode: ModeManaged, Type: "aws_subnet", Name: "private", IndexKey: ""},
		{Module: "module.vpc", Mode: ModeManaged, Type: "aws_subnet", Name: "private", IndexKey: 1},
		{Module: "module.a.module.b.module.c", Mode: ModeData, Type: "aws_ami", Name: "x"},
		{Module: `module.a["k.k"].module.b[1]`, Mode: ModeManaged, Type: "null_resource", Name: "x", IndexKey: "z"},
		{Mode: ModeManaged, Type: "data_thing", Name: "x"},
		{Mode: ModeManaged, Type: "module_thing", Name: "x"},
	}
	for _, want := range tests {
		s := want.String()
		t.Run(s, func(t *testing.T) {
			got, err := ParseAddress(s)
			if err != nil {
				t.Fatalf("ParseAddress(%q): %v", s, err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %+v, want %+v", got, want)
			}
			if got.String() != s {
				t.Errorf("String() = %q, want %q", got.String(), s)
			}
		})
	}
}

func TestParseAddressErrors(t *testing.T) {
	for _, s := range []string{
		"",
		"aws_vpc",
		"aws_vpc.",
		".main",
		"module.vpc",
		"module.vpc.",
		"module.vpc.aws_vpc",
		"aws_vpc.main[",
		"aws_vpc.main[]",
		"aws_vpc.main[x]",
		`aws_vpc.main["unterminated]`,
		"aws_vpc.main[0]extra",
		"aws_vpc.[0]",
		`module.a["k.module.b.null_resource.x`,
	} {
		if _, err := ParseAddress(s); err == nil {
			t.Errorf("ParseAddress(%q) succeeded, want error", s)
		}
	}
}
