# <firewall_set_id>/<rule_id>. Rule IDs change whenever the set is published; take the current one from netactuate_firewall_rules.
terraform import netactuate_firewall_rule.example 12345/67890
