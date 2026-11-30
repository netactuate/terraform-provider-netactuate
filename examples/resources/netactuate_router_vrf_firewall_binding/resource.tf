# Reference the ruleset and the interface (or a tunnel's tunnel_id) rather
# than writing their IDs, so that Terraform destroys the binding before them.
resource "netactuate_router_vrf_interface" "lan" {
  ipv4_cidr = "10.0.0.1/24"
  name      = "office-lan"
  router_id = 12345
  type      = "dummy"
  vrf_id    = 12345
}

resource "netactuate_router_vrf_firewall_ruleset" "edge" {
  router_id      = 12345
  vrf_id         = 12345
  name           = "lan-out"
  default_action = "accept"

  rule {
    number = 10
    action = "drop"
    state  = ["invalid"]
  }
}

# With a drop or reject default_action, applying this blocks all unmatched
# traffic forwarded out of the interface. Review the plan before applying.
resource "netactuate_router_vrf_firewall_binding" "lan_out" {
  router_id    = 12345
  vrf_id       = 12345
  ruleset_id   = netactuate_router_vrf_firewall_ruleset.edge.ruleset_id
  interface_id = netactuate_router_vrf_interface.lan.interface_id
  direction    = "out"
}
