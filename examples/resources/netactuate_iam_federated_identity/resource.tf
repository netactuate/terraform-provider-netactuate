data "netactuate_iam_roles" "all" {}

resource "netactuate_iam_federated_identity" "ci" {
  name       = "ci-on-gcp"
  token_type = "google_id_token"
  subject    = "123456789012345678901" # the service account's unique ID
  role_ids   = [for r in data.netactuate_iam_roles.all.roles : r.id if r.slug == "operator"]

  acl {
    cidr = "203.0.113.0/24"
  }
}

output "audience" {
  value = netactuate_iam_federated_identity.ci.audience
}
