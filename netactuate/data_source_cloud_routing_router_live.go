package netactuate

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

// cloudRoutingLiveNote is appended to the description of each data source that reads the router.
const cloudRoutingLiveNote = " The router is read on every refresh, so the values can change between plans."

func dataSourceCloudRoutingRouterRoutingLegs() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists every connection of a cloud router in one VRF as a leg: its saved configuration joined with what the router reports now. " +
			"A leg's `live_state` is measured (up), finding (down), not_instrumented (nothing measures it) or unavailable (the read that measures it failed)." +
			cloudRoutingLiveNote,
		ReadContext: dataSourceCloudRoutingRouterRoutingLegsRead,
		Schema: map[string]*schema.Schema{
			"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"vrf_id":    {Type: schema.TypeInt, Required: true, Description: "VRF ID."},
			"live": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     true,
				Description: "Whether to read the router. When false, every leg is not_instrumented.",
			},
			"leg_id": {
				Type:             schema.TypeString,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringMatch(regexp.MustCompile(`^[a-z-]+:\S+$`), "must be kind:id, like interface:12")),
				Description:      "Return only this leg, as kind:id, like interface:12. A leg that doesn't exist is an error.",
			},
			"health_state":      {Type: schema.TypeString, Computed: true, Description: "up, partial, down, unknown or none: any leg down is down, unavailable legs make it partial or unknown, not_instrumented legs never count."},
			"health_down":       {Type: schema.TypeInt, Computed: true, Description: "Number of legs down."},
			"health_unmeasured": {Type: schema.TypeInt, Computed: true, Description: "Number of unavailable legs."},
			"live_unreachable":  {Type: schema.TypeBool, Computed: true, Description: "Whether a live source on the router could not be read."},
			"legs": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Legs of the VRF.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"leg_id":            {Type: schema.TypeString, Computed: true, Description: "Leg ID, as kind:id."},
					"kind":              {Type: schema.TypeString, Computed: true, Description: "interface, attachment, tunnel, ipsec-peer, bgp-neighbor, static-route, wireguard-peer or mesh-leg."},
					"object_id":         {Type: schema.TypeString, Computed: true, Description: "ID of the configured object as text, or empty for a mesh leg."},
					"near_label":        {Type: schema.TypeString, Computed: true, Description: "Name of the router's end."},
					"near_interface_id": {Type: schema.TypeString, Computed: true, Description: "Interface ID of the router's end as text, or empty."},
					"near_device_name":  {Type: schema.TypeString, Computed: true, Description: "Device name on the router, or empty."},
					"owned_by":          {Type: schema.TypeString, Computed: true, Description: "you, or netactuate for platform-managed legs."},
					"far_label":         {Type: schema.TypeString, Computed: true, Description: "Name of the far end."},
					"far_address":       {Type: schema.TypeString, Computed: true, Description: "Address of the far end, or empty."},
					"far_via":           {Type: schema.TypeString, Computed: true, Description: "Next hop or link the leg goes through, or empty."},
					"far_asn":           {Type: schema.TypeInt, Computed: true, Description: "Remote ASN of a BGP leg, or 0."},
					"admin_down":        {Type: schema.TypeBool, Computed: true, Description: "Whether the leg is administratively down."},
					"live_state":        {Type: schema.TypeString, Computed: true, Description: "measured, finding, not_instrumented or unavailable."},
					"session_state":     {Type: schema.TypeString, Computed: true, Description: "State the router reports, for example Established or link up, or empty."},
					"evidence_code":     {Type: schema.TypeString, Computed: true, Description: "Evidence code, a key of `evidence_templates` in `netactuate_cloud_routing_constants`, or empty."},
					"since":             {Type: schema.TypeString, Computed: true, Description: "When a BGP session was established, or empty."},
					"prefixes_received": {Type: schema.TypeInt, Computed: true, Description: "Prefixes received on a BGP leg, or 0."},
					"prefixes_sent":     {Type: schema.TypeInt, Computed: true, Description: "Prefixes sent on a BGP leg, or 0."},
					"underlying_kind":   {Type: schema.TypeString, Computed: true, Description: "Kind of link a BGP leg runs over, unknown when it can't be determined, or empty."},
					"underlying_id":     {Type: schema.TypeString, Computed: true, Description: "ID of that link as text, or empty."},
					"underlying_name":   {Type: schema.TypeString, Computed: true, Description: "Name of that link, or empty."},
					"underlying_state":  {Type: schema.TypeString, Computed: true, Description: "live_state of that link's leg, or empty."},
					"config_read_at":    {Type: schema.TypeString, Computed: true, Description: "When the saved configuration was read, or empty."},
					"live_read_at":      {Type: schema.TypeString, Computed: true, Description: "When the live state was read, or empty."},
				}},
			},
		},
	}
}

func dataSourceCloudRoutingRouterRoutingLegsRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	legID := d.Get("leg_id").(string)
	resp, err := m.(*ProviderClients).V3.GetRouterRoutingLegs(routerID, vrfID, gona.RouterRoutingLegsOptions{
		NoLive: !d.Get("live").(bool),
		LegID:  legID,
	})
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(resp.Legs))
	for i, leg := range resp.Legs {
		row := map[string]interface{}{
			"leg_id":            leg.LegID,
			"kind":              leg.Kind,
			"object_id":         string(leg.Config.ObjectID),
			"near_label":        leg.Near.Label,
			"near_interface_id": string(leg.Near.InterfaceID),
			"near_device_name":  stringPtrOrEmpty(leg.Near.DeviceName),
			"owned_by":          leg.Near.OwnedBy,
			"far_label":         leg.Far.Label,
			"far_address":       stringPtrOrEmpty(leg.Far.Address),
			"far_via":           stringPtrOrEmpty(leg.Far.Via),
			"admin_down":        leg.Config.AdminDown,
			"live_state":        leg.Live.State,
			"session_state":     stringPtrOrEmpty(leg.Live.SessionState),
			"evidence_code":     stringPtrOrEmpty(leg.Live.EvidenceCode),
			"since":             stringPtrOrEmpty(leg.Live.Since),
			"config_read_at":    stringPtrOrEmpty(leg.Freshness.ConfigReadAt),
			"live_read_at":      stringPtrOrEmpty(leg.Freshness.LiveReadAt),
		}
		if leg.Far.ASN != nil {
			row["far_asn"] = int(*leg.Far.ASN)
		}
		if p := leg.Live.Prefixes; p != nil {
			row["prefixes_received"] = intOrZero(p.Received)
			row["prefixes_sent"] = intOrZero(p.Sent)
		}
		if u := leg.Underlying; u != nil {
			row["underlying_kind"] = u.Kind
			row["underlying_id"] = string(u.ID)
			row["underlying_name"] = stringPtrOrEmpty(u.Name)
			row["underlying_state"] = stringPtrOrEmpty(u.State)
		}
		out[i] = row
	}
	var diags diag.Diagnostics
	setValue("legs", out, d, &diags)
	setValue("health_state", resp.Meta.Health.State, d, &diags)
	setValue("health_down", resp.Meta.Health.Down, d, &diags)
	setValue("health_unmeasured", resp.Meta.Health.Unmeasured, d, &diags)
	setValue("live_unreachable", resp.Meta.LiveUnreachable, d, &diags)
	id := fmt.Sprintf("cloud-router-%d-vrf-%d-legs", routerID, vrfID)
	if legID != "" {
		id += "-" + legID
	}
	d.SetId(id)
	return diags
}

// routingLiveViewPattern matches the views argument, as name:ipVersion.
var routingLiveViewPattern = regexp.MustCompile(`^((ospf-neighbors|wireguard|vrrp|bgp-summary|interfaces):4|(routes|bgp-neighbors):[46])$`)

// routingLiveSource names a freshness key (an API path) by the source it measures.
func routingLiveSource(path string) string {
	switch {
	case strings.HasSuffix(path, "/overview"):
		return "overview"
	case strings.HasSuffix(path, "/view/ipSec/peers"):
		return "ipsec"
	default:
		return "routing"
	}
}

func dataSourceCloudRoutingRouterRoutingLive() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Reads the live routing views, routing overview and IPsec peer state of a cloud router's VRF in one read. " +
			"A source that does not answer within 10 seconds is unreachable in `sources` and empty here; the others are still returned. " +
			"After a failed read, the last complete snapshot may be returned, marked `stale`. " +
			"View data is passed through as JSON because each view has its own shape." + cloudRoutingLiveNote,
		ReadContext: dataSourceCloudRoutingRouterRoutingLiveRead,
		Schema: map[string]*schema.Schema{
			"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"vrf_id":    {Type: schema.TypeInt, Required: true, Description: "VRF ID."},
			"views": {
				Type:     schema.TypeList,
				Optional: true,
				Elem: &schema.Schema{
					Type: schema.TypeString,
					ValidateDiagFunc: validation.ToDiagFunc(validation.StringMatch(routingLiveViewPattern,
						"must be name:ipVersion: bgp-neighbors or routes with 4 or 6, or interfaces, wireguard, vrrp, ospf-neighbors or bgp-summary with 4")),
				},
				Description: "Views to read, as name:ipVersion, like interfaces:4 or routes:6. Defaults to bgp-neighbors, interfaces, routes, " +
					"wireguard, vrrp and ospf-neighbors for IPv4, and bgp-neighbors and routes for IPv6.",
			},
			"read_at": {Type: schema.TypeString, Computed: true, Description: "When the snapshot was read."},
			"stale":   {Type: schema.TypeBool, Computed: true, Description: "Whether this is the last complete snapshot, served because a read failed."},
			"sources": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Read state of each source, ordered by name.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"source":  {Type: schema.TypeString, Computed: true, Description: "routing, overview or ipsec."},
					"state":   {Type: schema.TypeString, Computed: true, Description: "current or unreachable."},
					"read_at": {Type: schema.TypeString, Computed: true, Description: "When the source was read, or empty."},
				}},
			},
			"routing_views": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Routing views, ordered by name and IP version.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"name":       {Type: schema.TypeString, Computed: true, Description: "View name."},
					"ip_version": {Type: schema.TypeInt, Computed: true, Description: "IP version, 4 or 6."},
					"state":      {Type: schema.TypeString, Computed: true, Description: "not_instrumented when the view could not be read, otherwise empty."},
					"reason":     {Type: schema.TypeString, Computed: true, Description: "Why the view could not be read, or empty."},
					"data_json":  {Type: schema.TypeString, Computed: true, Description: "View data as compact JSON, or null."},
				}},
			},
			"overview_json": rawJSONDataSourceSchema("Routing overview as compact JSON (as `netactuate_cloud_routing_router_routing_overview` returns it, without secrets), or null when it did not answer."),
			"ipsec_peers":   ipsecPeerStatesSchema(),
		},
	}
}

func dataSourceCloudRoutingRouterRoutingLiveRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	var views []gona.RouterRoutingViewSelector
	for _, raw := range d.Get("views").([]interface{}) {
		parts := strings.SplitN(raw.(string), ":", 2)
		version, err := strconv.Atoi(parts[1])
		if err != nil {
			return diag.Errorf("view %q: %v", raw, err)
		}
		views = append(views, gona.RouterRoutingViewSelector{Name: parts[0], IPVersion: version})
	}
	live, err := m.(*ProviderClients).V3.GetRouterRoutingLive(routerID, vrfID, views)
	if err != nil {
		return diag.FromErr(err)
	}

	sources := make([]map[string]interface{}, 0, len(live.Freshness))
	for path, fresh := range live.Freshness {
		sources = append(sources, map[string]interface{}{
			"source":  routingLiveSource(path),
			"state":   fresh.State,
			"read_at": stringPtrOrEmpty(fresh.ReadAt),
		})
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i]["source"].(string) < sources[j]["source"].(string) })

	routing := append([]gona.RouterRoutingLiveView(nil), live.Routing...)
	sort.SliceStable(routing, func(i, j int) bool {
		if routing[i].Name != routing[j].Name {
			return routing[i].Name < routing[j].Name
		}
		return routing[i].IPVersion < routing[j].IPVersion
	})
	routingViews := make([]map[string]interface{}, len(routing))
	for i, view := range routing {
		data, err := compactSurfaceJSON(view.Data)
		if err != nil {
			return diag.FromErr(err)
		}
		routingViews[i] = map[string]interface{}{
			"name":       view.Name,
			"ip_version": view.IPVersion,
			"state":      view.State,
			"reason":     view.Reason,
			"data_json":  data,
		}
	}
	overview, err := compactSurfaceJSON(live.Overview)
	if err != nil {
		return diag.FromErr(err)
	}

	var diags diag.Diagnostics
	setValue("read_at", live.ReadAt, d, &diags)
	setValue("stale", live.Stale, d, &diags)
	setValue("sources", sources, d, &diags)
	setValue("routing_views", routingViews, d, &diags)
	setValue("overview_json", overview, d, &diags)
	setValue("ipsec_peers", flattenIPSecPeerStates(live.IPSec), d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-routing-live", routerID, vrfID))
	return diags
}

func ipsecPeerStatesSchema() *schema.Schema {
	return &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "IPsec peers with a security association on the router, ordered by peer ID.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"ipsec_peer_id": {Type: schema.TypeInt, Computed: true, Description: "IPsec peer ID."},
			"state":         {Type: schema.TypeString, Computed: true, Description: "IKE SA state as the router reports it, for example ESTABLISHED."},
			"initiator_spi": {Type: schema.TypeString, Computed: true, Description: "Initiator SPI."},
			"responder_spi": {Type: schema.TypeString, Computed: true, Description: "Responder SPI."},
		}},
	}
}

func flattenIPSecPeerStates(peers []gona.RouterIPSecPeerState) []map[string]interface{} {
	sorted := append([]gona.RouterIPSecPeerState(nil), peers...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].IPSecPeerID < sorted[j].IPSecPeerID })
	out := make([]map[string]interface{}, len(sorted))
	for i, peer := range sorted {
		out[i] = map[string]interface{}{
			"ipsec_peer_id": peer.IPSecPeerID,
			"state":         peer.State,
			"initiator_spi": peer.InitiatorSPI,
			"responder_spi": peer.ResponderSPI,
		}
	}
	return out
}

func dataSourceCloudRoutingRouterIPSecPeerStates() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Reads the live state of a cloud router's IPsec peers, across all VRFs. " +
			"A configured peer without a security association is not listed." + cloudRoutingLiveNote,
		ReadContext: dataSourceCloudRoutingRouterIPSecPeerStatesRead,
		Schema: map[string]*schema.Schema{
			"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"peers":     ipsecPeerStatesSchema(),
		},
	}
}

func dataSourceCloudRoutingRouterIPSecPeerStatesRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	peers, err := m.(*ProviderClients).V3.GetRouterIPSecPeerStates(routerID)
	if err != nil {
		return diag.FromErr(err)
	}
	var diags diag.Diagnostics
	setValue("peers", flattenIPSecPeerStates(peers), d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-ipsec-peer-states", routerID))
	return diags
}

func dataSourceCloudRoutingRouterFirewallCounters() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Reads a cloud router's live firewall rule packet and byte counters, for every ruleset the router reports " +
			"(platform rulesets included). Customer rulesets carry the `netactuate_router_vrf_firewall_ruleset` ID and name." + cloudRoutingLiveNote,
		ReadContext: dataSourceCloudRoutingRouterFirewallCountersRead,
		Schema: map[string]*schema.Schema{
			"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"partial":   {Type: schema.TypeBool, Computed: true, Description: "Whether some of the router's output could not be read, or a ruleset has no rules."},
			"rulesets": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Rulesets in the order the router reports them.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"family":     {Type: schema.TypeString, Computed: true, Description: "ipv4 or ipv6."},
					"chain":      {Type: schema.TypeString, Computed: true, Description: "Firewall chain, for example forward or name."},
					"ruleset":    {Type: schema.TypeString, Computed: true, Description: "Ruleset name on the router, for example cst4."},
					"ruleset_id": {Type: schema.TypeInt, Computed: true, Description: "Customer ruleset ID, or 0 for other rulesets."},
					"name":       {Type: schema.TypeString, Computed: true, Description: "Customer ruleset name, or empty."},
					"rules": {
						Type:        schema.TypeList,
						Computed:    true,
						Description: "Rule counters.",
						Elem: &schema.Resource{Schema: map[string]*schema.Schema{
							"rule":     {Type: schema.TypeString, Computed: true, Description: "Rule number, or default."},
							"action":   {Type: schema.TypeString, Computed: true, Description: "Rule action."},
							"protocol": {Type: schema.TypeString, Computed: true, Description: "Rule protocol."},
							"packets":  {Type: schema.TypeInt, Computed: true, Description: "Packets matched."},
							"bytes":    {Type: schema.TypeInt, Computed: true, Description: "Bytes matched."},
						}},
					},
				}},
			},
		},
	}
}

func dataSourceCloudRoutingRouterFirewallCountersRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	counters, err := m.(*ProviderClients).V3.GetRouterFirewallCounters(routerID)
	if err != nil {
		return diag.FromErr(err)
	}
	rulesets := make([]map[string]interface{}, len(counters.Data))
	for i, ruleset := range counters.Data {
		rules := make([]map[string]interface{}, len(ruleset.Rules))
		for j, rule := range ruleset.Rules {
			rules[j] = map[string]interface{}{
				"rule":     string(rule.Rule),
				"action":   rule.Action,
				"protocol": rule.Protocol,
				"packets":  int(rule.Packets),
				"bytes":    int(rule.Bytes),
			}
		}
		rulesets[i] = map[string]interface{}{
			"family":     ruleset.Family,
			"chain":      ruleset.Chain,
			"ruleset":    ruleset.Ruleset,
			"ruleset_id": intOrZero(ruleset.RulesetID),
			"name":       stringPtrOrEmpty(ruleset.Name),
			"rules":      rules,
		}
	}
	var diags diag.Diagnostics
	setValue("partial", counters.Partial, d, &diags)
	setValue("rulesets", rulesets, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-firewall-counters", routerID))
	return diags
}
