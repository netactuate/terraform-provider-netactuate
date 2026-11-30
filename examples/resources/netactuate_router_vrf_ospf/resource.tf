# The router ID comes from the dummy interface's address. Reference
# interface_id (or a tunnel's tunnel_id) rather than writing the ID, so that
# Terraform removes OSPF before the interface.
resource "netactuate_router_vrf_interface" "loopback" {
  ipv4_cidr = "192.0.2.1/32"
  name      = "ospf-loopback"
  router_id = 12345
  type      = "dummy"
  vrf_id    = 12345
}

resource "netactuate_router_vrf_tunnel" "peer" {
  endpoint_address_remote = "198.51.100.10"
  ip_key                  = 1000
  ipv4_cidr               = "10.255.0.1/30"
  mtu                     = 1476
  name                    = "ospf-peer"
  router_id               = 12345
  vrf_id                  = 12345
}

resource "netactuate_router_vrf_ospf" "example" {
  router_id = 12345
  vrf_id    = 12345

  area {
    area_id = "0.0.0.0"
  }

  interface {
    interface_id = netactuate_router_vrf_interface.loopback.interface_id
    area         = "0.0.0.0"
    network_type = "broadcast"
    passive      = false
  }

  interface {
    tunnel_id      = netactuate_router_vrf_tunnel.peer.tunnel_id
    area           = "0.0.0.0"
    network_type   = "point-to-point"
    cost           = 10
    hello_interval = 10
    dead_interval  = 40
  }
}
