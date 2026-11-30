data "netactuate_iam_roles" "all" {}

output "role_ids" {
  value = { for r in data.netactuate_iam_roles.all.roles : r.slug => r.id }
}
