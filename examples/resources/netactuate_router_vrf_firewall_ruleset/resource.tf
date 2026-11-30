# Rule blocks must be in ascending number order. A ruleset filters nothing
# until a netactuate_router_vrf_firewall_binding binds it.
resource "netactuate_router_vrf_firewall_ruleset" "edge" {
  router_id      = 12345
  vrf_id         = 12345
  name           = "edge-in"
  description    = "Inbound filter for the office LAN"
  default_action = "accept"

  rule {
    number = 10
    action = "accept"
    state  = ["established", "related"]
  }

  rule {
    number = 20
    action = "drop"
    state  = ["invalid"]
  }

  rule {
    number              = 30
    action              = "accept"
    protocol            = "tcp"
    source_address      = "192.0.2.0/24"
    destination_address = "10.0.0.0/24"
    destination_port    = "443"
    log                 = true
    description         = "HTTPS from the partner network"
  }

  rule {
    number   = 40
    action   = "accept"
    protocol = "47"
  }
}
