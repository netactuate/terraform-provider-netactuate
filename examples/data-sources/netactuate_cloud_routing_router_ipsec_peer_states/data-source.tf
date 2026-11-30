data "netactuate_cloud_routing_router_ipsec_peer_states" "example" {
  router_id = 12345
}

output "ipsec_states" {
  value = { for p in data.netactuate_cloud_routing_router_ipsec_peer_states.example.peers : p.ipsec_peer_id => p.state }
}
