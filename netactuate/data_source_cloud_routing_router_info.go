package netactuate

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

const cloudRoutingBeta = "Beta. The cloud router family is in beta: behaviour and schema may change. "

func dataSourceCloudRoutingConstants() *schema.Resource {
	stringMap := func(description string) *schema.Schema {
		return &schema.Schema{Type: schema.TypeMap, Computed: true, Elem: &schema.Schema{Type: schema.TypeString}, Description: description}
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Reads the labels and text templates for the codes in cloud router responses, " +
			"such as a leg's kind, a router summary's health basis codes and a leg's evidence code. Templates use {name} placeholders.",
		ReadContext: dataSourceCloudRoutingConstantsRead,
		Schema: map[string]*schema.Schema{
			"connection_kind_labels": stringMap("Labels of connection kinds, keyed by kind (attachments, gre, ipsec, bgp, static, wireguard, mesh)."),
			"config_state_labels":    stringMap("Labels of mesh configuration states, keyed by state (converged, converging, unknown)."),
			"leg_kind_labels":        stringMap("Labels of leg kinds, keyed by kind, as in `netactuate_cloud_routing_router_routing_legs`."),
			"owned_by_labels":        stringMap("Labels of leg owners, keyed by owner (netactuate, you)."),
			"basis_templates":        stringMap("Text templates of router summary health basis codes, keyed by code."),
			"evidence_templates":     stringMap("Text templates of leg evidence codes, keyed by code."),
			"tooltip_templates":      stringMap("Short text templates of leg evidence codes, keyed by code."),
			"fallbacks":              stringMap("Fallback texts, keyed by name."),
		},
	}
}

func dataSourceCloudRoutingConstantsRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	constants, err := m.(*ProviderClients).V3.GetRouterConstants()
	if err != nil {
		return diag.FromErr(err)
	}
	var diags diag.Diagnostics
	setValue("connection_kind_labels", constants.Labels.ConnectionKinds, d, &diags)
	setValue("config_state_labels", constants.Labels.ConfigState, d, &diags)
	setValue("leg_kind_labels", constants.Labels.LegKind, d, &diags)
	setValue("owned_by_labels", constants.Labels.OwnedBy, d, &diags)
	setValue("basis_templates", constants.Templates.Basis, d, &diags)
	setValue("evidence_templates", constants.Templates.Evidence, d, &diags)
	setValue("tooltip_templates", constants.Templates.Tooltip, d, &diags)
	setValue("fallbacks", constants.Fallbacks, d, &diags)
	d.SetId("cloud-routing-constants")
	return diags
}

func dataSourceCloudRoutingRouterSummaries() *schema.Resource {
	health := func(check string) *schema.Schema {
		return &schema.Schema{Type: schema.TypeString, Computed: true,
			Description: "State of the " + check + " check: measured, finding, not_instrumented or not_applicable."}
	}
	healthCode := func(check string) *schema.Schema {
		return &schema.Schema{Type: schema.TypeString, Computed: true,
			Description: "Basis code of the " + check + " check, a key of `basis_templates` in `netactuate_cloud_routing_constants`."}
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Reads the summary of the given cloud routers: connection counts, BGP session counts and health, " +
			"from saved configuration and the last live BGP state. " +
			"An ID that is not one of the account's routers fails the read.",
		ReadContext: dataSourceCloudRoutingRouterSummariesRead,
		Schema: map[string]*schema.Schema{
			"router_ids": {
				Type:        schema.TypeList,
				Required:    true,
				MinItems:    1,
				MaxItems:    100,
				Elem:        &schema.Schema{Type: schema.TypeInt, ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1))},
				Description: "Cloud router IDs to summarize, 1 to 100.",
			},
			"routers": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Router summaries, oldest router first.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"router_id":            {Type: schema.TypeInt, Computed: true, Description: "Cloud router ID."},
					"name":                 {Type: schema.TypeString, Computed: true, Description: "Cloud router name."},
					"description":          {Type: schema.TypeString, Computed: true, Description: "Cloud router description."},
					"status":               {Type: schema.TypeString, Computed: true, Description: "online once the router is ready, otherwise offline."},
					"ipv4_address":         {Type: schema.TypeString, Computed: true, Description: "Public IPv4 address."},
					"has_default_vrf":      {Type: schema.TypeBool, Computed: true, Description: "Whether the router has a default VRF."},
					"mesh_id":              {Type: schema.TypeInt, Computed: true, Description: "Magic mesh ID, or 0 when the router is in no mesh."},
					"can_join_magic_mesh":  {Type: schema.TypeBool, Computed: true, Description: "Whether the router has a default VRF and is in no mesh."},
					"location_id":          {Type: schema.TypeInt, Computed: true, Description: "Location ID."},
					"location_name":        {Type: schema.TypeString, Computed: true, Description: "Location name."},
					"created_on":           {Type: schema.TypeString, Computed: true, Description: "When the router was created."},
					"ready_on":             {Type: schema.TypeString, Computed: true, Description: "When the router became ready, or empty."},
					"changed_on":           {Type: schema.TypeString, Computed: true, Description: "When the router's configuration last changed, or empty."},
					"config_counted":       {Type: schema.TypeBool, Computed: true, Description: "Whether the saved configuration could be read. When false, the counts below are 0."},
					"vrf_count":            {Type: schema.TypeInt, Computed: true, Description: "Number of VRFs."},
					"legs_total":           {Type: schema.TypeInt, Computed: true, Description: "Number of connections (legs) across all VRFs, mesh sessions included."},
					"attachment_count":     {Type: schema.TypeInt, Computed: true, Description: "Number of attachments and interfaces that count as connections."},
					"gre_tunnel_count":     {Type: schema.TypeInt, Computed: true, Description: "Number of GRE tunnels."},
					"ipsec_peer_count":     {Type: schema.TypeInt, Computed: true, Description: "Number of IPsec peers."},
					"bgp_neighbor_count":   {Type: schema.TypeInt, Computed: true, Description: "Number of customer BGP neighbors."},
					"static_route_count":   {Type: schema.TypeInt, Computed: true, Description: "Number of static routes."},
					"wireguard_peer_count": {Type: schema.TypeInt, Computed: true, Description: "Number of WireGuard peers."},
					"mesh_session_count":   {Type: schema.TypeInt, Computed: true, Description: "Number of live magic mesh BGP sessions."},
					"bgp_configured":       {Type: schema.TypeInt, Computed: true, Description: "BGP sessions configured, mesh sessions included."},
					"bgp_established":      {Type: schema.TypeInt, Computed: true, Description: "BGP sessions established. 0 when the live BGP state is incomplete; see `health_bgp`."},
					"health_reach":         health("reach"),
					"health_reach_code":    healthCode("reach"),
					"health_config":        health("saved configuration"),
					"health_config_code":   healthCode("saved configuration"),
					"health_bgp":           health("BGP"),
					"health_bgp_code":      healthCode("BGP"),
					"health_tunnels":       health("tunnels"),
					"health_tunnels_code":  healthCode("tunnels"),
					"health_attach":        health("attachments"),
					"health_attach_code":   healthCode("attachments"),
					"degraded":             {Type: schema.TypeBool, Computed: true, Description: "Whether some of the summary could not be read."},
					"live_pending":         {Type: schema.TypeBool, Computed: true, Description: "Whether the router's live BGP state has not been read yet."},
				}},
			},
		},
	}
}

func dataSourceCloudRoutingRouterSummariesRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	raw := d.Get("router_ids").([]interface{})
	ids := make([]int, len(raw))
	parts := make([]string, len(raw))
	for i, id := range raw {
		ids[i] = id.(int)
		parts[i] = strconv.Itoa(ids[i])
	}
	summaries, err := m.(*ProviderClients).V3.GetRouterSummaries(ids)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(summaries))
	for i, s := range summaries {
		row := map[string]interface{}{
			"router_id":           s.RouterID,
			"name":                s.Name,
			"description":         stringPtrOrEmpty(s.Description),
			"status":              s.Status,
			"ipv4_address":        stringPtrOrEmpty(s.IPv4Address),
			"has_default_vrf":     s.HasDefaultVRF,
			"mesh_id":             intOrZero(s.MeshID),
			"can_join_magic_mesh": s.CanJoinMagicMesh,
			"location_id":         s.Location.ID,
			"location_name":       s.Location.Name,
			"created_on":          stringPtrOrEmpty(s.Dates.Created),
			"ready_on":            stringPtrOrEmpty(s.Dates.Ready),
			"changed_on":          stringPtrOrEmpty(s.Changed),
			"config_counted":      s.ConnectionKinds != nil,
			"vrf_count":           intOrZero(s.VRFCount),
			"bgp_configured":      intOrZero(s.BGP.Configured),
			"bgp_established":     intOrZero(s.BGP.Established),
			"health_reach":        s.Health.Reach.State,
			"health_reach_code":   s.Health.Reach.BasisCode,
			"health_config":       s.Health.Config.State,
			"health_config_code":  s.Health.Config.BasisCode,
			"health_bgp":          s.Health.BGP.State,
			"health_bgp_code":     s.Health.BGP.BasisCode,
			"health_tunnels":      s.Health.Tunnels.State,
			"health_tunnels_code": s.Health.Tunnels.BasisCode,
			"health_attach":       s.Health.Attach.State,
			"health_attach_code":  s.Health.Attach.BasisCode,
			"degraded":            s.Meta.Degraded,
			"live_pending":        s.Meta.Live == "pending",
		}
		if s.Legs != nil {
			row["legs_total"] = s.Legs.Total
		}
		if k := s.ConnectionKinds; k != nil {
			row["attachment_count"] = k.Attachments
			row["gre_tunnel_count"] = k.GRE
			row["ipsec_peer_count"] = k.IPSec
			row["bgp_neighbor_count"] = k.BGP
			row["static_route_count"] = k.Static
			row["wireguard_peer_count"] = k.Wireguard
			row["mesh_session_count"] = k.Mesh
		}
		out[i] = row
	}
	var diags diag.Diagnostics
	setValue("routers", out, d, &diags)
	d.SetId("cloud-router-summaries-" + strings.Join(parts, "-"))
	return diags
}

func dataSourceCloudRoutingRouterEvents() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists a cloud router's history, newest first: configuration changes made through the API and router lifecycle events. " +
			"Use limit and before to page through history.",
		ReadContext: dataSourceCloudRoutingRouterEventsRead,
		Schema: map[string]*schema.Schema{
			"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"limit": {
				Type:             schema.TypeInt,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(1, 200)),
				Description:      "Maximum number of events to return, 1 to 200. Defaults to 50.",
			},
			"before": {
				Type:             schema.TypeInt,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
				Description:      "Return only events with an ID lower than this one, for paging back through history.",
			},
			"events": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Events, newest first.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"event_id":       {Type: schema.TypeInt, Computed: true, Description: "Event ID."},
					"occurred_on":    {Type: schema.TypeString, Computed: true, Description: "When the event occurred."},
					"type":           {Type: schema.TypeString, Computed: true, Description: "Event type, for example config.created, config.updated or config.deleted."},
					"severity":       {Type: schema.TypeString, Computed: true, Description: "Event severity, for example info."},
					"subject_kind":   {Type: schema.TypeString, Computed: true, Description: "API field of the changed object, for example interfaceId, or empty for the router itself."},
					"subject_id":     {Type: schema.TypeString, Computed: true, Description: "ID of the changed object as text, or empty."},
					"vrf_id":         {Type: schema.TypeInt, Computed: true, Description: "VRF ID, or 0."},
					"summary":        {Type: schema.TypeString, Computed: true, Description: "What happened, for example \"Interface 12 created\"."},
					"config_version": {Type: schema.TypeInt, Computed: true, Description: "Config version the change was recorded as, or 0."},
				}},
			},
		},
	}
}

func dataSourceCloudRoutingRouterEventsRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	events, err := m.(*ProviderClients).V3.ListRouterEvents(routerID, d.Get("limit").(int), d.Get("before").(int))
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(events))
	for i, event := range events {
		out[i] = map[string]interface{}{
			"event_id":       event.EventID,
			"occurred_on":    event.OccurredOn,
			"type":           event.Type,
			"severity":       event.Severity,
			"subject_kind":   stringPtrOrEmpty(event.SubjectKind),
			"subject_id":     string(event.SubjectID),
			"vrf_id":         intOrZero(event.VRFID),
			"summary":        event.Summary,
			"config_version": intOrZero(event.ConfigVersion),
		}
	}
	var diags diag.Diagnostics
	setValue("events", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-events", routerID))
	return diags
}

func dataSourceCloudRoutingRouterMeshes() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the magic meshes a cloud router belongs to, and whether it has applied each mesh's current configuration.",
		ReadContext: dataSourceCloudRoutingRouterMeshesRead,
		Schema: map[string]*schema.Schema{
			"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"meshes": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Mesh memberships.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"mesh_id":      {Type: schema.TypeInt, Computed: true, Description: "Magic mesh ID."},
					"name":         {Type: schema.TypeString, Computed: true, Description: "Magic mesh name."},
					"pop":          {Type: schema.TypeString, Computed: true, Description: "Location name of the router."},
					"config_state": {Type: schema.TypeString, Computed: true, Description: "converged when the router has applied the mesh's current configuration, converging while it hasn't, unknown when the mesh record is gone."},
					"address":      {Type: schema.TypeString, Computed: true, Description: "Router's mesh loopback address."},
				}},
			},
		},
	}
}

func dataSourceCloudRoutingRouterMeshesRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	meshes, err := m.(*ProviderClients).V3.ListRouterMeshes(routerID)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(meshes))
	for i, mesh := range meshes {
		out[i] = map[string]interface{}{
			"mesh_id":      mesh.MeshID,
			"name":         stringPtrOrEmpty(mesh.Name),
			"pop":          stringPtrOrEmpty(mesh.Pop),
			"config_state": mesh.ConfigState,
			"address":      stringPtrOrEmpty(mesh.Address),
		}
	}
	var diags diag.Diagnostics
	setValue("meshes", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-meshes", routerID))
	return diags
}

func dataSourceCloudRoutingRouterMeshImpact() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Reads what joining a magic mesh would do to a cloud router's default VRF BGP, from its saved configuration. " +
			"Joining moves BGP to the mesh AS and changes the router ID. `allowed` is false, with a reason, when customer BGP sessions would break, " +
			"when the ASN change still needs confirming, or when a customer neighbor already uses the mesh AS.",
		ReadContext: dataSourceCloudRoutingRouterMeshImpactRead,
		Schema: map[string]*schema.Schema{
			"router_id":           {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"allowed":             {Type: schema.TypeBool, Computed: true, Description: "Whether the router can join a mesh as it is configured now."},
			"reason":              {Type: schema.TypeString, Computed: true, Description: "Why joining is not allowed, or empty."},
			"current_asn":         {Type: schema.TypeInt, Computed: true, Description: "Default VRF's configured ASN, or 0 when none."},
			"mesh_asn":            {Type: schema.TypeInt, Computed: true, Description: "ASN the router would use in the mesh."},
			"router_id_from":      {Type: schema.TypeString, Computed: true, Description: "Configured BGP router ID, or empty."},
			"router_id_to":        {Type: schema.TypeString, Computed: true, Description: "BGP router ID in the mesh (the router's loopback address), or empty."},
			"customer_neighbors":  {Type: schema.TypeInt, Computed: true, Description: "Number of customer BGP neighbors in the default VRF."},
			"redistribute_static": {Type: schema.TypeBool, Computed: true, Description: "Whether static routes would be redistributed into the mesh."},
		},
	}
}

func dataSourceCloudRoutingRouterMeshImpactRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	impact, err := m.(*ProviderClients).V3.GetRouterMeshImpact(routerID)
	if err != nil {
		return diag.FromErr(err)
	}
	currentASN := 0
	if impact.CurrentASN != nil {
		currentASN = int(*impact.CurrentASN)
	}
	var diags diag.Diagnostics
	setValue("allowed", impact.Allowed, d, &diags)
	setValue("reason", impact.Reason, d, &diags)
	setValue("current_asn", currentASN, d, &diags)
	setValue("mesh_asn", int(impact.MeshASN), d, &diags)
	setValue("router_id_from", stringPtrOrEmpty(impact.RouterIDChange.From), d, &diags)
	setValue("router_id_to", stringPtrOrEmpty(impact.RouterIDChange.To), d, &diags)
	setValue("customer_neighbors", impact.CustomerNeighbors, d, &diags)
	setValue("redistribute_static", impact.RedistributeStatic, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-mesh-impact", routerID))
	return diags
}

func dataSourceCloudRoutingRouterPeerCandidates() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the account's other cloud routers in the same location as a cloud router, " +
			"with the interface addresses in their saved configuration, for choosing the far end of a tunnel or peer.",
		ReadContext: dataSourceCloudRoutingRouterPeerCandidatesRead,
		Schema: map[string]*schema.Schema{
			"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"candidates": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Other routers in the location, oldest first.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"router_id":    {Type: schema.TypeInt, Computed: true, Description: "Cloud router ID."},
					"name":         {Type: schema.TypeString, Computed: true, Description: "Cloud router name."},
					"ipv4_address": {Type: schema.TypeString, Computed: true, Description: "Public IPv4 address."},
					"addresses":    {Type: schema.TypeList, Computed: true, Elem: &schema.Schema{Type: schema.TypeString}, Description: "Interface addresses in the router's saved configuration, without prefix length."},
				}},
			},
		},
	}
}

func dataSourceCloudRoutingRouterPeerCandidatesRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	candidates, err := m.(*ProviderClients).V3.ListRouterPeerCandidates(routerID)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(candidates))
	for i, candidate := range candidates {
		out[i] = map[string]interface{}{
			"router_id":    candidate.RouterID,
			"name":         candidate.Name,
			"ipv4_address": stringPtrOrEmpty(candidate.IPv4Address),
			"addresses":    candidate.Addresses,
		}
	}
	var diags diag.Diagnostics
	setValue("candidates", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-peer-candidates", routerID))
	return diags
}

func dataSourceCloudRoutingRouterAttachableVLANs() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists the account's VLANs at a cloud router's location, which `netactuate_router_vrf_vlan_attachment` can attach.",
		ReadContext: dataSourceCloudRoutingRouterAttachableVLANsRead,
		Schema: map[string]*schema.Schema{
			"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"vlans": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "VLANs at the router's location, ordered by customer VLAN ID.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"customer_vlan_id": {Type: schema.TypeInt, Computed: true, Description: "Customer VLAN ID."},
					"name":             {Type: schema.TypeString, Computed: true, Description: "VLAN name."},
					"vlan_tag":         {Type: schema.TypeInt, Computed: true, Description: "VLAN tag at the location."},
				}},
			},
		},
	}
}

func dataSourceCloudRoutingRouterAttachableVLANsRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	targets, err := m.(*ProviderClients).V3.GetRouterAttachableTargets(routerID)
	if err != nil {
		return diag.FromErr(err)
	}
	vlans := make([]map[string]interface{}, len(targets.VLAN.Targets))
	for i, vlan := range targets.VLAN.Targets {
		vlans[i] = map[string]interface{}{
			"customer_vlan_id": vlan.CustomerVLANID,
			"name":             stringPtrOrEmpty(vlan.Name),
			"vlan_tag":         vlan.VLANTag,
		}
	}
	var diags diag.Diagnostics
	setValue("vlans", vlans, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-attachable-vlans", routerID))
	return diags
}
