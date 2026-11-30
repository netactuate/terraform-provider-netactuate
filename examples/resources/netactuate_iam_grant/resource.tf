resource "netactuate_iam_grant" "alice_api_acls" {
  member = "alice@example.com"
  key    = "account.api-acl.manage"
  scope  = "account"
}
