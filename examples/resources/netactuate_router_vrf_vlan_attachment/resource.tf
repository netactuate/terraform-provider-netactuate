resource "netactuate_router_vrf_vlan_attachment" "example" {
  customer_vlan_id = 12345
  ipv4_cidr        = "192.0.2.1/24"
  name             = "example"
  router_id        = 12345
  vrf_id           = 12345
}
