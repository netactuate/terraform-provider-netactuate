package netactuate

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

var routerLinkDeleteImpactKeys = []string{"tunnel_id", "ipsec_peer_id", "interface_id"}

func dataSourceCloudRoutingRouterVRFLinkDeleteImpact() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["tunnel_id"] = &schema.Schema{
		Type:             schema.TypeInt,
		Optional:         true,
		ExactlyOneOf:     routerLinkDeleteImpactKeys,
		ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
		Description:      "Tunnel ID. Set exactly one of tunnel_id, ipsec_peer_id and interface_id.",
	}
	s["ipsec_peer_id"] = &schema.Schema{
		Type:             schema.TypeInt,
		Optional:         true,
		ExactlyOneOf:     routerLinkDeleteImpactKeys,
		ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
		Description:      "IPsec peer ID. Set exactly one of tunnel_id, ipsec_peer_id and interface_id.",
	}
	s["interface_id"] = &schema.Schema{
		Type:             schema.TypeInt,
		Optional:         true,
		ExactlyOneOf:     routerLinkDeleteImpactKeys,
		ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
		Description:      "Interface ID. Set exactly one of tunnel_id, ipsec_peer_id and interface_id.",
	}
	s["bgp_neighbors"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "BGP neighbors that use the link.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"id":      {Type: schema.TypeString, Computed: true, Description: "BGP neighbor ID, or empty for a neighbor the API did not create."},
			"address": {Type: schema.TypeString, Computed: true, Description: "Neighbor address."},
			"name":    {Type: schema.TypeString, Computed: true, Description: "Neighbor name, or empty when it has none."},
			"label":   {Type: schema.TypeString, Computed: true, Description: "Display label."},
		}},
	}
	s["static_routes"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "Static routes that go via the link.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"id":      {Type: schema.TypeString, Computed: true, Description: "Static route ID, or empty for a route the API did not create."},
			"network": {Type: schema.TypeString, Computed: true, Description: "Destination network in CIDR notation."},
			"label":   {Type: schema.TypeString, Computed: true, Description: "Display label."},
		}},
	}
	s["nat_rules"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Description: "NAT rules that match on the link.",
		Elem: &schema.Resource{Schema: map[string]*schema.Schema{
			"id":    {Type: schema.TypeString, Computed: true, Description: "NAT rule ID, or empty for a rule the API did not create."},
			"kind":  {Type: schema.TypeString, Computed: true, Description: "`snat` or `dnat`."},
			"label": {Type: schema.TypeString, Computed: true, Description: "Display label."},
		}},
	}
	s["blocked_by"] = &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Elem:        &schema.Schema{Type: schema.TypeString},
		Description: "Other configuration that names the link, such as OSPF or DHCP, as labels. The link cannot be deleted while any is listed.",
	}
	s["deletable"] = &schema.Schema{
		Type:        schema.TypeBool,
		Computed:    true,
		Description: "True when nothing uses the link and nothing blocks the delete.",
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Reads what deleting a tunnel, IPsec peer or interface in a cloud router VRF would take with it (the BGP neighbors, " +
			"static routes and NAT rules that use it), and the configuration that refuses the delete outright. " +
			"For outputs; Terraform does not need it to delete a link. When Terraform deletes the link itself, it waits for those dependents " +
			"to be destroyed in the same run and otherwise fails, naming them. The provider never deletes them with the link unless the link resource sets `force_destroy`. " +
			"Not for dummy or loopback interfaces.",
		ReadContext: dataSourceCloudRoutingRouterVRFLinkDeleteImpactRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFLinkDeleteImpactRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)

	var impact *gona.RouterLinkDeleteImpact
	var err error
	var id string
	if v, ok := d.GetOk("tunnel_id"); ok {
		impact, err = c.GetRouterVRFTunnelDeleteImpact(routerID, vrfID, v.(int))
		id = fmt.Sprintf("cloud-router-%d-vrf-%d-tunnel-%d-delete-impact", routerID, vrfID, v.(int))
	} else if v, ok := d.GetOk("ipsec_peer_id"); ok {
		impact, err = c.GetRouterVRFIPSecPeerDeleteImpact(routerID, vrfID, v.(int))
		id = fmt.Sprintf("cloud-router-%d-vrf-%d-ipsec-peer-%d-delete-impact", routerID, vrfID, v.(int))
	} else if v, ok := d.GetOk("interface_id"); ok {
		impact, err = c.GetRouterVRFInterfaceDeleteImpact(routerID, vrfID, v.(int))
		id = fmt.Sprintf("cloud-router-%d-vrf-%d-interface-%d-delete-impact", routerID, vrfID, v.(int))
	} else {
		return diag.Errorf("one of tunnel_id, ipsec_peer_id and interface_id must be set")
	}
	if err != nil {
		return diag.FromErr(err)
	}

	neighbors := make([]map[string]interface{}, len(impact.Dependents.BGPNeighbors))
	for i, n := range impact.Dependents.BGPNeighbors {
		neighbors[i] = map[string]interface{}{
			"id":      string(n.ID),
			"address": n.Address,
			"name":    stringPtrOrEmpty(n.Name),
			"label":   n.Label,
		}
	}
	routes := make([]map[string]interface{}, len(impact.Dependents.StaticRoutes))
	for i, r := range impact.Dependents.StaticRoutes {
		routes[i] = map[string]interface{}{
			"id":      string(r.ID),
			"network": r.Network,
			"label":   r.Label,
		}
	}
	rules := make([]map[string]interface{}, len(impact.Dependents.NATRules))
	for i, r := range impact.Dependents.NATRules {
		rules[i] = map[string]interface{}{
			"id":    string(r.ID),
			"kind":  r.Kind,
			"label": r.Label,
		}
	}
	blockedBy := impact.BlockedBy
	if blockedBy == nil {
		blockedBy = []string{}
	}

	var diags diag.Diagnostics
	setValue("bgp_neighbors", neighbors, d, &diags)
	setValue("static_routes", routes, d, &diags)
	setValue("nat_rules", rules, d, &diags)
	setValue("blocked_by", blockedBy, d, &diags)
	setValue("deletable", impact.Empty(), d, &diags)
	d.SetId(id)
	return diags
}

func dataSourceCloudRoutingRouterDeleteImpact() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the objects on the account's other cloud routers that point at this router's public IP: " +
			"tunnels, IPsec peers and WireGuard interfaces or peers, with the BGP neighbors, static routes and NAT rules over them, " +
			"read from each router's saved configuration. Deleting this router does not remove them; " +
			"remove them from their own configuration first. For outputs; Terraform does not need it to delete a router.",
		ReadContext: dataSourceCloudRoutingRouterDeleteImpactRead,
		Schema: map[string]*schema.Schema{
			"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"remote_halves": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "One entry per other cloud router with objects that point at this router. Empty when there are none.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"router_id": {Type: schema.TypeInt, Computed: true, Description: "The other cloud router's ID."},
					"name":      {Type: schema.TypeString, Computed: true, Description: "The other cloud router's name."},
					"label":     {Type: schema.TypeString, Computed: true, Description: "Display label for the other cloud router."},
					"objects": {
						Type:        schema.TypeList,
						Computed:    true,
						Description: "Objects on the other router that point at this router, each link followed by what runs over it.",
						Elem: &schema.Resource{Schema: map[string]*schema.Schema{
							"kind":  {Type: schema.TypeString, Computed: true, Description: "`tunnel`, `ipsec`, `wireguard` or `wireguard-peer` for a link; `bgp-neighbor`, `static-route`, `snat-rule` or `dnat-rule` for what runs over one."},
							"id":    {Type: schema.TypeString, Computed: true, Description: "The object's ID on the other router, or empty when it has none."},
							"name":  {Type: schema.TypeString, Computed: true, Description: "The object's name, a BGP neighbor's address or a static route's network, or empty."},
							"label": {Type: schema.TypeString, Computed: true, Description: "Display label."},
						}},
					},
				}},
			},
		},
	}
}

func dataSourceCloudRoutingRouterDeleteImpactRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	impact, err := m.(*ProviderClients).V3.GetRouterDeleteImpact(routerID)
	if err != nil {
		return diag.FromErr(err)
	}
	halves := make([]map[string]interface{}, len(impact.RemoteHalves))
	for i, half := range impact.RemoteHalves {
		objects := make([]map[string]interface{}, len(half.Objects))
		for j, o := range half.Objects {
			objects[j] = map[string]interface{}{
				"kind":  o.Kind,
				"id":    string(o.ID),
				"name":  stringPtrOrEmpty(o.Name),
				"label": o.Label,
			}
		}
		halves[i] = map[string]interface{}{
			"router_id": half.RouterID,
			"name":      stringPtrOrEmpty(half.Name),
			"label":     half.Label,
			"objects":   objects,
		}
	}
	var diags diag.Diagnostics
	setValue("remote_halves", halves, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-delete-impact", routerID))
	return diags
}
