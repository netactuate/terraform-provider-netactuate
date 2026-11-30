package netactuate

import (
	"context"
	"fmt"
	"log"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

func resourceRouterVRFFirewallBinding() *schema.Resource {
	return &schema.Resource{
		Description: "Beta. The cloud router family is in beta: behaviour and schema may change. " +
			"Binds a netactuate_router_vrf_firewall_ruleset to one direction of an interface or tunnel in a cloud router VRF, so that the ruleset filters that traffic. " +
			"" +
			"Applying a binding whose ruleset's default_action is drop or reject stops all unmatched traffic in that direction at once. Review the plan before applying. " +
			"An interface and direction can have one binding. Any change replaces the binding: the old one is destroyed before the new one is created, and the interface is unfiltered in between. " +
			"Set ruleset_id, interface_id and tunnel_id from the ruleset, interface and tunnel resources rather than as literal IDs, so that Terraform destroys the binding before them. " +
			"Only interfaces and tunnels you created in this VRF can be bound. IPv4 only.",
		CreateContext: resourceRouterVRFFirewallBindingCreate,
		ReadContext:   resourceRouterVRFFirewallBindingRead,
		DeleteContext: resourceRouterVRFFirewallBindingDelete,
		Importer: &schema.ResourceImporter{
			StateContext: resourceRouterVRFFirewallBindingImport,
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
			"ruleset_id": {
				Type:             schema.TypeInt,
				Required:         true,
				ForceNew:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
				Description:      "The ID of the ruleset to bind, from netactuate_router_vrf_firewall_ruleset. Changing it replaces the binding.",
			},
			"interface_id": {
				Type:             schema.TypeInt,
				Optional:         true,
				ForceNew:         true,
				ExactlyOneOf:     []string{"interface_id", "tunnel_id"},
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
				Description:      "The ID of an interface in this VRF, from netactuate_router_vrf_interface. Set exactly one of interface_id and tunnel_id.",
			},
			"tunnel_id": {
				Type:             schema.TypeInt,
				Optional:         true,
				ForceNew:         true,
				ExactlyOneOf:     []string{"interface_id", "tunnel_id"},
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
				Description:      "The ID of a tunnel in this VRF, from netactuate_router_vrf_tunnel. Set exactly one of interface_id and tunnel_id.",
			},
			"direction": {
				Type:             schema.TypeString,
				Required:         true,
				ForceNew:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice([]string{"in", "out", "local"}, false)),
				Description:      "The traffic to filter: in (arriving and forwarded), out (forwarded out; not traffic the router sends) or local (arriving for the router itself).",
			},
			"binding_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The ID of the binding.",
			},
		},
	}
}

func resourceRouterVRFFirewallBindingCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return createRouterVRFFirewallBinding(ctx, d, m, lockRouter)
}

// createRouterVRFFirewallBinding is Create with the router lock as a parameter.
func createRouterVRFFirewallBinding(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)

	confirm := true
	req := gona.CreateRouterVRFFirewallBindingRequest{
		RulesetID:   d.Get("ruleset_id").(int),
		Direction:   d.Get("direction").(string),
		ConfirmDrop: &confirm,
	}
	if id := d.Get("interface_id").(int); id != 0 {
		req.InterfaceID = &id
	}
	if id := d.Get("tunnel_id").(int); id != 0 {
		req.TunnelID = &id
	}

	err := func() error {
		unlock := lock(routerID)
		defer unlock()

		if _, err := c.ListRouterVRFFirewallBindings(routerID, vrfID); err != nil {
			return err
		}

		resp, err := c.CreateRouterVRFFirewallBinding(routerID, vrfID, req)
		if err != nil {
			return err
		}
		d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, resp.BindingID))
		return nil
	}()
	if err != nil {
		return diag.FromErr(err)
	}

	return resourceRouterVRFFirewallBindingRead(ctx, d, m)
}

func resourceRouterVRFFirewallBindingRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, bindingID, err := parseRouterVRFFirewallID(d.Id(), "binding")
	if err != nil {
		return diag.FromErr(err)
	}

	binding, err := c.GetRouterVRFFirewallBinding(routerID, vrfID, bindingID)
	if err != nil {
		if gona.IsV3NotFound(err) {
			log.Printf("[WARN] firewall binding %d not found on router %d VRF %d, removing it from state", bindingID, routerID, vrfID)
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}

	var diags diag.Diagnostics

	setValue("router_id", routerID, d, &diags)
	setValue("vrf_id", vrfID, d, &diags)
	setValue("binding_id", bindingID, d, &diags)
	setValue("ruleset_id", binding.RulesetID, d, &diags)
	setValue("interface_id", intOrZero(binding.InterfaceID), d, &diags)
	setValue("tunnel_id", intOrZero(binding.TunnelID), d, &diags)
	setValue("direction", binding.Direction, d, &diags)

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, bindingID))

	return diags
}

func resourceRouterVRFFirewallBindingDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return deleteRouterVRFFirewallBinding(ctx, d, m, lockRouter)
}

// deleteRouterVRFFirewallBinding is Delete with the router lock as a parameter.
func deleteRouterVRFFirewallBinding(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, bindingID, err := parseRouterVRFFirewallID(d.Id(), "binding")
	if err != nil {
		return diag.FromErr(err)
	}

	err = func() error {
		unlock := lock(routerID)
		defer unlock()

		if _, err := c.GetRouterVRFFirewallBinding(routerID, vrfID, bindingID); err != nil {
			return err
		}
		return c.DeleteRouterVRFFirewallBinding(routerID, vrfID, bindingID)
	}()
	if err != nil && !gona.IsV3NotFound(err) {
		return diag.FromErr(err)
	}

	d.SetId("")
	return nil
}

func resourceRouterVRFFirewallBindingImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	routerID, vrfID, bindingID, err := parseRouterVRFFirewallID(d.Id(), "binding")
	if err != nil {
		return nil, err
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, bindingID))
	d.Set("router_id", routerID)
	d.Set("vrf_id", vrfID)

	return []*schema.ResourceData{d}, nil
}
