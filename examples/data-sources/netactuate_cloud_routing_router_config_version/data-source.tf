data "netactuate_cloud_routing_router_config_versions" "newest" {
  router_id = 12345
  limit     = 1
}

locals {
  # A router with no stored versions has an empty list, so read the newest
  # version only when there is one.
  newest_version = try(data.netactuate_cloud_routing_router_config_versions.newest.versions[0].version, null)
}

# The newest stored version and what changed since the previous stored version.
data "netactuate_cloud_routing_router_config_version" "latest" {
  count     = local.newest_version == null ? 0 : 1
  router_id = 12345
  version   = local.newest_version
}

# A known version compared with an older one.
data "netactuate_cloud_routing_router_config_version" "since_baseline" {
  router_id = 12345
  version   = 7
  against   = 3
}

output "latest_changes" {
  value = try(jsondecode(data.netactuate_cloud_routing_router_config_version.latest[0].changes_json), null)
}
