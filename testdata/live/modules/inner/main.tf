variable "name" {
  type = string
}

resource "null_resource" "inner" {
  triggers = {
    name = var.name
  }
}

module "leaf" {
  source = "../leaf"
  name   = "${var.name}-leaf"
}

output "leaf_ids" {
  value = module.leaf.ids
}
