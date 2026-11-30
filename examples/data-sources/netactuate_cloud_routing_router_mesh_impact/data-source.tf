data "netactuate_cloud_routing_router_mesh_impact" "example" {
  router_id = 12345
}

# Stop a plan that would join a mesh the router can't join as configured.
check "mesh_join" {
  assert {
    condition     = data.netactuate_cloud_routing_router_mesh_impact.example.allowed
    error_message = data.netactuate_cloud_routing_router_mesh_impact.example.reason
  }
}
