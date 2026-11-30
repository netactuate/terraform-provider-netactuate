resource "netactuate_router_vrf_dnat_rule" "example" {
  ip_version          = 4
  match_interface_id  = 12345
  match_network       = "192.0.2.0/24"
  protocol            = "TCP"
  router_id           = 12345
  translation_network = "192.0.2.0/24"
  vrf_id              = 12345
}

# TCP 443 arriving over a tunnel.
resource "netactuate_router_vrf_dnat_rule" "tunnel" {
  ip_version             = 4
  match_tunnel_id        = 12345
  match_network          = "192.0.2.1/32"
  match_port_start       = 443
  protocol               = "TCP"
  router_id              = 12345
  translation_network    = "10.0.0.10/32"
  translation_port_start = 443
  vrf_id                 = 12345
}
