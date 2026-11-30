data "netactuate_cloud_routing_router_vrf_vlan_attachments" "example" {
  router_id = 12345
  vrf_id    = 12345
}

# Attachments that failed, with the reason.
output "failed_attachments" {
  value = {
    for a in data.netactuate_cloud_routing_router_vrf_vlan_attachments.example.vlan_attachments :
    a.name => a.failure_reason if a.state == "failed"
  }
}
