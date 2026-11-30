data "netactuate_cloud_routing_router_firewall_counters" "example" {
  router_id = 12345
}

# Packets matched per rule of each customer ruleset.
output "customer_rule_packets" {
  value = {
    for rs in data.netactuate_cloud_routing_router_firewall_counters.example.rulesets :
    rs.name => { for r in rs.rules : r.rule => r.packets } if rs.ruleset_id != 0
  }
}
