resource "netactuate_iam_role_assignment" "alice_viewer" {
  member = "alice@example.com"
  role   = "viewer"
}
