package netactuate

import (
	"context"
	"fmt"
	"log"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

// firewallRuleStates are the connection states a rule can match.
var firewallRuleStates = []string{"established", "related", "new", "invalid"}

var firewallActions = []string{"accept", "drop", "reject"}

func resourceRouterVRFFirewallRuleset() *schema.Resource {
	return &schema.Resource{
		Description: "Beta. The cloud router family is in beta: behaviour and schema may change. " +
			"Manages an IPv4 firewall ruleset in a cloud router VRF. " +
			"" +
			"A ruleset filters nothing until netactuate_router_vrf_firewall_binding binds it to an interface or tunnel. " +
			"Every update replaces the whole ruleset in one commit; rule numbers are yours and stay as written. " +
			"Changing default_action to drop or reject on a bound ruleset stops unmatched traffic on every interface and direction it is bound to. Review the plan before applying. " +
			"Destroy is refused while the ruleset has bindings: destroy them first. Reference ruleset_id from the binding rather than writing the ID, so that Terraform does this in the right order. " +
			"IPv4 only.",
		CreateContext: resourceRouterVRFFirewallRulesetCreate,
		ReadContext:   resourceRouterVRFFirewallRulesetRead,
		UpdateContext: resourceRouterVRFFirewallRulesetUpdate,
		DeleteContext: resourceRouterVRFFirewallRulesetDelete,
		CustomizeDiff: resourceRouterVRFFirewallRulesetCustomizeDiff,
		Importer: &schema.ResourceImporter{
			StateContext: resourceRouterVRFFirewallRulesetImport,
		},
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
			"name": {
				Type:             schema.TypeString,
				Required:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringLenBetween(1, 64)),
				Description:      "The name of the ruleset, 1 to 64 characters.",
			},
			"description": {
				Type:             schema.TypeString,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringLenBetween(0, 255)),
				Description:      "A description of the ruleset, at most 255 characters.",
			},
			"default_action": {
				Type:             schema.TypeString,
				Required:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice(firewallActions, false)),
				Description:      "What happens to traffic no rule matches: accept, drop or reject. With drop or reject, every interface and direction the ruleset is bound to stops passing unmatched traffic as soon as the apply runs, which can cut traffic, including BGP, IKE and WireGuard to the router for a local binding. Review the plan.",
			},
			"rule": {
				Type:        schema.TypeList,
				Optional:    true,
				Description: "A rule. Write the rule blocks in ascending number order; a plan with numbers out of order or used twice is refused.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"number": {
							Type:             schema.TypeInt,
							Required:         true,
							ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(1, 9999)),
							Description:      "The rule number, from 1 to 9999, unique in the ruleset. Rules are evaluated in number order.",
						},
						"action": {
							Type:             schema.TypeString,
							Required:         true,
							ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice(firewallActions, false)),
							Description:      "The action for matching traffic: accept, drop or reject.",
						},
						"protocol": {
							Type:             schema.TypeString,
							Optional:         true,
							ValidateDiagFunc: validateRouterFirewallProtocol,
							Description:      "The protocol to match: tcp, udp, icmp, all, or a protocol number from 0 to 255 without leading zeros (e.g. 47). Matches any protocol when unset.",
						},
						"source_address": {
							Type:             schema.TypeString,
							Optional:         true,
							ValidateDiagFunc: validateFirewallAddress,
							Description:      "The source IPv4 network in CIDR notation with the host bits zero (e.g. 192.0.2.0/24, or 192.0.2.10/32 for one address).",
						},
						"source_port": {
							Type:             schema.TypeString,
							Optional:         true,
							ValidateDiagFunc: validateFirewallPort,
							Description:      "The source port (e.g. 53) or ascending port range (e.g. 1000-2000), from 1 to 65535 without leading zeros. Needs protocol tcp or udp.",
						},
						"destination_address": {
							Type:             schema.TypeString,
							Optional:         true,
							ValidateDiagFunc: validateFirewallAddress,
							Description:      "The destination IPv4 network in CIDR notation with the host bits zero.",
						},
						"destination_port": {
							Type:             schema.TypeString,
							Optional:         true,
							ValidateDiagFunc: validateFirewallPort,
							Description:      "The destination port or ascending port range, as for source_port. Needs protocol tcp or udp.",
						},
						"state": {
							Type:        schema.TypeSet,
							Optional:    true,
							Description: "Connection states to match: established, related, new or invalid. Matches any state when unset.",
							Elem: &schema.Schema{
								Type:             schema.TypeString,
								ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice(firewallRuleStates, false)),
							},
						},
						"log": {
							Type:        schema.TypeBool,
							Optional:    true,
							Default:     false,
							Description: "Log matching packets on the router. Defaults to false.",
						},
						"description": {
							Type:             schema.TypeString,
							Optional:         true,
							ValidateDiagFunc: validateFirewallRuleDescription,
							Description:      "A description of the rule: one line of at most 255 characters.",
						},
					},
				},
			},
			"ruleset_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The ID of the ruleset, for netactuate_router_vrf_firewall_binding.",
			},
		},
	}
}

func firewallValueError(summary, detail string, p cty.Path) diag.Diagnostics {
	return diag.Diagnostics{diag.Diagnostic{
		Severity:      diag.Error,
		Summary:       summary,
		Detail:        detail,
		AttributePath: p,
	}}
}

// validateRouterFirewallProtocol accepts a protocol name or a protocol number
// without leading zeros.
func validateRouterFirewallProtocol(v interface{}, p cty.Path) diag.Diagnostics {
	s, _ := v.(string)
	switch s {
	case "tcp", "udp", "icmp", "all":
		return nil
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 0 && n <= 255 && strconv.Itoa(n) == s {
		return nil
	}
	return firewallValueError("Invalid protocol", fmt.Sprintf("%q is not a protocol: use tcp, udp, icmp, all, or a number from 0 to 255 without leading zeros.", s), p)
}

// validateFirewallAddress accepts an IPv4 network in canonical CIDR form:
// host bits zero, no leading zeros, nothing IPv4-mapped.
func validateFirewallAddress(v interface{}, p cty.Path) diag.Diagnostics {
	s, _ := v.(string)
	prefix, err := netip.ParsePrefix(s)
	if err != nil || !prefix.Addr().Is4() || prefix.String() != s {
		return firewallValueError("Invalid address", fmt.Sprintf("%q is not an IPv4 network in CIDR notation (e.g. 192.0.2.0/24).", s), p)
	}
	if prefix.Masked() != prefix {
		return firewallValueError("Invalid address", fmt.Sprintf("%q has host bits set; use the network address %s, or a /32 for one address.", s, prefix.Masked()), p)
	}
	return nil
}

// validateFirewallPort accepts "N" or an ascending "N-M", from 1 to 65535,
// without leading zeros.
func validateFirewallPort(v interface{}, p cty.Path) diag.Diagnostics {
	s, _ := v.(string)
	ends := strings.Split(s, "-")
	ok := len(ends) <= 2
	var numbers []int
	for _, end := range ends {
		n, err := strconv.Atoi(end)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != end {
			ok = false
			break
		}
		numbers = append(numbers, n)
	}
	if ok && len(numbers) == 2 && numbers[0] > numbers[1] {
		ok = false
	}
	if !ok {
		return firewallValueError("Invalid port", fmt.Sprintf("%q is not a port or ascending port range from 1 to 65535 without leading zeros (e.g. 443 or 1000-2000).", s), p)
	}
	return nil
}

func validateFirewallRuleDescription(v interface{}, p cty.Path) diag.Diagnostics {
	s, _ := v.(string)
	if len(s) > 255 || strings.ContainsAny(s, "\r\n\x00") {
		return firewallValueError("Invalid rule description", "A rule description must be one line of at most 255 characters.", p)
	}
	return nil
}

// resourceRouterVRFFirewallRulesetCustomizeDiff refuses rule blocks out of
// ascending number order or with a repeated number.
func resourceRouterVRFFirewallRulesetCustomizeDiff(_ context.Context, d *schema.ResourceDiff, _ interface{}) error {
	rules := d.Get("rule").([]interface{})

	seen := map[int]bool{}
	last := 0
	for i := range rules {
		key := fmt.Sprintf("rule.%d.number", i)
		if !d.NewValueKnown(key) {
			continue
		}
		number := d.Get(key).(int)
		if seen[number] {
			return fmt.Errorf("rule number %d is used by more than one rule; rule numbers must be unique", number)
		}
		if number < last {
			return fmt.Errorf("rule number %d comes after rule number %d; write the rule blocks in ascending number order", number, last)
		}
		seen[number] = true
		last = number
	}

	return nil
}

func resourceRouterVRFFirewallRulesetCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return createRouterVRFFirewallRuleset(ctx, d, m, lockRouter)
}

// createRouterVRFFirewallRuleset is Create with the router lock as a parameter.
func createRouterVRFFirewallRuleset(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	req := buildRouterVRFFirewallRulesetRequest(d)

	err := func() error {
		unlock := lock(routerID)
		defer unlock()

		if _, err := c.ListRouterVRFFirewallRulesets(routerID, vrfID); err != nil {
			return err
		}

		resp, err := c.CreateRouterVRFFirewallRuleset(routerID, vrfID, req)
		if err != nil {
			return err
		}
		d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, resp.RulesetID))
		return nil
	}()
	if err != nil {
		return diag.FromErr(err)
	}

	return resourceRouterVRFFirewallRulesetRead(ctx, d, m)
}

func resourceRouterVRFFirewallRulesetRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, rulesetID, err := parseRouterVRFFirewallID(d.Id(), "ruleset")
	if err != nil {
		return diag.FromErr(err)
	}

	ruleset, err := c.GetRouterVRFFirewallRuleset(routerID, vrfID, rulesetID)
	if err != nil {
		if gona.IsV3NotFound(err) {
			log.Printf("[WARN] firewall ruleset %d not found on router %d VRF %d, removing it from state", rulesetID, routerID, vrfID)
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}

	var diags diag.Diagnostics

	setValue("router_id", routerID, d, &diags)
	setValue("vrf_id", vrfID, d, &diags)
	setValue("ruleset_id", rulesetID, d, &diags)
	if ruleset.Name != nil {
		setValue("name", *ruleset.Name, d, &diags)
		description := ""
		if ruleset.Description != nil {
			description = *ruleset.Description
		}
		setValue("description", description, d, &diags)
	}
	setValue("default_action", ruleset.DefaultAction, d, &diags)
	setValue("rule", flattenRouterVRFFirewallRules(ruleset.Rules), d, &diags)

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, rulesetID))

	return diags
}

func flattenRouterVRFFirewallRules(rules []gona.RouterVRFFirewallRule) []map[string]interface{} {
	result := make([]map[string]interface{}, len(rules))
	for i, rule := range rules {
		item := map[string]interface{}{
			"number":              rule.Number,
			"action":              rule.Action,
			"protocol":            rule.Protocol,
			"source_address":      "",
			"source_port":         "",
			"destination_address": "",
			"destination_port":    "",
			"log":                 rule.Log,
			"description":         rule.Description,
		}
		if rule.Source != nil {
			item["source_address"] = rule.Source.Address
			item["source_port"] = rule.Source.Port
		}
		if rule.Destination != nil {
			item["destination_address"] = rule.Destination.Address
			item["destination_port"] = rule.Destination.Port
		}
		stateItems := make([]interface{}, len(rule.State))
		for j, state := range rule.State {
			stateItems[j] = state
		}
		item["state"] = stateItems
		result[i] = item
	}
	return result
}

func resourceRouterVRFFirewallRulesetUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return updateRouterVRFFirewallRuleset(ctx, d, m, lockRouter)
}

// updateRouterVRFFirewallRuleset is Update with the router lock as a parameter.
func updateRouterVRFFirewallRuleset(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, rulesetID, err := parseRouterVRFFirewallID(d.Id(), "ruleset")
	if err != nil {
		return diag.FromErr(err)
	}

	req := buildRouterVRFFirewallRulesetRequest(d)
	if req.DefaultAction != "accept" {
		confirm := true
		req.ConfirmDrop = &confirm
	}

	err = func() error {
		unlock := lock(routerID)
		defer unlock()

		if _, err := c.ListRouterVRFFirewallRulesets(routerID, vrfID); err != nil {
			return err
		}
		return c.UpdateRouterVRFFirewallRuleset(routerID, vrfID, rulesetID, req)
	}()
	if err != nil {
		return diag.FromErr(err)
	}

	return resourceRouterVRFFirewallRulesetRead(ctx, d, m)
}

func resourceRouterVRFFirewallRulesetDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return deleteRouterVRFFirewallRuleset(ctx, d, m, lockRouter)
}

// rulesetBoundRefusal matches the API's refusal to delete a bound ruleset.
var rulesetBoundRefusal = regexp.MustCompile(`Remove bindings ([0-9 ]+) first`)

// deleteRouterVRFFirewallRuleset is Delete with the router lock as a parameter.
// It refuses a ruleset that still has bindings.
func deleteRouterVRFFirewallRuleset(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, rulesetID, err := parseRouterVRFFirewallID(d.Id(), "ruleset")
	if err != nil {
		return diag.FromErr(err)
	}

	err = func() error {
		unlock := lock(routerID)
		defer unlock()

		ruleset, err := c.GetRouterVRFFirewallRuleset(routerID, vrfID, rulesetID)
		if err != nil {
			return err
		}
		if len(ruleset.Bindings) > 0 {
			ids := make([]string, len(ruleset.Bindings))
			for i, binding := range ruleset.Bindings {
				ids[i] = strconv.Itoa(binding.BindingID)
			}
			return rulesetBoundError(routerID, vrfID, rulesetID, strings.Join(ids, " "))
		}

		err = c.DeleteRouterVRFFirewallRuleset(routerID, vrfID, rulesetID)
		if err != nil && !gona.IsV3NotFound(err) {
			if match := rulesetBoundRefusal.FindStringSubmatch(err.Error()); match != nil {
				return rulesetBoundError(routerID, vrfID, rulesetID, strings.TrimSpace(match[1]))
			}
		}
		return err
	}()
	if err != nil && !gona.IsV3NotFound(err) {
		return diag.FromErr(err)
	}

	d.SetId("")
	return nil
}

func rulesetBoundError(routerID, vrfID, rulesetID int, bindingIDs string) error {
	return fmt.Errorf("firewall ruleset %d on router %d VRF %d is still bound (binding %s), so it can't be destroyed. Destroy those bindings first; a binding not managed by this configuration must be removed in the portal or through the API", rulesetID, routerID, vrfID, bindingIDs)
}

// buildRouterVRFFirewallRulesetRequest builds the ruleset request from config.
func buildRouterVRFFirewallRulesetRequest(d *schema.ResourceData) gona.CreateRouterVRFFirewallRulesetRequest {
	req := gona.CreateRouterVRFFirewallRulesetRequest{
		Name:          d.Get("name").(string),
		DefaultAction: d.Get("default_action").(string),
		Rules:         []gona.RouterVRFFirewallRule{},
	}
	if v, ok := d.GetOk("description"); ok {
		description := v.(string)
		req.Description = &description
	}

	for _, r := range d.Get("rule").([]interface{}) {
		rule, _ := r.(map[string]interface{})
		item := gona.RouterVRFFirewallRule{
			Number:      rule["number"].(int),
			Action:      rule["action"].(string),
			Protocol:    rule["protocol"].(string),
			Log:         rule["log"].(bool),
			Description: rule["description"].(string),
			Source:      firewallMatch(rule["source_address"].(string), rule["source_port"].(string)),
			Destination: firewallMatch(rule["destination_address"].(string), rule["destination_port"].(string)),
		}
		if set, ok := rule["state"].(*schema.Set); ok {
			for _, s := range set.List() {
				item.State = append(item.State, s.(string))
			}
		}
		req.Rules = append(req.Rules, item)
	}

	return req
}

func firewallMatch(address, port string) *gona.RouterVRFFirewallMatch {
	if address == "" && port == "" {
		return nil
	}
	return &gona.RouterVRFFirewallMatch{Address: address, Port: port}
}

func resourceRouterVRFFirewallRulesetImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	routerID, vrfID, rulesetID, err := parseRouterVRFFirewallID(d.Id(), "ruleset")
	if err != nil {
		return nil, err
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, rulesetID))
	d.Set("router_id", routerID)
	d.Set("vrf_id", vrfID)

	return []*schema.ResourceData{d}, nil
}

// parseRouterVRFFirewallID parses a ruleset or binding ID,
// "routerId/vrfId/<kind>Id".
func parseRouterVRFFirewallID(id, kind string) (int, int, int, error) {
	parts := strings.Split(id, "/")
	if len(parts) != 3 {
		return 0, 0, 0, fmt.Errorf("invalid firewall %s ID %q, expected \"routerId/vrfId/%sId\"", kind, id, kind)
	}

	routerID, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid router_id %q: %w", parts[0], err)
	}

	vrfID, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid vrf_id %q: %w", parts[1], err)
	}

	itemID, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid %s_id %q: %w", kind, parts[2], err)
	}

	return routerID, vrfID, itemID, nil
}
