resource "netactuate_api_acl" "office" {
  cidr        = "203.0.113.0/24"
  description = "office"
}
