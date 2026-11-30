package netactuate

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

func resourceRouterVRFSNATRule() *schema.Resource {
	return &schema.Resource{
		Description:   "Beta. The cloud router family is in beta: behaviour and schema may change. Manages a source NAT rule in a cloud router VRF.",
		CreateContext: resourceRouterVRFSNATRuleCreate,
		ReadContext:   resourceRouterVRFSNATRuleRead,
		UpdateContext: resourceRouterVRFSNATRuleUpdate,
		DeleteContext: resourceRouterVRFSNATRuleDelete,
		Importer: &schema.ResourceImporter{
			StateContext: resourceRouterVRFSNATRuleImport,
		},
		Schema: map[string]*schema.Schema{
			"router_id": {
				Type:        schema.TypeInt,
				Required:    true,
				ForceNew:    true,
				Description: "The ID of the cloud router",
			},
			"vrf_id": {
				Type:        schema.TypeInt,
				Required:    true,
				ForceNew:    true,
				Description: "The ID of the VRF",
			},
			"snat_rule_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The SNAT rule ID assigned by the API",
			},
			"ip_version": {
				Type:             schema.TypeInt,
				Required:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntInSlice([]int{4})),
				Description:      "IP version for this rule. Must be 4",
			},
			"ip_version_computed": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The value is computed based on the 'ip_version' field",
			},
			"protocol": {
				Type:             schema.TypeString,
				Required:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice(routerNATProtocols, false)),
				Description:      "Protocol to match (TCP, UDP, ICMP or ALL). Ports can only be set with TCP or UDP",
			},
			"description": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "Human-readable description of the rule",
			},
			"match_interface_id": {
				Type:         schema.TypeInt,
				Optional:     true,
				ExactlyOneOf: routerNATMatchKeys,
				Description:  "The interface the traffic is going out of. Exactly one of match_interface_id, match_tunnel_id, match_ipsec_peer_id or match_public_interface is required",
			},
			"match_tunnel_id": {
				Type:         schema.TypeInt,
				Optional:     true,
				ExactlyOneOf: routerNATMatchKeys,
				Description:  "The tunnel the traffic is going out of",
			},
			"match_ipsec_peer_id": {
				Type:         schema.TypeInt,
				Optional:     true,
				ExactlyOneOf: routerNATMatchKeys,
				Description:  "The IPsec peer whose tunnel interface the traffic is going out of",
			},
			"match_public_interface": {
				Type:             schema.TypeBool,
				Optional:         true,
				ExactlyOneOf:     routerNATMatchKeys,
				ValidateDiagFunc: validateRouterNATPublicInterface,
				Description:      "Set to true to match traffic going out of the router's public interface.",
			},
			"match_network": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The IP network to match against for outbound traffic",
			},
			"match_port_start": {
				Type:             schema.TypeInt,
				Optional:         true,
				Description:      "Start of the match port range (1-32000)",
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(1, 32000)),
			},
			"match_port_end": {
				Type:             schema.TypeInt,
				Optional:         true,
				Description:      "End of the match port range (1-32000)",
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(1, 32000)),
			},
			"translation_network": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The IP network you want to translate traffic to",
			},
			"translation_port_start": {
				Type:             schema.TypeInt,
				Optional:         true,
				Description:      "Start of the translation port range (1-32000)",
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(1, 32000)),
			},
			"translation_port_end": {
				Type:             schema.TypeInt,
				Optional:         true,
				Description:      "End of the translation port range (1-32000)",
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(1, 32000)),
			},
			"priority_location": {
				Type:             schema.TypeString,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice([]string{"start", "end", "after"}, false)),
				Description:      "Place this rule at 'start', 'end', or 'after' another rule",
			},
			"priority_after_snat_rule_id": {
				Type:        schema.TypeInt,
				Optional:    true,
				Description: "Place this rule after the given SNAT rule ID",
			},
		},
		CustomizeDiff: func(ctx context.Context, diff *schema.ResourceDiff, meta interface{}) error {
			if err := checkRouterNATPorts(diff); err != nil {
				return err
			}
			protocol := diff.Get("protocol").(string)
			_, hasMatchPortStart := diff.GetOk("match_port_start")
			_, hasMatchPortEnd := diff.GetOk("match_port_end")
			_, hasTranslationPortStart := diff.GetOk("translation_port_start")
			_, hasTranslationPortEnd := diff.GetOk("translation_port_end")

			if protocol == "TCP" && (hasMatchPortStart || hasMatchPortEnd) {
				if !hasTranslationPortStart || !hasTranslationPortEnd {
					return fmt.Errorf("translation_port_start and translation_port_end are required when protocol is TCP and match_port_start or match_port_end is set")
				}
			}
			return nil
		},
	}
}

func buildSNATPortRange(d *schema.ResourceData, startKey, endKey string) *gona.VPCPortRange {
	start, hasStart := d.GetOk(startKey)
	end, hasEnd := d.GetOk(endKey)

	if !hasStart && !hasEnd {
		return nil
	}

	portRange := &gona.VPCPortRange{}
	if hasStart {
		portRange.Start = start.(int)
	}
	if hasEnd {
		portRange.End = end.(int)
	}
	return portRange
}

func buildSNATMatchConfig(d *schema.ResourceData) *gona.RouterVRFNATMatch {
	return buildRouterNATMatch(d, buildSNATPortRange(d, "match_port_start", "match_port_end"))
}

func buildSNATTranslationConfig(d *schema.ResourceData) *struct {
	Network string             `json:"network"`
	Port    *gona.VPCPortRange `json:"port,omitempty"`
} {
	return &struct {
		Network string             `json:"network"`
		Port    *gona.VPCPortRange `json:"port,omitempty"`
	}{
		Network: d.Get("translation_network").(string),
		Port:    buildSNATPortRange(d, "translation_port_start", "translation_port_end"),
	}
}

func buildSNATPriorityConfig(d *schema.ResourceData) *struct {
	Location        string `json:"location,omitempty"`
	AfterSnatRuleId *int   `json:"afterSnatRuleId,omitempty"`
} {

	var afterSnatRuleID *int
	if v, ok := d.GetOk("priority_after_snat_rule_id"); ok {
		val := v.(int)
		afterSnatRuleID = &val
	}
	location := d.Get("priority_location").(string)

	// priority is optional at the API, but when the object IS present its location is
	// required. Returning a non-nil struct with an empty location emitted "priority": {}
	// because of the omitempty tag, and the platform rejected it with
	// missing_required_fields: ["priority.location"]. Omit the whole object instead.
	if location == "" {
		return nil
	}

	return &struct {
		Location        string `json:"location,omitempty"`
		AfterSnatRuleId *int   `json:"afterSnatRuleId,omitempty"`
	}{
		Location:        location,
		AfterSnatRuleId: afterSnatRuleID,
	}

}

func resourceRouterVRFSNATRuleCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	ipVersion := d.Get("ip_version").(int)

	unlock := lockRouter(routerID)
	defer unlock()

	req := &gona.CreateRouterVRFSNATRuleRequest{
		IPVersion:   d.Get("ip_version").(int),
		Protocol:    d.Get("protocol").(string),
		Match:       buildSNATMatchConfig(d),
		Translation: buildSNATTranslationConfig(d),
		Priority:    buildSNATPriorityConfig(d),
	}

	if v, ok := d.GetOk("description"); ok {
		req.Description = v.(string)
	}

	rule, err := c.CreateRouterVRFSNATRule(routerID, vrfID, req)
	if err != nil {
		return diag.FromErr(err)
	}

	var diags diag.Diagnostics
	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, rule.SNATRuleID))
	setValue("snat_rule_id", rule.SNATRuleID, d, &diags)
	setValue("ip_version_computed", ipVersion, d, &diags)
	return resourceRouterVRFSNATRuleRead(ctx, d, m)
}

func resourceRouterVRFSNATRuleRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, snatRuleID, err := parseRouterVRFSNATRuleResourceID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	ipVersion := d.Get("ip_version_computed").(int)
	if ipVersion == 0 {
		ipVersion = d.Get("ip_version").(int)
	}

	rule, err := c.GetRouterVRFSNATRule(routerID, vrfID, snatRuleID)
	if err != nil {
		if gona.IsV3NotFound(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}
	if rule.IPVersion != 0 {
		ipVersion = rule.IPVersion
	}
	if ipVersion == 0 && rule.Match != nil {
		ipVersion = ipVersionFromNetwork(rule.Match.Network)
	}
	if ipVersion == 0 && rule.Translation != nil {
		ipVersion = ipVersionFromNetwork(rule.Translation.Network)
	}

	var diags diag.Diagnostics

	setValue("router_id", routerID, d, &diags)
	setValue("vrf_id", vrfID, d, &diags)
	setValue("ip_version", ipVersion, d, &diags)
	setValue("ip_version_computed", ipVersion, d, &diags)
	setValue("snat_rule_id", rule.SNATRuleID, d, &diags)
	setValue("protocol", rule.Protocol, d, &diags)
	setValue("description", rule.Description, d, &diags)

	if rule.Match != nil {
		setRouterNATMatch(d, rule.Match, &diags)
		setValue("match_network", rule.Match.Network, d, &diags)
		if rule.Match.Port != nil {
			setValue("match_port_start", rule.Match.Port.Start, d, &diags)
			setValue("match_port_end", rule.Match.Port.End, d, &diags)
		}
	}

	if rule.Translation != nil {
		setValue("translation_network", rule.Translation.Network, d, &diags)
		if rule.Translation.Port != nil {
			setValue("translation_port_start", rule.Translation.Port.Start, d, &diags)
			setValue("translation_port_end", rule.Translation.Port.End, d, &diags)
		}
	}

	if rule.Priority != nil {
		setValue("priority_location", rule.Priority.Location, d, &diags)
		setValue("priority_after_snat_rule_id", rule.Priority.AfterSnatRuleId, d, &diags)
	} else {
		if v, ok := d.GetOk("priority_location"); ok {
			setValue("priority_location", v.(string), d, &diags)
		}
		if v, ok := d.GetOk("priority_after_snat_rule_id"); ok {
			setValue("priority_after_snat_rule_id", v.(int), d, &diags)
		}
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, rule.SNATRuleID))

	return diags
}

func resourceRouterVRFSNATRuleUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, snatRuleID, err := parseRouterVRFSNATRuleResourceID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	ipVersion := d.Get("ip_version").(int)

	unlock := lockRouter(routerID)
	defer unlock()

	req := &gona.UpdateRouterVRFSNATRuleRequest{
		IPVersion:   ipVersion,
		Protocol:    d.Get("protocol").(string),
		Description: d.Get("description").(string),
		Match:       buildSNATMatchConfig(d),
		Translation: buildSNATTranslationConfig(d),
		Priority:    buildSNATPriorityConfig(d),
	}

	_, err = c.UpdateRouterVRFSNATRule(routerID, vrfID, snatRuleID, req)
	if err != nil {
		return diag.FromErr(err)
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, snatRuleID))
	return resourceRouterVRFSNATRuleRead(ctx, d, m)
}

func resourceRouterVRFSNATRuleDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, snatRuleID, err := parseRouterVRFSNATRuleResourceID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	unlock := lockRouter(routerID)
	defer unlock()

	err = c.DeleteRouterVRFSNATRule(routerID, vrfID, snatRuleID)
	if err != nil {
		if gona.IsV3NotFound(err) {
			return nil
		}
		return diag.FromErr(err)
	}

	return nil
}

func resourceRouterVRFSNATRuleImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	routerID, vrfID, snatRuleID, err := parseRouterVRFSNATRuleResourceID(d.Id())
	if err != nil {
		return nil, fmt.Errorf("invalid import ID %q, expected \"routerId/vrfId/snatRuleId\"", d.Id())
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, snatRuleID))
	d.Set("router_id", routerID)
	d.Set("vrf_id", vrfID)
	d.Set("snat_rule_id", snatRuleID)

	return []*schema.ResourceData{d}, nil
}

func parseRouterVRFSNATRuleResourceID(id string) (int, int, int, error) {
	parts := strings.SplitN(id, "/", 3)
	if len(parts) != 3 {
		return 0, 0, 0, fmt.Errorf("invalid SNAT rule ID %q, expected \"routerId/vrfId/snatRuleId\"", id)
	}

	routerID, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid router_id %q: %w", parts[0], err)
	}

	vrfID, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid vrf_id %q: %w", parts[1], err)
	}

	snatRuleID, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid snat_rule_id %q: %w", parts[2], err)
	}

	return routerID, vrfID, snatRuleID, nil
}
