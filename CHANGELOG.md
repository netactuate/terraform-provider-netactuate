# Changelog

## Unreleased

### BUG FIXES

- The block namespace and block volume resources keep `storage_cluster_id`, `storage_pool` and `storage_namespace` in state when the API leaves them out, as it does with the storage cluster ID for a token that may only read storage. Before, a refresh with such a token emptied the value and changed everything built from it.
- The block volume, bucket, object store and block namespace resources warn on create, import or first read when the API returns no keys, and name the permission the token needs.
- `netactuate_nke_dns_addon` reads the zone, mode and zone ID the API reports, and waits for zone and mode changes and for removal.
- `netactuate_nke_storage_addon` sends an explicit `make_default = false`, sends only changed settings on update, reads `capacity` from the block namespace, and waits for removal. Changing `storage_class_name` replaces the add-on; volumes in the old class are not moved.
- `netactuate_nke_cluster` waits for a version upgrade to become active before the update finishes.
- `netactuate_nke_worker_node` drops nodes that are scheduled for deletion from state and waits for a delete to finish.
- Wait timeouts name the resource, its ID, the last state and the last message.
- `netactuate_cloud_firewall_set_binding` attaches and detaches through the firewall set, and notices when the server is no longer in the set.
- `netactuate_vpc_gateway_snat_rule` imports with `vpcId/ruleId`, or `vpcId/ruleId/ipVersion`.
- `netactuate_vpc_gateway_firewall_rule` treats `0.0.0.0/0`, `::/0` and an omitted `network` as the same value.
- `netactuate_router_vrf_interface_wireguard_peer` with a `remote` is replaced when an `allowed_ips` network changes.
- `netactuate_router_vrf_interface` is replaced when `type` changes.
- `netactuate_router_vrf_snat_rule` accepts TCP rules with match ports and no translation ports.
- `netactuate_router_ipsec` no longer accepts `hold` for `ike_dead_peer_detection_action`. The API refuses it.
- The block volume, bucket, object store and block namespace resources refuse a lower `capacity` at plan time, and show `total_capacity_gb` as known after apply when `capacity` changes.
- `sync_after_publish` on `netactuate_firewall_rule` defaults to false. Publishing already updates every attached server. Existing configurations that omit it show no change.
- `bgp.peer_asn` on VPC attachments is validated as an int64, so the provider builds again for the 32-bit release targets (linux, freebsd and windows 386, linux and freebsd arm). 64-bit builds accept 1 to 4294967295. A 32-bit build holds integers only up to 2147483647: it rejects a larger peer ASN at plan with the Terraform SDK error "must be a whole number", warns that gateway_asn (a 4-byte ASN) may not be readable, and the docs ask for a 64-bit Terraform build for the bgp block.
- CI cross-builds and vets the 32-bit targets on every pull request.

### FEATURES

- Add NKE node pool and cluster autoscaler addon resources, node pool listing, and storage availability data sources.

### ENHANCEMENTS

- Support aligned pod CIDRs from /16 to /22 and service CIDRs from /16 to /24 within RFC1918 or CGNAT, cluster network and egress modes, node limits, and worker public and private NIC information.
- Deprecate cluster do_autoscaling in favor of node pool autoscaling. Honor cluster create timeouts in client waits.
