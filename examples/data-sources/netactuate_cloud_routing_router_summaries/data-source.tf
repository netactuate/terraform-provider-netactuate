data "netactuate_cloud_routing_router_summaries" "example" {
  router_ids = [12345, 12346]
}

output "bgp_sessions" {
  value = {
    for r in data.netactuate_cloud_routing_router_summaries.example.routers :
    r.name => "${r.bgp_established} of ${r.bgp_configured} (${r.health_bgp})"
  }
}
