data "netactuate_cloud_routing_router_routing_live" "example" {
  router_id = 12345
  vrf_id    = 12345
  views     = ["bgp-neighbors:4", "routes:4"]
}

output "ipv4_routes" {
  value = jsondecode(one([
    for v in data.netactuate_cloud_routing_router_routing_live.example.routing_views : v.data_json
    if v.name == "routes" && v.ip_version == 4
  ]))
}
