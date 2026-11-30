data "netactuate_cloud_routing_constants" "example" {}

# Display text for a leg kind, as the portal shows it.
output "ipsec_peer_label" {
  value = data.netactuate_cloud_routing_constants.example.leg_kind_labels["ipsec-peer"]
}
