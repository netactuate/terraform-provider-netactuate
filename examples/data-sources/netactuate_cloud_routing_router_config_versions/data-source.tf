# The ten newest stored config versions. Set before to the lowest version
# returned to read the ten before those.
data "netactuate_cloud_routing_router_config_versions" "example" {
  router_id = 12345
  limit     = 10
}
