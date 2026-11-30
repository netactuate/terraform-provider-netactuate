data "netactuate_cloud_routing_router_peer_candidates" "example" {
  router_id = 12345
}

output "peer_public_ips" {
  value = { for c in data.netactuate_cloud_routing_router_peer_candidates.example.candidates : c.name => c.ipv4_address }
}
