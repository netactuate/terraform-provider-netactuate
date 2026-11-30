# The 20 newest events. Set before to the lowest event_id returned to read
# the 20 before those.
data "netactuate_cloud_routing_router_events" "example" {
  router_id = 12345
  limit     = 20
}

output "recent_changes" {
  value = [for e in data.netactuate_cloud_routing_router_events.example.events : "${e.occurred_on} ${e.summary}"]
}
