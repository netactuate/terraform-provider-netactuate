# Failover needs a peer router on a shared layer 2 segment, such as the
# ethernet interface of a VLAN attachment. With the dummy interface below the
# router has no peer and is always master.
resource "netactuate_router_vrf_interface" "lan" {
  ipv4_cidr = "10.0.0.2/24"
  name      = "office-lan"
  router_id = 12345
  type      = "dummy"
  vrf_id    = 12345
}

# Reference the interface rather than writing its ID, so that Terraform
# destroys the group before the interface.
resource "netactuate_router_vrf_vrrp_group" "gateway" {
  router_id         = 12345
  vrf_id            = 12345
  name              = "office-gateway"
  interface_id      = netactuate_router_vrf_interface.lan.interface_id
  vrid              = 10
  virtual_addresses = ["10.0.0.1/24"]
  priority          = 150
}
