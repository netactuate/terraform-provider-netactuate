data "netactuate_iam_permission_catalog" "all" {}

output "grantable_keys" {
  value = [for p in data.netactuate_iam_permission_catalog.all.permissions : p.key if p.blessed && !p.owner_only && !p.baseline]
}
