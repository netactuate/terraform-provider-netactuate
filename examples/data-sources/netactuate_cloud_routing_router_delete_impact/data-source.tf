data "netactuate_cloud_routing_router_delete_impact" "example" {
  router_id = 12345
}

# Objects on other routers that point at this one. Remove them from their own
# configuration before deleting this router: Terraform does not remove them.
output "remote_objects" {
  value = flatten([
    for half in data.netactuate_cloud_routing_router_delete_impact.example.remote_halves : [
      for object in half.objects : "${half.label}: ${object.label}"
    ]
  ])
}
