package netactuate

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/netactuate/gona/gona"
)

func routerVRFDataSourceArgs() map[string]*schema.Schema {
	return map[string]*schema.Schema{
		"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
		"vrf_id":    {Type: schema.TypeInt, Required: true, Description: "VRF ID."},
	}
}

func dataSourceCloudRoutingRouterVRFIPSecPeers() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["ipsec_peers"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "IPsec peers configured in the VRF. Pre-shared keys are not exposed.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"ipsec_peer_id":          {Type: schema.TypeInt, Computed: true, Description: "IPsec peer ID."},
			"name":                   {Type: schema.TypeString, Computed: true, Description: "IPsec peer name."},
			"description":            {Type: schema.TypeString, Computed: true, Description: "IPsec peer description."},
			"remote_id":              {Type: schema.TypeString, Computed: true, Description: "Remote peer identifier."},
			"local_id":               {Type: schema.TypeString, Computed: true, Description: "Local router identifier."},
			"do_initiate_connection": {Type: schema.TypeBool, Computed: true, Description: "Whether the router initiates the connection (true) or only responds (false)."},
			"peer_address":           {Type: schema.TypeString, Computed: true, Description: "Remote peer IPv4 address."},
			"overlay_ipv4":           {Type: schema.TypeString, Computed: true, Description: "Overlay tunnel IPv4 CIDR."},
			"overlay_ipv6":           {Type: schema.TypeString, Computed: true, Description: "Overlay tunnel IPv6 CIDR."},
		}},
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the IPsec peers in a cloud router VRF. Pre-shared keys are not exposed.",
		ReadContext: dataSourceCloudRoutingRouterVRFIPSecPeersRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFIPSecPeersRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	peers, err := m.(*ProviderClients).V3.ListRouterVRFIPSecPeers(routerID, vrfID)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(peers))
	for i, peer := range peers {
		out[i] = map[string]interface{}{
			"ipsec_peer_id":          peer.IPSecPeerID,
			"name":                   peer.Name,
			"description":            stringPtrOrEmpty(peer.Description),
			"remote_id":              peer.RemoteID,
			"local_id":               peer.LocalID,
			"do_initiate_connection": peer.DoInitiateConnection,
			"peer_address":           peer.PeerAddress,
			"overlay_ipv4":           stringPtrOrEmpty(peer.OverlayNetwork.IPv4),
			"overlay_ipv6":           stringPtrOrEmpty(peer.OverlayNetwork.IPv6),
		}
	}
	var diags diag.Diagnostics
	setValue("ipsec_peers", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-ipsec-peers", routerID, vrfID))
	return diags
}

func dataSourceCloudRoutingRouterVRFStaticRoutes() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["static_routes"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "Static routes configured in the VRF.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"route_id":      {Type: schema.TypeInt, Computed: true, Description: "Static route ID."},
			"network":       {Type: schema.TypeString, Computed: true, Description: "Destination network in CIDR notation."},
			"description":   {Type: schema.TypeString, Computed: true, Description: "Static route description."},
			"distance":      {Type: schema.TypeInt, Computed: true, Description: "Administrative distance, or 0 when not set."},
			"next_hop":      {Type: schema.TypeString, Computed: true, Description: "Next hop address, or empty when the route goes via an interface, tunnel or IPsec peer."},
			"interface_id":  {Type: schema.TypeInt, Computed: true, Description: "WireGuard interface the route goes via, or 0."},
			"tunnel_id":     {Type: schema.TypeInt, Computed: true, Description: "Tunnel the route goes via, or 0."},
			"ipsec_peer_id": {Type: schema.TypeInt, Computed: true, Description: "IPsec peer the route goes via, or 0."},
		}},
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the static routes in a cloud router VRF (the routes `netactuate_router_static_route` manages).",
		ReadContext: dataSourceCloudRoutingRouterVRFStaticRoutesRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFStaticRoutesRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	routes, err := m.(*ProviderClients).V3.ListRouterStaticRoutes(routerID, vrfID)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(routes))
	for i, route := range routes {
		out[i] = map[string]interface{}{
			"route_id":      route.RouteID,
			"network":       route.Network,
			"description":   route.Description,
			"distance":      intOrZero(route.Distance),
			"next_hop":      route.Via.NextHop,
			"interface_id":  intOrZero(route.Via.ReadInterfaceID()),
			"tunnel_id":     intOrZero(route.Via.ReadTunnelID()),
			"ipsec_peer_id": intOrZero(route.Via.ReadIPSecPeerID()),
		}
	}
	var diags diag.Diagnostics
	setValue("static_routes", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-static-routes", routerID, vrfID))
	return diags
}

func dataSourceCloudRoutingRouterVRFInterfaceWireguardPeers() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["interface_id"] = &schema.Schema{Type: schema.TypeInt, Required: true, Description: "WireGuard interface ID."}
	s["wireguard_peers"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "Peers of the WireGuard interface. Private and pre-shared keys are not exposed.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"wireguard_peer_id": {Type: schema.TypeInt, Computed: true, Description: "WireGuard peer ID."},
			"name":              {Type: schema.TypeString, Computed: true, Description: "WireGuard peer name."},
			"description":       {Type: schema.TypeString, Computed: true, Description: "WireGuard peer description."},
			"public_key":        {Type: schema.TypeString, Computed: true, Description: "The peer's public key."},
			"remote":            {Type: schema.TypeString, Computed: true, Description: "Endpoint the router dials, as address:port ([address]:port for IPv6), or empty when the peer dials in."},
			"allowed_ips": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Networks routed to this peer.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"network": {Type: schema.TypeString, Computed: true, Description: "Network in CIDR notation."},
				}},
			},
			"persistent_keepalive": {Type: schema.TypeInt, Computed: true, Description: "Persistent keepalive in seconds, or 0 when off or not set."},
		}},
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the peers of a WireGuard interface in a cloud router VRF. Private and pre-shared keys are not exposed.",
		ReadContext: dataSourceCloudRoutingRouterVRFInterfaceWireguardPeersRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFInterfaceWireguardPeersRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	interfaceID := d.Get("interface_id").(int)
	peers, err := m.(*ProviderClients).V3.ListRouterVRFInterfaceWireguardPeers(routerID, vrfID, interfaceID)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(peers))
	for i, peer := range peers {
		allowedIPs := make([]interface{}, len(peer.AllowedIPs))
		for j, ip := range peer.AllowedIPs {
			allowedIPs[j] = map[string]interface{}{"network": ip.Network}
		}
		out[i] = map[string]interface{}{
			"wireguard_peer_id":    peer.WireguardPeerID,
			"name":                 stringPtrOrEmpty(peer.Name),
			"description":          stringPtrOrEmpty(peer.Description),
			"public_key":           peer.PublicKey,
			"remote":               peer.Remote.String(),
			"allowed_ips":          allowedIPs,
			"persistent_keepalive": intOrZero(peer.PersistentKeepalive),
		}
	}
	var diags diag.Diagnostics
	setValue("wireguard_peers", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-interface-%d-wireguard-peers", routerID, vrfID, interfaceID))
	return diags
}

func dataSourceCloudRoutingRouterVRFFirewallRulesets() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["rulesets"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "Firewall rulesets configured in the VRF.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"ruleset_id":     {Type: schema.TypeInt, Computed: true, Description: "Firewall ruleset ID."},
			"name":           {Type: schema.TypeString, Computed: true, Description: "Ruleset name, or empty when not set."},
			"description":    {Type: schema.TypeString, Computed: true, Description: "Ruleset description."},
			"default_action": {Type: schema.TypeString, Computed: true, Description: "Action for traffic no rule matches."},
			"rule": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Rules in the ruleset.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"number":              {Type: schema.TypeInt, Computed: true, Description: "Rule number."},
					"action":              {Type: schema.TypeString, Computed: true, Description: "Rule action."},
					"protocol":            {Type: schema.TypeString, Computed: true, Description: "Protocol matched."},
					"source_address":      {Type: schema.TypeString, Computed: true, Description: "Source address matched."},
					"source_port":         {Type: schema.TypeString, Computed: true, Description: "Source port matched."},
					"destination_address": {Type: schema.TypeString, Computed: true, Description: "Destination address matched."},
					"destination_port":    {Type: schema.TypeString, Computed: true, Description: "Destination port matched."},
					"state": {
						Type:        schema.TypeList,
						Computed:    true,
						Description: "Connection states matched.",
						Elem:        &schema.Schema{Type: schema.TypeString},
					},
					"log":         {Type: schema.TypeBool, Computed: true, Description: "Whether matches are logged."},
					"description": {Type: schema.TypeString, Computed: true, Description: "Rule description."},
				}},
			},
		}},
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the firewall rulesets in a cloud router VRF, with their rules.",
		ReadContext: dataSourceCloudRoutingRouterVRFFirewallRulesetsRead,
		Schema:      s,
	}
}

func flattenDataSourceRouterVRFFirewallRules(rules []gona.RouterVRFFirewallRule) []interface{} {
	out := make([]interface{}, len(rules))
	for i, rule := range rules {
		var source, destination gona.RouterVRFFirewallMatch
		if rule.Source != nil {
			source = *rule.Source
		}
		if rule.Destination != nil {
			destination = *rule.Destination
		}
		states := make([]interface{}, len(rule.State))
		for j, state := range rule.State {
			states[j] = state
		}
		out[i] = map[string]interface{}{
			"number":              rule.Number,
			"action":              rule.Action,
			"protocol":            rule.Protocol,
			"source_address":      source.Address,
			"source_port":         source.Port,
			"destination_address": destination.Address,
			"destination_port":    destination.Port,
			"state":               states,
			"log":                 rule.Log,
			"description":         rule.Description,
		}
	}
	return out
}

func dataSourceCloudRoutingRouterVRFFirewallRulesetsRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	rulesets, err := m.(*ProviderClients).V3.ListRouterVRFFirewallRulesets(routerID, vrfID)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(rulesets))
	for i, ruleset := range rulesets {
		out[i] = map[string]interface{}{
			"ruleset_id":     ruleset.RulesetID,
			"name":           stringPtrOrEmpty(ruleset.Name),
			"description":    stringPtrOrEmpty(ruleset.Description),
			"default_action": ruleset.DefaultAction,
			"rule":           flattenDataSourceRouterVRFFirewallRules(ruleset.Rules),
		}
	}
	var diags diag.Diagnostics
	setValue("rulesets", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-firewall-rulesets", routerID, vrfID))
	return diags
}

func dataSourceCloudRoutingRouterVRFFirewallBindings() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["bindings"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "Firewall ruleset bindings configured in the VRF. `interface_name` is the router-side name recorded when the binding was made, kept even if the interface was later deleted. `chain` is `input` for direction `local`, otherwise `forward`, and matches the firewall counters view.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"binding_id":     {Type: schema.TypeInt, Computed: true, Description: "Firewall binding ID."},
			"ruleset_id":     {Type: schema.TypeInt, Computed: true, Description: "Bound firewall ruleset ID."},
			"interface_id":   {Type: schema.TypeInt, Computed: true, Description: "Bound interface ID, or 0."},
			"tunnel_id":      {Type: schema.TypeInt, Computed: true, Description: "Bound tunnel ID, or 0."},
			"direction":      {Type: schema.TypeString, Computed: true, Description: "Traffic direction the ruleset applies to."},
			"interface_name": {Type: schema.TypeString, Computed: true, Description: "Router-side interface name recorded when the binding was made. It is kept even if the interface was later deleted."},
			"chain":          {Type: schema.TypeString, Computed: true, Description: "Router firewall chain the binding is in: `input` for direction `local`, otherwise `forward`. It matches the firewall counters view."},
		}},
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the firewall ruleset bindings in a cloud router VRF.",
		ReadContext: dataSourceCloudRoutingRouterVRFFirewallBindingsRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFFirewallBindingsRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	bindings, err := m.(*ProviderClients).V3.ListRouterVRFFirewallBindings(routerID, vrfID)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(bindings))
	for i, binding := range bindings {
		out[i] = map[string]interface{}{
			"binding_id":     binding.BindingID,
			"ruleset_id":     binding.RulesetID,
			"interface_id":   intOrZero(binding.InterfaceID),
			"tunnel_id":      intOrZero(binding.TunnelID),
			"direction":      binding.Direction,
			"interface_name": binding.InterfaceName,
			"chain":          binding.Chain,
		}
	}
	var diags diag.Diagnostics
	setValue("bindings", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-firewall-bindings", routerID, vrfID))
	return diags
}

// routerNATRuleDataSourceSchema is the item schema shared by the SNAT and DNAT
// rule lists.
func routerNATRuleDataSourceSchema(idKey, kind string) map[string]*schema.Schema {
	return map[string]*schema.Schema{
		idKey:                    {Type: schema.TypeInt, Computed: true, Description: kind + " rule ID."},
		"description":            {Type: schema.TypeString, Computed: true, Description: kind + " rule description."},
		"ip_version":             {Type: schema.TypeInt, Computed: true, Description: "IP version, 4 or 6."},
		"protocol":               {Type: schema.TypeString, Computed: true, Description: "Protocol matched."},
		"match_interface_id":     {Type: schema.TypeInt, Computed: true, Description: "Interface matched, or 0."},
		"match_tunnel_id":        {Type: schema.TypeInt, Computed: true, Description: "Tunnel matched, or 0."},
		"match_ipsec_peer_id":    {Type: schema.TypeInt, Computed: true, Description: "IPsec peer matched, or 0."},
		"match_public_interface": {Type: schema.TypeBool, Computed: true, Description: "Whether the router's public interface is matched."},
		"match_network":          {Type: schema.TypeString, Computed: true, Description: "Network matched."},
		"match_port_start":       {Type: schema.TypeInt, Computed: true, Description: "First port matched, or 0."},
		"match_port_end":         {Type: schema.TypeInt, Computed: true, Description: "Last port matched, or 0."},
		"translation_network":    {Type: schema.TypeString, Computed: true, Description: "Network traffic is translated to."},
		"translation_port_start": {Type: schema.TypeInt, Computed: true, Description: "First translated port, or 0."},
		"translation_port_end":   {Type: schema.TypeInt, Computed: true, Description: "Last translated port, or 0."},
	}
}

// flattenDataSourceRouterNATRule maps the fields SNAT and DNAT rules share.
func flattenDataSourceRouterNATRule(ipVersion int, protocol, description string, match *gona.RouterVRFNATMatch, translationNetwork string, translationPort *gona.VPCPortRange) map[string]interface{} {
	out := map[string]interface{}{
		"description":            description,
		"protocol":               protocol,
		"match_interface_id":     0,
		"match_tunnel_id":        0,
		"match_ipsec_peer_id":    0,
		"match_public_interface": false,
		"match_network":          "",
		"match_port_start":       0,
		"match_port_end":         0,
		"translation_network":    translationNetwork,
		"translation_port_start": 0,
		"translation_port_end":   0,
	}
	if match != nil {
		out["match_interface_id"] = match.InterfaceID
		out["match_tunnel_id"] = match.TunnelID
		out["match_ipsec_peer_id"] = match.IPSecPeerID
		out["match_public_interface"] = match.IsPublicInterface
		out["match_network"] = match.Network
		if match.Port != nil {
			out["match_port_start"] = match.Port.Start
			out["match_port_end"] = match.Port.End
		}
	}
	if translationPort != nil {
		out["translation_port_start"] = translationPort.Start
		out["translation_port_end"] = translationPort.End
	}
	if ipVersion == 0 && match != nil {
		ipVersion = ipVersionFromNetwork(match.Network)
	}
	if ipVersion == 0 {
		ipVersion = ipVersionFromNetwork(translationNetwork)
	}
	out["ip_version"] = ipVersion
	return out
}

func dataSourceCloudRoutingRouterVRFSNATRules() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["snat_rules"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "Source NAT rules configured in the VRF.",
		Elem:        &schema.Resource{Schema: routerNATRuleDataSourceSchema("snat_rule_id", "SNAT")},
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the source NAT rules in a cloud router VRF.",
		ReadContext: dataSourceCloudRoutingRouterVRFSNATRulesRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFSNATRulesRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	rules, err := m.(*ProviderClients).V3.ListRouterVRFSNATRules(routerID, vrfID)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(rules))
	for i, rule := range rules {
		translationNetwork := ""
		var translationPort *gona.VPCPortRange
		if rule.Translation != nil {
			translationNetwork = rule.Translation.Network
			translationPort = rule.Translation.Port
		}
		item := flattenDataSourceRouterNATRule(rule.IPVersion, rule.Protocol, rule.Description, rule.Match, translationNetwork, translationPort)
		item["snat_rule_id"] = rule.SNATRuleID
		out[i] = item
	}
	var diags diag.Diagnostics
	setValue("snat_rules", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-snat-rules", routerID, vrfID))
	return diags
}

func dataSourceCloudRoutingRouterVRFDNATRules() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["dnat_rules"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "Destination NAT rules configured in the VRF.",
		Elem:        &schema.Resource{Schema: routerNATRuleDataSourceSchema("dnat_rule_id", "DNAT")},
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the destination NAT rules in a cloud router VRF.",
		ReadContext: dataSourceCloudRoutingRouterVRFDNATRulesRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFDNATRulesRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	rules, err := m.(*ProviderClients).V3.ListRouterVRFDNATRules(routerID, vrfID)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(rules))
	for i, rule := range rules {
		translationNetwork := ""
		var translationPort *gona.VPCPortRange
		if rule.Translation != nil {
			translationNetwork = rule.Translation.Network
			translationPort = rule.Translation.Port
		}
		item := flattenDataSourceRouterNATRule(rule.IPVersion, rule.Protocol, rule.Description, rule.Match, translationNetwork, translationPort)
		item["dnat_rule_id"] = rule.DNATRuleID
		out[i] = item
	}
	var diags diag.Diagnostics
	setValue("dnat_rules", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-dnat-rules", routerID, vrfID))
	return diags
}

func dataSourceCloudRoutingRouterVRFVRRPGroups() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["vrrp_groups"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "VRRP groups configured in the VRF. Authentication passwords are not exposed.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"vrrp_group_id": {Type: schema.TypeInt, Computed: true, Description: "VRRP group ID."},
			"name":          {Type: schema.TypeString, Computed: true, Description: "VRRP group name, or empty when not set."},
			"interface_id":  {Type: schema.TypeInt, Computed: true, Description: "Interface the group runs on."},
			"vrid":          {Type: schema.TypeInt, Computed: true, Description: "Virtual router ID."},
			"priority":      {Type: schema.TypeInt, Computed: true, Description: "VRRP priority."},
			"virtual_addresses": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Virtual addresses the group holds.",
				Elem:        &schema.Schema{Type: schema.TypeString},
			},
			"preempt":                    {Type: schema.TypeBool, Computed: true, Description: "Whether a higher-priority router takes over as master."},
			"advertise_interval_seconds": {Type: schema.TypeInt, Computed: true, Description: "Advertisement interval in seconds."},
		}},
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the VRRP groups in a cloud router VRF. Authentication passwords are not exposed.",
		ReadContext: dataSourceCloudRoutingRouterVRFVRRPGroupsRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFVRRPGroupsRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	groups, err := m.(*ProviderClients).V3.ListRouterVRFVRRPGroups(routerID, vrfID)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(groups))
	for i, group := range groups {
		addresses := make([]interface{}, len(group.VirtualAddresses))
		for j, address := range group.VirtualAddresses {
			addresses[j] = address
		}
		out[i] = map[string]interface{}{
			"vrrp_group_id":              group.VRRPGroupID,
			"name":                       stringPtrOrEmpty(group.Name),
			"interface_id":               group.InterfaceID,
			"vrid":                       group.VRID,
			"priority":                   group.Priority,
			"virtual_addresses":          addresses,
			"preempt":                    group.Preempt,
			"advertise_interval_seconds": group.AdvertiseIntervalSeconds,
		}
	}
	var diags diag.Diagnostics
	setValue("vrrp_groups", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-vrrp-groups", routerID, vrfID))
	return diags
}

func dataSourceCloudRoutingRouterVRFVLANAttachments() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["vlan_attachments"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "VLAN attachments in the VRF, in every state including detached.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"attachment_id":       {Type: schema.TypeInt, Computed: true, Description: "Attachment ID."},
			"kind":                {Type: schema.TypeString, Computed: true, Description: "Attachment kind."},
			"name":                {Type: schema.TypeString, Computed: true, Description: "Attachment name."},
			"ipv4_cidr":           {Type: schema.TypeString, Computed: true, Description: "The router's IPv4 address on the VLAN, in CIDR notation."},
			"state":               {Type: schema.TypeString, Computed: true, Description: "Attachment state, for example attached, failed or detached."},
			"failure_reason":      {Type: schema.TypeString, Computed: true, Description: "Why the attachment failed, or empty."},
			"mac":                 {Type: schema.TypeString, Computed: true, Description: "MAC address of the router's interface on the VLAN, or empty."},
			"attach_mode":         {Type: schema.TypeString, Computed: true, Description: "How the interface was attached, or empty."},
			"interface_id":        {Type: schema.TypeInt, Computed: true, Description: "Router interface ID for the attachment, or 0."},
			"requested_on":        {Type: schema.TypeString, Computed: true, Description: "When the attachment was requested, as an ISO 8601 UTC timestamp, or empty."},
			"attached_on":         {Type: schema.TypeString, Computed: true, Description: "When the attachment was attached, as an ISO 8601 UTC timestamp, or empty."},
			"failed_on":           {Type: schema.TypeString, Computed: true, Description: "When the attachment failed, as an ISO 8601 UTC timestamp, or empty."},
			"detach_requested_on": {Type: schema.TypeString, Computed: true, Description: "When the detach was requested, as an ISO 8601 UTC timestamp, or empty."},
			"detached_on":         {Type: schema.TypeString, Computed: true, Description: "When the attachment was detached, as an ISO 8601 UTC timestamp, or empty."},
			"state_updated_on":    {Type: schema.TypeString, Computed: true, Description: "When the state last changed, as an ISO 8601 UTC timestamp, or empty."},
		}},
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the VLAN attachments in a cloud router VRF with their state.",
		ReadContext: dataSourceCloudRoutingRouterVRFVLANAttachmentsRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFVLANAttachmentsRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	attachments, err := m.(*ProviderClients).V3.ListRouterVRFAttachments(routerID, vrfID)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(attachments))
	for i, attachment := range attachments {
		out[i] = map[string]interface{}{
			"attachment_id":       attachment.AttachmentID,
			"kind":                attachment.Kind,
			"name":                attachment.Name,
			"ipv4_cidr":           attachment.IPv4CIDR,
			"state":               attachment.State,
			"failure_reason":      stringPtrOrEmpty(attachment.FailureReason),
			"mac":                 stringPtrOrEmpty(attachment.MAC),
			"attach_mode":         stringPtrOrEmpty(attachment.AttachMode),
			"interface_id":        intOrZero(attachment.InterfaceID),
			"requested_on":        stringPtrOrEmpty(attachment.RequestedOn),
			"attached_on":         stringPtrOrEmpty(attachment.AttachedOn),
			"failed_on":           stringPtrOrEmpty(attachment.FailedOn),
			"detach_requested_on": stringPtrOrEmpty(attachment.DetachRequestedOn),
			"detached_on":         stringPtrOrEmpty(attachment.DetachedOn),
			"state_updated_on":    stringPtrOrEmpty(attachment.StateUpdatedOn),
		}
	}
	var diags diag.Diagnostics
	setValue("vlan_attachments", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-vlan-attachments", routerID, vrfID))
	return diags
}

func dataSourceCloudRoutingRouterVRFBGP() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["local_asn"] = &schema.Schema{Type: schema.TypeString, Computed: true, Description: "Local ASN, or empty when BGP has none."}
	s["bgp_router_id"] = &schema.Schema{Type: schema.TypeString, Computed: true, Description: "The VRF's BGP router ID, or empty when none is set."}
	s["networks"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "Networks announced over the VRF's BGP sessions.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"subnet": {Type: schema.TypeString, Computed: true, Description: "Announced network."},
		}},
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Reads a cloud router VRF's BGP settings. Neighbors are in `netactuate_cloud_routing_router_vrf_bgp_neighbors`.",
		ReadContext: dataSourceCloudRoutingRouterVRFBGPRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFBGPRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	bgp, err := m.(*ProviderClients).V3.GetRouterVRFBGP(routerID, vrfID)
	if err != nil {
		return diag.FromErr(err)
	}
	networks := make([]map[string]interface{}, len(bgp.Networks))
	for i, network := range bgp.Networks {
		networks[i] = map[string]interface{}{"subnet": network.Subnet}
	}
	var diags diag.Diagnostics
	setValue("local_asn", stringPtrOrEmpty(bgp.LocalAsn), d, &diags)
	setValue("bgp_router_id", stringPtrOrEmpty(bgp.BGPRouterID), d, &diags)
	setValue("networks", networks, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-bgp", routerID, vrfID))
	return diags
}

func dataSourceCloudRoutingRouterVRFOSPF() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["enabled"] = &schema.Schema{Type: schema.TypeBool, Computed: true, Description: "Whether OSPF is configured. When false, the lists are empty."}
	s["ospf_router_id"] = &schema.Schema{Type: schema.TypeString, Computed: true, Description: "OSPF router ID, or empty."}
	s["area"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "OSPF areas.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"area_id": {Type: schema.TypeString, Computed: true, Description: "Area ID, as a number or dotted quad."},
			"networks": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Networks in the area.",
				Elem:        &schema.Schema{Type: schema.TypeString},
			},
		}},
	}
	s["interface"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "OSPF interface settings.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"interface_id":   {Type: schema.TypeInt, Computed: true, Description: "Interface ID, or 0 for a tunnel."},
			"tunnel_id":      {Type: schema.TypeInt, Computed: true, Description: "Tunnel ID, or 0 for an interface."},
			"area":           {Type: schema.TypeString, Computed: true, Description: "Area the interface is in."},
			"network_type":   {Type: schema.TypeString, Computed: true, Description: "OSPF network type."},
			"cost":           {Type: schema.TypeInt, Computed: true, Description: "OSPF cost."},
			"hello_interval": {Type: schema.TypeInt, Computed: true, Description: "Hello interval in seconds."},
			"dead_interval":  {Type: schema.TypeInt, Computed: true, Description: "Dead interval in seconds."},
			"passive":        {Type: schema.TypeBool, Computed: true, Description: "Whether the interface is passive."},
		}},
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Reads a cloud router VRF's stored OSPF configuration (not live OSPF state).",
		ReadContext: dataSourceCloudRoutingRouterVRFOSPFRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFOSPFRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	ospf, err := m.(*ProviderClients).V3.GetRouterVRFOSPF(routerID, vrfID)
	if err != nil {
		return diag.FromErr(err)
	}
	areas := make([]map[string]interface{}, len(ospf.Areas))
	for i, area := range ospf.Areas {
		networks := make([]interface{}, len(area.Networks))
		for j, network := range area.Networks {
			networks[j] = string(network.Network)
		}
		areas[i] = map[string]interface{}{
			"area_id":  string(area.AreaID),
			"networks": networks,
		}
	}
	interfaces := make([]map[string]interface{}, len(ospf.Interfaces))
	for i, port := range ospf.Interfaces {
		interfaces[i] = map[string]interface{}{
			"interface_id":   intOrZero(port.InterfaceID),
			"tunnel_id":      intOrZero(port.TunnelID),
			"area":           string(port.Area),
			"network_type":   port.Type,
			"cost":           port.Cost,
			"hello_interval": port.Hello,
			"dead_interval":  port.Dead,
			"passive":        port.Passive,
		}
	}
	var diags diag.Diagnostics
	setValue("enabled", ospf.Enabled, d, &diags)
	setValue("ospf_router_id", stringPtrOrEmpty(ospf.OSPFRouterID), d, &diags)
	setValue("area", areas, d, &diags)
	setValue("interface", interfaces, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-ospf", routerID, vrfID))
	return diags
}

func dataSourceCloudRoutingRouterVRFDHCP() *schema.Resource {
	s := routerVRFDataSourceArgs()
	server := func() *schema.Resource {
		return &schema.Resource{Schema: map[string]*schema.Schema{
			"address": {Type: schema.TypeString, Computed: true, Description: "Server address."},
		}}
	}
	s["enabled"] = &schema.Schema{Type: schema.TypeBool, Computed: true, Description: "Whether the DHCP server is enabled."}
	s["interface_id"] = &schema.Schema{Type: schema.TypeInt, Computed: true, Description: "Interface the DHCP server listens on, or 0 when not set."}
	s["subnet"] = &schema.Schema{Type: schema.TypeString, Computed: true, Description: "Subnet served."}
	s["lease_timeout"] = &schema.Schema{Type: schema.TypeInt, Computed: true, Description: "Lease time in seconds."}
	s["do_ping_check"] = &schema.Schema{Type: schema.TypeBool, Computed: true, Description: "Whether an address is pinged before it is leased."}
	s["default_router_address"] = &schema.Schema{Type: schema.TypeString, Computed: true, Description: "Default gateway handed to clients."}
	s["client_domain_name"] = &schema.Schema{Type: schema.TypeString, Computed: true, Description: "Domain name handed to clients."}
	s["range"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "Address range leased, empty when none is set.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"first_address": {Type: schema.TypeString, Computed: true, Description: "First address in the range."},
			"last_address":  {Type: schema.TypeString, Computed: true, Description: "Last address in the range."},
		}},
	}
	s["domain_name_servers"] = &schema.Schema{Type: schema.TypeList, Computed: true, Description: "DNS servers handed to clients.", Elem: server()}
	s["ntp_servers"] = &schema.Schema{Type: schema.TypeList, Computed: true, Description: "NTP servers handed to clients.", Elem: server()}
	s["static_routes"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "Static routes handed to clients.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"network":  {Type: schema.TypeString, Computed: true, Description: "Destination network."},
			"next_hop": {Type: schema.TypeString, Computed: true, Description: "Next hop address."},
		}},
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Reads a cloud router VRF's DHCP server settings.",
		ReadContext: dataSourceCloudRoutingRouterVRFDHCPRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFDHCPRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	dhcp, err := m.(*ProviderClients).V3.GetRouterVRFDHCP(routerID, vrfID)
	if err != nil {
		return diag.FromErr(err)
	}
	ranges := []interface{}{}
	if dhcp.Range != nil {
		ranges = append(ranges, map[string]interface{}{
			"first_address": dhcp.Range.FirstAddress,
			"last_address":  dhcp.Range.LastAddress,
		})
	}
	servers := func(in []gona.RouterDHCPServer) []interface{} {
		out := make([]interface{}, len(in))
		for i, server := range in {
			out[i] = map[string]interface{}{"address": server.Address}
		}
		return out
	}
	routes := make([]interface{}, len(dhcp.StaticRoutes))
	for i, route := range dhcp.StaticRoutes {
		routes[i] = map[string]interface{}{"network": route.Network, "next_hop": route.NextHop}
	}
	var diags diag.Diagnostics
	setValue("enabled", dhcp.Enabled, d, &diags)
	setValue("interface_id", dhcp.InterfaceID, d, &diags)
	setValue("subnet", dhcp.Subnet, d, &diags)
	setValue("lease_timeout", dhcp.LeaseTimeout, d, &diags)
	setValue("do_ping_check", dhcp.DoPingCheck, d, &diags)
	setValue("default_router_address", dhcp.DefaultRouterAddress, d, &diags)
	setValue("client_domain_name", dhcp.ClientDomainName, d, &diags)
	setValue("range", ranges, d, &diags)
	setValue("domain_name_servers", servers(dhcp.DomainNameServers), d, &diags)
	setValue("ntp_servers", servers(dhcp.NTPServers), d, &diags)
	setValue("static_routes", routes, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-dhcp", routerID, vrfID))
	return diags
}
