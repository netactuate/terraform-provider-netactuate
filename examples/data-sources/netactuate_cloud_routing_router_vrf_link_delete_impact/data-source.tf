data "netactuate_cloud_routing_router_vrf_link_delete_impact" "example" {
  router_id = 12345
  vrf_id    = 12345
  tunnel_id = 12345
}

output "tunnel_deletable" {
  value = data.netactuate_cloud_routing_router_vrf_link_delete_impact.example.deletable
}
