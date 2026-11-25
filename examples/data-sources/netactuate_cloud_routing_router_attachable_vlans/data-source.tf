data "netactuate_cloud_routing_router_attachable_vlans" "example" {
  router_id = 12345
}

output "vlans" {
  value = { for v in data.netactuate_cloud_routing_router_attachable_vlans.example.vlans : v.name => v.customer_vlan_id }
}
