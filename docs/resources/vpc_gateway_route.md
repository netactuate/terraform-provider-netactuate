---
page_title: "netactuate_vpc_gateway_route Resource - netactuate"
subcategory: ""
description: |-
  Manages a static IPv4 route on a VPC gateway.
---

# netactuate_vpc_gateway_route (Resource)

Manages a static IPv4 route on a VPC gateway. Requires vapi3 permission `vpc.read` for reads and `vpc.gateway.manage` for writes. Each route has one next hop.

Create and update wait for `applied`. A route in `failed` state reports its failure reason and is not retried automatically by the server. For a route that fails after a successful create or on an update, Terraform plans an in-place update even when configuration is unchanged. Apply sends a PATCH to retry it. Editing the next hop or description also retries it. If create returns an error or times out after creating the route, Terraform marks the resource tainted. The next apply replaces it by deleting it, waiting for withdrawal, and creating it again. To keep the route and retry it in place, first run `terraform untaint` on the resource.

Changing `destination` or `vpc_id` requires replacement. Delete waits for withdrawal: the destination stays occupied while the route is `deleting`. Create waits for overlapping deleting routes to disappear, within the create timeout. The server refuses overlapping destinations, including `create_before_destroy` replacements that overlap the existing route. Minimum prefix length, reserved ranges, overlap and next-hop reachability are validated by the server.

Routes belonging to VPC attachments are managed by `netactuate_vpc_attachment` and cannot be imported or managed here.

## Example Usage

```terraform
resource "netactuate_vpc_gateway_route" "example" {
  vpc_id      = 12345
  destination = "192.168.60.0/24"
  next_hop    = "10.0.0.2"
  description = "Example static route"
}
```

## Schema

### Required

- `vpc_id` (Number) Parent VPC ID. Changing this requires replacement.
- `destination` (String) Canonical IPv4 prefix with no host bits. Changing this requires replacement.
- `next_hop` (String) IPv4 address without a prefix or zone, reachable in the VPC.

### Optional

- `description` (String) Description of 1 to 255 Unicode characters. Omit to clear it.

### Read-Only

- `id` (String) Resource import ID, `vpcId/routeId`.
- `route_id` (Number) Gateway route ID.
- `state` (String) Route state, including `pending`, `applied`, `failed` and `deleting`. A read of a deleting route removes it from Terraform state.
- `failure_reason` (String) Reason the route failed.
- `created_on` (String) Creation timestamp.
- `first_applied_on` (String) First application timestamp.

### Timeouts

The `timeouts` block accepts `create`, `update`, and `delete`, each defaulting to `30m`. Waiting for overlapping deleting routes and for the new route to apply shares one create timeout. Delete waits until the route disappears from the VPC route list. Failed or timed-out operations retain the ID once the route is created. A create error or timeout taints the resource, so the next apply replaces it (delete, wait, create), unless you first run `terraform untaint` to keep it and retry in place. A route that fails after a successful create or on an update can be retried in place.

## Import

Import ID: `<vpcId>/<routeId>`. The route must exist, have kind `static`, and not be deleting.

```shell
terraform import netactuate_vpc_gateway_route.example 12345/67890
```
