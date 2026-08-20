variable "name" {
  type = string
}

resource "null_resource" "leaf" {
  count = 2
  triggers = {
    name = "${var.name}-${count.index}"
  }
}

output "ids" {
  value = null_resource.leaf[*].id
}
