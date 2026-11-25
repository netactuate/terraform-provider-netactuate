package netactuate

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/customdiff"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

// int64 comparison keeps the 4294967294 (4-byte ASN max) bound from overflowing a 32-bit int at compile time on 386/arm builds.
func validateASN(v interface{}, k string) (warns []string, errs []error) {
	asn := v.(int)
	if asn < 1 || int64(asn) > 4294967294 {
		errs = append(errs, fmt.Errorf("%q must be in the range 1-4294967294, got %d", k, asn))
	}
	return
}

func resourceRouterVRFBGPNeighbor() *schema.Resource {
	return &schema.Resource{
		Description:   "Beta. The cloud router family is in beta: behaviour and schema may change. Manages a BGP neighbour in a cloud router VRF. A neighbour reached over a tunnel, IPsec peer or interface needs `depends_on` to that link, so Terraform deletes the neighbour first.",
		CreateContext: resourceRouterVRFBGPNeighborCreate,
		ReadContext:   resourceRouterVRFBGPNeighborRead,
		UpdateContext: resourceRouterVRFBGPNeighborUpdate,
		DeleteContext: resourceRouterVRFBGPNeighborDelete,
		Schema: map[string]*schema.Schema{
			"router_id": {
				Type:        schema.TypeInt,
				Required:    true,
				ForceNew:    true,
				Description: "The ID of the cloud router.",
			},
			"vrf_id": {
				Type:        schema.TypeInt,
				Required:    true,
				ForceNew:    true,
				Description: "The ID of the VRF.",
			},
			"neighbor_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The ID of the BGP neighbor.",
			},
			"name": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "Name your BGP neighbor something if you want to.",
			},
			"description": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "A description for the BGP neighbor.",
			},
			"address": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The IP address of the neighbor.",
			},
			"is_shutdown": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     false,
				Description: "Whether or not the neighbor is administratively shut down.",
			},
			"do_as_override": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     false,
				Description: "If true, this enabled as-override, overriding the ASN in outbound updates to your local ASN. This may be required if you peer with magic mesh or the cloud router from multiple peers that share the same ASN.",
			},
			"do_next_hop_self": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     true,
				Description: "If true, this enables nexthop-self, which is very common for eBGP peering.",
			},
			"source_address": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "The IP address to optionally use as the source when establishing the BGP session.",
			},
			"ipv4_enabled": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     false,
				Description: "Whether or not to enable the IPv4 address family.",
			},
			"ipv6_enabled": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     false,
				Description: "Whether or not to enable the IPv6 address family.",
			},
			"ebgp_multihop": {
				Type:         schema.TypeInt,
				Optional:     true,
				ValidateFunc: validation.IntBetween(1, 255),
				Description:  "The ebgp-multihop configuration for the neighbor.",
			},
			"timers_keepalive": {
				Type:         schema.TypeInt,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validation.IntBetween(1, 3600),
				Description:  "The keepalive timer in seconds (1-3600). Defaults to 60. When unset, Terraform keeps the neighbor's current timers.",
			},
			"timers_holdtime": {
				Type:         schema.TypeInt,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validation.IntBetween(0, 7200),
				Description:  "The hold timer in seconds: 0 disables it, otherwise at least three times `timers_keepalive`, up to 7200. Defaults to 180. When unset, Terraform keeps the neighbor's current timers.",
			},
			"bfd_enabled": {
				Type:        schema.TypeBool,
				Optional:    true,
				Computed:    true,
				Description: "Whether BFD is enabled for the neighbor. When unset, Terraform keeps the neighbor's current setting.",
			},
			"remote_asn": {
				Type:         schema.TypeInt,
				Required:     true,
				ValidateFunc: validateASN,
				Description:  "The ASN for your neighbor.",
			},
			"md5_secret": {
				Type:         schema.TypeString,
				Optional:     true,
				Sensitive:    true,
				ValidateFunc: validation.StringLenBetween(1, 128),
				Description:  "The MD5 secret with your neighbor.",
			},
			"import_default_drop": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     false,
				Description: "If true, drop all routes that don't match a rule on import. If false, allow them by default.",
			},
			"import_rules": {
				Type:        schema.TypeList,
				Optional:    true,
				Description: "A list of routing rules on import.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"prefix_list_id": {
							Type:        schema.TypeInt,
							Required:    true,
							Description: "The ID of the prefix list.",
						},
						"action": {
							Type:         schema.TypeString,
							Required:     true,
							ValidateFunc: validation.StringInSlice([]string{"permit", "deny", "next"}, false),
							Description:  "What to do when matching the prefix list.",
						},
						"set_local_preference": {
							Type:         schema.TypeInt,
							Optional:     true,
							ValidateFunc: validation.IntAtLeast(0),
							Description:  "The local preference value.",
						},
					},
				},
			},
			"export_default_drop": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     false,
				Description: "If true, drop all routes that don't match a rule on export. If false, allow them by default.",
			},
			"export_rules": {
				Type:        schema.TypeList,
				Optional:    true,
				Description: "A list of routing rules on export.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"prefix_list_id": {
							Type:        schema.TypeInt,
							Required:    true,
							Description: "The ID of the prefix list.",
						},
						"action": {
							Type:         schema.TypeString,
							Required:     true,
							ValidateFunc: validation.StringInSlice([]string{"permit", "deny", "next"}, false),
							Description:  "What to do when matching the prefix list.",
						},
						"prepend_last_asn": {
							Type:         schema.TypeInt,
							Optional:     true,
							ValidateFunc: validation.IntBetween(1, 10),
							Description:  "How many times to prepend the last ASN in the as-path.",
						},
					},
				},
			},
		},
		Importer: &schema.ResourceImporter{
			StateContext: resourceRouterVRFBGPNeighborImport,
		},
		CustomizeDiff: customdiff.All(validateRouterVRFBGPNeighborAddressFamily, validateRouterVRFBGPNeighborTimers),
	}
}

// Default BGP neighbor timers.
const (
	bgpNeighborDefaultKeepalive = 60
	bgpNeighborDefaultHoldtime  = 180
)

// validateRouterVRFBGPNeighborAddressFamily requires at least one address family.
func validateRouterVRFBGPNeighborAddressFamily(ctx context.Context, d *schema.ResourceDiff, m interface{}) error {
	if !d.NewValueKnown("ipv4_enabled") || !d.NewValueKnown("ipv6_enabled") {
		return nil
	}
	if !d.Get("ipv4_enabled").(bool) && !d.Get("ipv6_enabled").(bool) {
		return fmt.Errorf("set ipv4_enabled or ipv6_enabled (or both) to true")
	}
	return nil
}

// validateRouterVRFBGPNeighborTimers checks that a nonzero holdtime is at least
// three times the keepalive.
func validateRouterVRFBGPNeighborTimers(ctx context.Context, d *schema.ResourceDiff, m interface{}) error {
	keys := []string{"timers_keepalive", "timers_holdtime"}
	configured := false
	for _, k := range keys {
		if inConfig(d, k) {
			if !d.NewValueKnown(k) {
				return nil
			}
			configured = true
		}
	}
	if !configured {
		return nil
	}

	keepalive, holdtime := bgpNeighborDefaultKeepalive, bgpNeighborDefaultHoldtime
	if v := d.Get("timers_keepalive").(int); d.NewValueKnown("timers_keepalive") && v > 0 {
		keepalive = v
	}
	if d.NewValueKnown("timers_holdtime") && (inConfig(d, "timers_holdtime") || d.Id() != "") {
		holdtime = d.Get("timers_holdtime").(int)
	}

	if holdtime != 0 && holdtime < 3*keepalive {
		return fmt.Errorf("timers_holdtime (%d) must be 0 or at least three times timers_keepalive (%d)", holdtime, keepalive)
	}
	return nil
}

// routerVRFBGPNeighborTimersAndBFD returns the timers and BFD to send: the
// configured values, else current's (nil on create).
func routerVRFBGPNeighborTimersAndBFD(d *schema.ResourceData, current *gona.RouterVRFBGPNeighbor) (*gona.BGPNeighborTimers, *gona.BGPNeighborBFD) {
	var timers *gona.BGPNeighborTimers
	var bfd *gona.BGPNeighborBFD
	if current != nil {
		timers, bfd = current.Timers, current.BFD
	}

	keepalive, holdtime := inConfig(d, "timers_keepalive"), inConfig(d, "timers_holdtime")
	if keepalive || holdtime {
		t := gona.BGPNeighborTimers{Keepalive: bgpNeighborDefaultKeepalive, Holdtime: bgpNeighborDefaultHoldtime}
		if timers != nil {
			t = *timers
		}
		if keepalive {
			t.Keepalive = d.Get("timers_keepalive").(int)
		}
		if holdtime {
			t.Holdtime = d.Get("timers_holdtime").(int)
		}
		timers = &t
	}

	if inConfig(d, "bfd_enabled") {
		bfd = &gona.BGPNeighborBFD{Enabled: d.Get("bfd_enabled").(bool)}
	}

	return timers, bfd
}

func resourceRouterVRFBGPNeighborCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)

	unlock := lockRouter(routerID)
	defer unlock()

	createRequest := gona.CreateRouterVRFBGPNeighborRequest{
		Address:        d.Get("address").(string),
		IsShutdown:     d.Get("is_shutdown").(bool),
		DoAsOverride:   d.Get("do_as_override").(bool),
		DoNextHelpSelf: d.Get("do_next_hop_self").(bool),
		EnabledIPVersion: gona.BGPNeighborEnabledIPVersion{
			IPv4: d.Get("ipv4_enabled").(bool),
			IPv6: d.Get("ipv6_enabled").(bool),
		},
		ASN: gona.BGPNeighborASN{
			Remote: d.Get("remote_asn").(int),
		},
	}

	createRequest.Timers, createRequest.BFD = routerVRFBGPNeighborTimersAndBFD(d, nil)

	if v, ok := d.GetOk("name"); ok {
		createRequest.Name = v.(string)
	}

	if v, ok := d.GetOk("description"); ok {
		createRequest.Description = v.(string)
	}

	if v, ok := d.GetOk("source_address"); ok {
		createRequest.Source = &gona.BGPNeighborSource{
			Address: v.(string),
		}
	}

	if v, ok := d.GetOk("ebgp_multihop"); ok {
		multihop := v.(int)
		createRequest.EbgpMultihop = &multihop
	}

	if v, ok := d.GetOk("md5_secret"); ok {
		createRequest.MD5Secret = v.(string)
	}

	if v, ok := d.GetOk("import_rules"); ok {
		importRules := v.([]interface{})
		rules := make([]gona.BGPNeighborRouteMapRule, len(importRules))
		for i, r := range importRules {
			ruleMap := r.(map[string]interface{})
			rules[i] = gona.BGPNeighborRouteMapRule{
				PrefixListID: ruleMap["prefix_list_id"].(int),
				Action:       ruleMap["action"].(string),
			}
			if localPref, ok := ruleMap["set_local_preference"].(int); ok && localPref > 0 {
				rules[i].SetLocalPreference = &localPref
			}
		}
		createRequest.Import = &gona.BGPNeighborRouteMap{
			DoDefaultDrop: d.Get("import_default_drop").(bool),
			Rules:         rules,
		}
	} else {
		createRequest.Import = &gona.BGPNeighborRouteMap{
			DoDefaultDrop: d.Get("import_default_drop").(bool),
			Rules:         []gona.BGPNeighborRouteMapRule{},
		}
	}

	if v, ok := d.GetOk("export_rules"); ok {
		exportRules := v.([]interface{})
		rules := make([]gona.BGPNeighborRouteMapRule, len(exportRules))
		for i, r := range exportRules {
			ruleMap := r.(map[string]interface{})
			rules[i] = gona.BGPNeighborRouteMapRule{
				PrefixListID: ruleMap["prefix_list_id"].(int),
				Action:       ruleMap["action"].(string),
			}
			if prependAsn, ok := ruleMap["prepend_last_asn"].(int); ok && prependAsn > 0 {
				rules[i].PrependLastAsn = &prependAsn
			}
		}
		createRequest.Export = &gona.BGPNeighborRouteMap{
			DoDefaultDrop: d.Get("export_default_drop").(bool),
			Rules:         rules,
		}
	} else {
		createRequest.Export = &gona.BGPNeighborRouteMap{
			DoDefaultDrop: d.Get("export_default_drop").(bool),
			Rules:         []gona.BGPNeighborRouteMapRule{},
		}
	}

	resp, err := c.CreateRouterVRFBGPNeighbor(routerID, vrfID, createRequest)
	if err != nil {
		return diag.FromErr(err)
	}
	var diags diag.Diagnostics
	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, resp.NeighborID))
	setValue("neighbor_id", resp.NeighborID, d, &diags)

	return resourceRouterVRFBGPNeighborRead(ctx, d, m)
}

func resourceRouterVRFBGPNeighborRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, neighborID, err := parseRouterVRFBGPNeighborImportID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	neighbor, err := c.GetRouterVRFBGPNeighbor(routerID, vrfID, neighborID)
	if err != nil {
		if gona.IsV3NotFound(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}

	var diags diag.Diagnostics

	setValue("router_id", routerID, d, &diags)
	setValue("vrf_id", vrfID, d, &diags)
	setValue("neighbor_id", neighbor.NeighborID, d, &diags)
	setValue("name", neighbor.Name, d, &diags)
	setValue("description", neighbor.Description, d, &diags)
	setValue("address", neighbor.Address, d, &diags)
	setValue("is_shutdown", neighbor.IsShutdown, d, &diags)
	setValue("do_as_override", neighbor.DoAsOverride, d, &diags)
	setValue("do_next_hop_self", neighbor.DoNextHelpSelf, d, &diags)
	setValue("ipv4_enabled", neighbor.EnabledIPVersion.IPv4, d, &diags)
	setValue("ipv6_enabled", neighbor.EnabledIPVersion.IPv6, d, &diags)
	setValue("remote_asn", neighbor.ASN.Remote, d, &diags)

	timers := gona.BGPNeighborTimers{Keepalive: bgpNeighborDefaultKeepalive, Holdtime: bgpNeighborDefaultHoldtime}
	if neighbor.Timers != nil {
		timers = *neighbor.Timers
	}
	setValue("timers_keepalive", timers.Keepalive, d, &diags)
	setValue("timers_holdtime", timers.Holdtime, d, &diags)
	setValue("bfd_enabled", neighbor.BFD != nil && neighbor.BFD.Enabled, d, &diags)

	if neighbor.Source != nil {
		setValue("source_address", neighbor.Source.Address, d, &diags)
	}

	if neighbor.EbgpMultihop != nil {
		setValue("ebgp_multihop", *neighbor.EbgpMultihop, d, &diags)
	}

	if neighbor.MD5Secret != "" {
		setValue("md5_secret", neighbor.MD5Secret, d, &diags)
	}

	if neighbor.Import != nil {
		setValue("import_default_drop", neighbor.Import.DoDefaultDrop, d, &diags)
		if len(neighbor.Import.Rules) > 0 {
			importRules := make([]map[string]interface{}, len(neighbor.Import.Rules))
			for i, rule := range neighbor.Import.Rules {
				importRules[i] = map[string]interface{}{
					"prefix_list_id": rule.PrefixListID,
					"action":         rule.Action,
				}
				if rule.SetLocalPreference != nil {
					importRules[i]["set_local_preference"] = *rule.SetLocalPreference
				}
			}
			setValue("import_rules", importRules, d, &diags)
		}
	}

	if neighbor.Export != nil {
		setValue("export_default_drop", neighbor.Export.DoDefaultDrop, d, &diags)
		if len(neighbor.Export.Rules) > 0 {
			exportRules := make([]map[string]interface{}, len(neighbor.Export.Rules))
			for i, rule := range neighbor.Export.Rules {
				exportRules[i] = map[string]interface{}{
					"prefix_list_id": rule.PrefixListID,
					"action":         rule.Action,
				}
				if rule.PrependLastAsn != nil {
					exportRules[i]["prepend_last_asn"] = *rule.PrependLastAsn
				}
			}
			setValue("export_rules", exportRules, d, &diags)
		}
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, neighbor.NeighborID))

	return diags
}

func resourceRouterVRFBGPNeighborUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, neighborID, err := parseRouterVRFBGPNeighborImportID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	unlock := lockRouter(routerID)
	defer unlock()

	current, err := c.GetRouterVRFBGPNeighbor(routerID, vrfID, neighborID)
	if err != nil {
		return diag.FromErr(err)
	}

	updateRequest := gona.UpdateRouterVRFBGPNeighborRequest{
		Address:        d.Get("address").(string),
		IsShutdown:     d.Get("is_shutdown").(bool),
		DoAsOverride:   d.Get("do_as_override").(bool),
		DoNextHelpSelf: d.Get("do_next_hop_self").(bool),
		EnabledIPVersion: gona.BGPNeighborEnabledIPVersion{
			IPv4: d.Get("ipv4_enabled").(bool),
			IPv6: d.Get("ipv6_enabled").(bool),
		},
		ASN: gona.BGPNeighborASN{
			Remote: d.Get("remote_asn").(int),
		},
	}
	updateRequest.Timers, updateRequest.BFD = routerVRFBGPNeighborTimersAndBFD(d, current)

	if v, ok := d.GetOk("name"); ok {
		updateRequest.Name = v.(string)
	}

	if v, ok := d.GetOk("description"); ok {
		updateRequest.Description = v.(string)
	}

	if v, ok := d.GetOk("source_address"); ok {
		updateRequest.Source = &gona.BGPNeighborSource{
			Address: v.(string),
		}
	}

	if v, ok := d.GetOk("ebgp_multihop"); ok {
		multihop := v.(int)
		updateRequest.EbgpMultihop = &multihop
	}

	if v, ok := d.GetOk("md5_secret"); ok {
		updateRequest.MD5Secret = v.(string)
	}

	if v, ok := d.GetOk("import_rules"); ok {
		importRules := v.([]interface{})
		rules := make([]gona.BGPNeighborRouteMapRule, len(importRules))
		for i, r := range importRules {
			ruleMap := r.(map[string]interface{})
			rules[i] = gona.BGPNeighborRouteMapRule{
				PrefixListID: ruleMap["prefix_list_id"].(int),
				Action:       ruleMap["action"].(string),
			}
			if localPref, ok := ruleMap["set_local_preference"].(int); ok && localPref > 0 {
				rules[i].SetLocalPreference = &localPref
			}
		}
		updateRequest.Import = &gona.BGPNeighborRouteMap{
			DoDefaultDrop: d.Get("import_default_drop").(bool),
			Rules:         rules,
		}
	} else {
		updateRequest.Import = &gona.BGPNeighborRouteMap{
			DoDefaultDrop: d.Get("import_default_drop").(bool),
			Rules:         []gona.BGPNeighborRouteMapRule{},
		}
	}

	if v, ok := d.GetOk("export_rules"); ok {
		exportRules := v.([]interface{})
		rules := make([]gona.BGPNeighborRouteMapRule, len(exportRules))
		for i, r := range exportRules {
			ruleMap := r.(map[string]interface{})
			rules[i] = gona.BGPNeighborRouteMapRule{
				PrefixListID: ruleMap["prefix_list_id"].(int),
				Action:       ruleMap["action"].(string),
			}
			if prependAsn, ok := ruleMap["prepend_last_asn"].(int); ok && prependAsn > 0 {
				rules[i].PrependLastAsn = &prependAsn
			}
		}
		updateRequest.Export = &gona.BGPNeighborRouteMap{
			DoDefaultDrop: d.Get("export_default_drop").(bool),
			Rules:         rules,
		}
	} else {
		updateRequest.Export = &gona.BGPNeighborRouteMap{
			DoDefaultDrop: d.Get("export_default_drop").(bool),
			Rules:         []gona.BGPNeighborRouteMapRule{},
		}
	}

	_, err = c.UpdateRouterVRFBGPNeighbor(routerID, vrfID, neighborID, updateRequest)
	if err != nil {
		return diag.FromErr(err)
	}

	return resourceRouterVRFBGPNeighborRead(ctx, d, m)
}

func resourceRouterVRFBGPNeighborDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, neighborID, err := parseRouterVRFBGPNeighborImportID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	unlock := lockRouter(routerID)
	defer unlock()

	err = c.DeleteRouterVRFBGPNeighbor(routerID, vrfID, neighborID)
	if err != nil {
		if gona.IsV3NotFound(err) {
			return nil
		}
		return diag.FromErr(err)
	}
	return nil
}

func resourceRouterVRFBGPNeighborImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	routerID, vrfID, neighborID, err := parseRouterVRFBGPNeighborImportID(d.Id())
	if err != nil {
		return nil, fmt.Errorf("invalid import ID %q", d.Id())
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, neighborID))
	d.Set("router_id", routerID)
	d.Set("vrf_id", vrfID)
	d.Set("neighbor_id", neighborID)

	return []*schema.ResourceData{d}, nil
}

func parseRouterVRFBGPNeighborImportID(id string) (int, int, int, error) {
	parts := strings.SplitN(id, "/", 3)
	if len(parts) != 3 {
		return 0, 0, 0, fmt.Errorf("invalid BGP neighbor ID %q, expected \"routerId/vrfId/neighborId\"", id)
	}

	routerID, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid router_id %q: %w", parts[0], err)
	}

	vrfID, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid vrf_id %q: %w", parts[1], err)
	}

	neighborID, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid neighbor_id %q: %w", parts[2], err)
	}

	return routerID, vrfID, neighborID, nil
}
