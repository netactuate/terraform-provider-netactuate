# Private and pre-shared keys are not exposed.
data "netactuate_cloud_routing_router_vrf_interface_wireguard_peers" "example" {
  router_id    = 12345
  vrf_id       = 12345
  interface_id = 12345
}
