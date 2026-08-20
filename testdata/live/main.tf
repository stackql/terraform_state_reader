# Live test and fixture configuration.
#
# Uses only providers that need no credentials and no network at apply time
# (null, random, local, plus the builtin terraform_data). The configuration is
# designed to exercise every shape the reader must handle: modules three deep,
# count and for_each (including keys with dots, quotes and spaces), aliased
# providers, data sources, tainted instances, sensitive attributes at the top
# level and nested, and sensitive and non-sensitive outputs.

provider "null" {}

provider "null" {
  alias = "secondary"
}

resource "null_resource" "plain" {
  triggers = {
    name = "plain"
  }
}

resource "null_resource" "aliased" {
  provider = null.secondary
  triggers = {
    name = "aliased"
  }
}

# Tainted after apply by the fixture script and the live test.
resource "null_resource" "tainted" {
  triggers = {
    name = "tainted"
  }
}

resource "null_resource" "counted" {
  count = 3
  triggers = {
    index = tostring(count.index)
  }
}

resource "null_resource" "keyed" {
  for_each = toset(["alpha", "with.dot", "with\"quote", "with space"])
  triggers = {
    key = each.key
  }
}

resource "random_password" "secret" {
  length  = 16
  special = false
}

resource "random_pet" "name" {
  length = 2
}

# A map element marked sensitive via the sensitive() function. The provider
# schema does not mark triggers sensitive, so the path in state is
# triggers.secret rather than the whole attribute.
resource "null_resource" "marked" {
  triggers = {
    public = "visible"
    secret = sensitive("hidden")
  }
}

# terraform_data stores an arbitrary value and preserves nested sensitivity
# marks, which produces nested sensitive paths such as input.rules[0].password.
resource "terraform_data" "nested" {
  input = {
    name = "nested"
    rules = [
      {
        port     = 443
        password = sensitive("p1")
      },
      {
        port     = 8443
        password = "not-secret"
      },
    ]
    big_number = 9007199254740993
  }
}

resource "local_sensitive_file" "secret" {
  content  = random_password.secret.result
  filename = "${path.module}/secret.txt"
}

resource "local_file" "plain" {
  content  = "hello"
  filename = "${path.module}/plain.txt"
}

data "local_file" "plain" {
  filename = local_file.plain.filename
}

module "outer" {
  source = "./modules/outer"
  name   = random_pet.name.id
}

output "pet" {
  value = random_pet.name.id
}

output "password" {
  value     = random_password.secret.result
  sensitive = true
}

output "keyed_ids" {
  value = { for k, v in null_resource.keyed : k => v.id }
}

output "nested_ids" {
  value = module.outer.leaf_ids
}

output "structured" {
  value = {
    count = length(null_resource.counted)
    names = [for r in null_resource.counted : r.id]
  }
}
