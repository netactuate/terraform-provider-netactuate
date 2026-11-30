resource "netactuate_iam_role" "net_ops" {
  slug        = "net-ops"
  name        = "Network Operators"
  description = "VPC changes and API allowlist entries"

  permissions = {
    "cloud.vpc.manage"       = "account"
    "account.api-acl.manage" = "own"
  }
  delegable_permissions = ["cloud.vpc.manage"]
}
