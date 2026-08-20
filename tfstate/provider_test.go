package tfstate

import "testing"

func TestParseProvider(t *testing.T) {
	tests := []struct {
		raw  string
		want Provider
	}{
		{
			`provider["registry.terraform.io/hashicorp/aws"]`,
			Provider{Hostname: "registry.terraform.io", Namespace: "hashicorp", Name: "aws"},
		},
		{
			`provider["registry.terraform.io/hashicorp/aws"].west`,
			Provider{Hostname: "registry.terraform.io", Namespace: "hashicorp", Name: "aws", Alias: "west"},
		},
		{
			`provider["registry.opentofu.org/hashicorp/google"]`,
			Provider{Hostname: "registry.opentofu.org", Namespace: "hashicorp", Name: "google"},
		},
		{
			`provider["terraform.io/builtin/terraform"]`,
			Provider{Hostname: "terraform.io", Namespace: "builtin", Name: "terraform"},
		},
		{
			`module.child.provider["registry.terraform.io/hashicorp/aws"].west`,
			Provider{Hostname: "registry.terraform.io", Namespace: "hashicorp", Name: "aws", Alias: "west"},
		},
		{
			`module.a.module.b.provider["registry.terraform.io/hashicorp/null"]`,
			Provider{Hostname: "registry.terraform.io", Namespace: "hashicorp", Name: "null"},
		},
		{
			`module.provider.provider["registry.terraform.io/hashicorp/null"]`,
			Provider{Hostname: "registry.terraform.io", Namespace: "hashicorp", Name: "null"},
		},
		{`provider.aws`, Provider{Name: "aws"}},
		{`provider.aws.west`, Provider{Name: "aws", Alias: "west"}},
		{`provider["hashicorp/aws"]`, Provider{Hostname: "registry.terraform.io", Namespace: "hashicorp", Name: "aws"}},
		{`provider["aws"]`, Provider{Hostname: "registry.terraform.io", Namespace: "hashicorp", Name: "aws"}},
		{`provider[registry.terraform.io/hashicorp/aws]`, Provider{Hostname: "registry.terraform.io", Namespace: "hashicorp", Name: "aws"}},
		{`provider["a/b/c/d"]`, Provider{Hostname: "a/b", Namespace: "c", Name: "d"}},
		{`provider["registry.terraform.io/hashicorp/aws"`, Provider{}},
		{``, Provider{}},
		{`garbage`, Provider{}},
		{`providerx.aws`, Provider{}},
	}
	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			tc.want.Raw = tc.raw
			got := ParseProvider(tc.raw)
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
