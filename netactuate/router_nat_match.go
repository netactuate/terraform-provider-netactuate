package netactuate

import (
	"fmt"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/netactuate/gona/gona"
)

// routerNATMatchKeys are a NAT rule's match targets; exactly one is set.
var routerNATMatchKeys = []string{"match_interface_id", "match_tunnel_id", "match_ipsec_peer_id", "match_public_interface"}

var routerNATProtocols = []string{"TCP", "UDP", "ICMP", "ALL"}

func validateRouterNATPublicInterface(i interface{}, path cty.Path) diag.Diagnostics {
	if !i.(bool) {
		return diag.Errorf("match_public_interface can only be true; to match another target, remove it and set that target instead")
	}
	return nil
}

func buildRouterNATMatch(d *schema.ResourceData, port *gona.VPCPortRange) *gona.RouterVRFNATMatch {
	return &gona.RouterVRFNATMatch{
		InterfaceID:       d.Get("match_interface_id").(int),
		TunnelID:          d.Get("match_tunnel_id").(int),
		IPSecPeerID:       d.Get("match_ipsec_peer_id").(int),
		IsPublicInterface: d.Get("match_public_interface").(bool),
		Network:           d.Get("match_network").(string),
		Port:              port,
	}
}

func setRouterNATMatch(d *schema.ResourceData, match *gona.RouterVRFNATMatch, diags *diag.Diagnostics) {
	setValue("match_interface_id", match.InterfaceID, d, diags)
	setValue("match_tunnel_id", match.TunnelID, d, diags)
	setValue("match_ipsec_peer_id", match.IPSecPeerID, d, diags)
	setValue("match_public_interface", match.IsPublicInterface, d, diags)
}

// checkRouterNATPorts refuses ports with ICMP and ALL.
func checkRouterNATPorts(diff *schema.ResourceDiff) error {
	protocol := diff.Get("protocol").(string)
	if protocol != "ICMP" && protocol != "ALL" {
		return nil
	}
	for _, key := range []string{"match_port_start", "match_port_end", "translation_port_start", "translation_port_end"} {
		if _, ok := diff.GetOk(key); ok {
			return fmt.Errorf("%s cannot be set when protocol is %s", key, protocol)
		}
	}
	return nil
}
