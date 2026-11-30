data "netactuate_cloud_routing_router_meshes" "example" {
  router_id = 12345
}

output "mesh_converged" {
  value = alltrue([for m in data.netactuate_cloud_routing_router_meshes.example.meshes : m.config_state == "converged"])
}
