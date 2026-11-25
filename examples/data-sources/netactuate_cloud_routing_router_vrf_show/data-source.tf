# Runs the command on the router on every plan and refresh.
data "netactuate_cloud_routing_router_vrf_show" "ospf_neighbors" {
  router_id = 12345
  vrf_id    = 12345
  command   = "ospf-neighbor"
}

data "netactuate_cloud_routing_router_vrf_show" "bgp_neighbor" {
  router_id = 12345
  vrf_id    = 12345
  command   = "bgp-neighbor"
  neighbor  = "169.254.10.2"
}

output "ospf_neighbors" {
  value = data.netactuate_cloud_routing_router_vrf_show.ospf_neighbors.output_json
}
