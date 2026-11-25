data "netactuate_cloud_routing_router_routing_legs" "example" {
  router_id = 12345
  vrf_id    = 12345
}

output "down_legs" {
  value = [for l in data.netactuate_cloud_routing_router_routing_legs.example.legs : l.leg_id if l.live_state == "finding"]
}
