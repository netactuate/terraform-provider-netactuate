# Authentication passwords are not exposed.
data "netactuate_cloud_routing_router_vrf_vrrp_groups" "example" {
  router_id = 12345
  vrf_id    = 12345
}
