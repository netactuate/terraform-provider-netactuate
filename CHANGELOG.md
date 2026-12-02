# Changelog

## Unreleased

### BUG FIXES

- `bgp.peer_asn` on VPC attachments is validated as an int64, so the provider builds again for the 32-bit release targets (linux, freebsd and windows 386, linux and freebsd arm). 64-bit builds accept 1 to 4294967295. A 32-bit build holds integers only up to 2147483647: it rejects a larger peer ASN at plan with the Terraform SDK error "must be a whole number", warns that gateway_asn (a 4-byte ASN) may not be readable, and the docs ask for a 64-bit Terraform build for the bgp block.
- CI cross-builds and vets the 32-bit targets on every pull request.

### FEATURES

- Add NKE node pool and cluster autoscaler addon resources, node pool listing, and storage availability data sources.

### ENHANCEMENTS

- Support aligned pod CIDRs from /16 to /22 and service CIDRs from /16 to /24 within RFC1918 or CGNAT, cluster network and egress modes, node limits, and worker public and private NIC information.
- Deprecate cluster do_autoscaling in favor of node pool autoscaling. Honor cluster create timeouts in client waits.
