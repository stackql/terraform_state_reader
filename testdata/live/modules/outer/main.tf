variable "name" {
  type = string
}

resource "null_resource" "outer" {
  triggers = {
    name = var.name
  }
}

module "inner" {
  source = "../inner"
  name   = "${var.name}-inner"
}

output "leaf_ids" {
  value = module.inner.leaf_ids
}
