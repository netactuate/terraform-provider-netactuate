package netactuate

import (
	"context"
	"fmt"
	"log"
	"net/netip"
	"strconv"
	"strings"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

func resourceRouterVRFOSPF() *schema.Resource {
	return &schema.Resource{
		Description: "Beta. The cloud router family is in beta: behaviour and schema may change. " +
			"Manages the OSPF configuration of a cloud router VRF. " +
			"" +
			"The VRF has one OSPF configuration, and every create or update replaces all of it: it re-applies every OSPF setting in the VRF, and changing an interface's area, network type, hello or dead interval, or the OSPF router ID resets that adjacency. " +
			"Create checks that the VRF has no OSPF configured and fails if it has; import it instead. " +
			"Destroy removes OSPF from the VRF, which drops every adjacency in it. " +
			"Set interface_id and tunnel_id from the netactuate_router_vrf_interface and netactuate_router_vrf_tunnel resources rather than as literal IDs, so that Terraform removes OSPF before the interfaces and tunnels it uses. " +
			"Area network names and descriptions aren't managed; an apply drops any set outside Terraform.",
		CreateContext: resourceRouterVRFOSPFCreate,
		ReadContext:   resourceRouterVRFOSPFRead,
		UpdateContext: resourceRouterVRFOSPFUpdate,
		DeleteContext: resourceRouterVRFOSPFDelete,
		CustomizeDiff: resourceRouterVRFOSPFCustomizeDiff,
		Importer: &schema.ResourceImporter{
			StateContext: resourceRouterVRFOSPFImport,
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
			"ospf_router_id": {
				Type:             schema.TypeString,
				Optional:         true,
				Computed:         true,
				ValidateDiagFunc: validateOSPFRouterID,
				Description:      "The OSPF router ID, an IPv4 address. When unset, the API uses the VRF's BGP router ID, else the first IPv4 address on a dummy interface in the VRF, and this attribute shows the one it chose. Removing it from the configuration doesn't change the router ID by itself: the next apply that changes an area or interface lets the API choose again (the plan shows it as known after apply), which can reset adjacencies.",
			},
			"area": {
				Type:        schema.TypeList,
				Required:    true,
				MinItems:    1,
				Description: "An OSPF area.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"area_id": {
							Type:             schema.TypeString,
							Required:         true,
							ValidateDiagFunc: validateOSPFAreaID,
							Description:      "The area ID: a number from 0 to 4294967295 (e.g. 0) or a dotted quad (e.g. 0.0.0.0). The two forms are distinct values: write the area the same way here and in the interface blocks.",
						},
						"networks": {
							Type:        schema.TypeList,
							Optional:    true,
							Description: "IPv4 networks in the area, in CIDR notation with the host bits zero (e.g. 192.0.2.0/24). Use either area networks or interface blocks, not both.",
							Elem: &schema.Schema{
								Type:             schema.TypeString,
								ValidateDiagFunc: validateOSPFNetwork,
							},
						},
					},
				},
			},
			"interface": {
				Type:        schema.TypeList,
				Optional:    true,
				Description: "An interface or tunnel that runs OSPF. Use either interface blocks or area networks, not both.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"interface_id": {
							Type:             schema.TypeInt,
							Optional:         true,
							ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
							Description:      "The ID of an interface in this VRF, from netactuate_router_vrf_interface. Set exactly one of interface_id and tunnel_id.",
						},
						"tunnel_id": {
							Type:             schema.TypeInt,
							Optional:         true,
							ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
							Description:      "The ID of a tunnel in this VRF, from netactuate_router_vrf_tunnel. Set exactly one of interface_id and tunnel_id.",
						},
						"area": {
							Type:             schema.TypeString,
							Required:         true,
							ValidateDiagFunc: validateOSPFAreaID,
							Description:      "The area for this interface, written as in an area block's area_id.",
						},
						"network_type": {
							Type:             schema.TypeString,
							Required:         true,
							ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice([]string{"broadcast", "non-broadcast", "point-to-multipoint", "point-to-point"}, false)),
							Description:      "The OSPF network type: broadcast, non-broadcast, point-to-multipoint or point-to-point.",
						},
						"cost": {
							Type:             schema.TypeInt,
							Optional:         true,
							Default:          10,
							ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(1, 65535)),
							Description:      "The OSPF cost, from 1 to 65535. Defaults to 10.",
						},
						"hello_interval": {
							Type:             schema.TypeInt,
							Optional:         true,
							Default:          10,
							ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(1, 65535)),
							Description:      "The hello interval in seconds, from 1 to 65535. Defaults to 10.",
						},
						"dead_interval": {
							Type:             schema.TypeInt,
							Optional:         true,
							Default:          40,
							ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(2, 65535)),
							Description:      "The dead interval in seconds, from 2 to 65535 and at least twice hello_interval. Defaults to 40.",
						},
						"passive": {
							Type:        schema.TypeBool,
							Optional:    true,
							Default:     false,
							Description: "Advertise the interface's networks without forming adjacencies on it. Defaults to false.",
						},
					},
				},
			},
		},
	}
}

func validateOSPFRouterID(v interface{}, p cty.Path) diag.Diagnostics {
	s, _ := v.(string)
	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.Is4() {
		return ospfValueError("Invalid ospf_router_id", fmt.Sprintf("%q is not an IPv4 address.", s), p)
	}
	return nil
}

// validateOSPFAreaID accepts an area ID in canonical form: a decimal from 0 to
// 4294967295 without leading zeros (sent as a JSON number), or a dotted quad
// (sent as a string).
func validateOSPFAreaID(v interface{}, p cty.Path) diag.Diagnostics {
	s, _ := v.(string)
	if n, err := strconv.ParseUint(s, 10, 32); err == nil && strconv.FormatUint(n, 10) == s {
		return nil
	}
	if addr, err := netip.ParseAddr(s); err == nil && addr.Is4() {
		return nil
	}
	return ospfValueError("Invalid OSPF area ID", fmt.Sprintf("%q is not an OSPF area ID: use a number from 0 to 4294967295 without leading zeros, or a dotted quad such as 0.0.0.0.", s), p)
}

func validateOSPFNetwork(v interface{}, p cty.Path) diag.Diagnostics {
	s, _ := v.(string)
	prefix, err := netip.ParsePrefix(s)
	if err != nil || !prefix.Addr().Is4() {
		return ospfValueError("Invalid OSPF network", fmt.Sprintf("%q is not an IPv4 network in CIDR notation.", s), p)
	}
	if prefix.Masked() != prefix {
		return ospfValueError("Invalid OSPF network", fmt.Sprintf("%q has host bits set; use the network address %s.", s, prefix.Masked()), p)
	}
	return nil
}

func ospfValueError(summary, detail string, p cty.Path) diag.Diagnostics {
	return diag.Diagnostics{diag.Diagnostic{
		Severity:      diag.Error,
		Summary:       summary,
		Detail:        detail,
		AttributePath: p,
	}}
}

// resourceRouterVRFOSPFCustomizeDiff checks the interface and area blocks and
// that dead_interval is at least twice hello_interval.
func resourceRouterVRFOSPFCustomizeDiff(_ context.Context, d *schema.ResourceDiff, _ interface{}) error {
	if d.Id() != "" && d.HasChanges("area", "interface") {
		if _, set := ospfRouterIDInConfig(d.GetRawConfig()); !set && !d.GetRawConfig().IsNull() {
			if err := d.SetNewComputed("ospf_router_id"); err != nil {
				return err
			}
		}
	}

	interfaces := d.Get("interface").([]interface{})

	for i := range interfaces {
		key := fmt.Sprintf("interface.%d.", i)

		if d.NewValueKnown(key+"interface_id") && d.NewValueKnown(key+"tunnel_id") {
			hasInterface := d.Get(key+"interface_id").(int) != 0
			hasTunnel := d.Get(key+"tunnel_id").(int) != 0
			if hasInterface == hasTunnel {
				return fmt.Errorf("interface %d: set exactly one of interface_id and tunnel_id", i)
			}
		}

		if d.NewValueKnown(key+"hello_interval") && d.NewValueKnown(key+"dead_interval") {
			hello := d.Get(key + "hello_interval").(int)
			dead := d.Get(key + "dead_interval").(int)
			if dead < 2*hello {
				return fmt.Errorf("interface %d: dead_interval (%d) must be at least twice hello_interval (%d)", i, dead, hello)
			}
		}
	}

	if len(interfaces) == 0 {
		return nil
	}
	for i := range d.Get("area").([]interface{}) {
		key := fmt.Sprintf("area.%d.networks", i)
		if len(d.Get(key).([]interface{})) > 0 {
			return fmt.Errorf("area %d: area networks and interface blocks can't be used together; use one or the other", i)
		}
	}

	return nil
}

func resourceRouterVRFOSPFCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return createRouterVRFOSPF(ctx, d, m, lockRouter)
}

// createRouterVRFOSPF is Create with the router lock as a parameter. It fails if
// the VRF already has OSPF.
func createRouterVRFOSPF(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	req := buildRouterVRFOSPFRequest(d)

	err := func() error {
		unlock := lock(routerID)
		defer unlock()

		existing, err := c.GetRouterVRFOSPF(routerID, vrfID)
		if err != nil {
			return err
		}
		if existing.Enabled {
			return fmt.Errorf("OSPF is already configured on router %d VRF %d; import it with terraform import <address> %d/%d instead of creating it", routerID, vrfID, routerID, vrfID)
		}

		if err := c.UpdateRouterVRFOSPF(routerID, vrfID, req); err != nil {
			return err
		}
		d.SetId(fmt.Sprintf("%d/%d", routerID, vrfID))
		return nil
	}()
	if err != nil {
		return diag.FromErr(err)
	}

	return resourceRouterVRFOSPFRead(ctx, d, m)
}

func resourceRouterVRFOSPFRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, err := parseRouterVRFOSPFImportID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	ospf, err := c.GetRouterVRFOSPF(routerID, vrfID)
	if err != nil {
		if gona.IsV3NotFound(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}

	if !ospf.Enabled {
		log.Printf("[WARN] OSPF is not configured on router %d VRF %d, removing it from state", routerID, vrfID)
		d.SetId("")
		return nil
	}

	var diags diag.Diagnostics

	setValue("router_id", routerID, d, &diags)
	setValue("vrf_id", vrfID, d, &diags)
	if ospf.OSPFRouterID != nil {
		setValue("ospf_router_id", *ospf.OSPFRouterID, d, &diags)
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
	setValue("area", areas, d, &diags)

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
	setValue("interface", interfaces, d, &diags)

	d.SetId(fmt.Sprintf("%d/%d", routerID, vrfID))

	return diags
}

func intOrZero(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

func resourceRouterVRFOSPFUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return updateRouterVRFOSPF(ctx, d, m, lockRouter)
}

// updateRouterVRFOSPF is Update with the router lock as a parameter.
func updateRouterVRFOSPF(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, err := parseRouterVRFOSPFImportID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	err = func() error {
		unlock := lock(routerID)
		defer unlock()
		return c.UpdateRouterVRFOSPF(routerID, vrfID, buildRouterVRFOSPFRequest(d))
	}()
	if err != nil {
		return diag.FromErr(err)
	}

	return resourceRouterVRFOSPFRead(ctx, d, m)
}

func resourceRouterVRFOSPFDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return deleteRouterVRFOSPF(ctx, d, m, lockRouter)
}

// deleteRouterVRFOSPF is Delete with the router lock as a parameter.
func deleteRouterVRFOSPF(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, err := parseRouterVRFOSPFImportID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	err = func() error {
		unlock := lock(routerID)
		defer unlock()
		return c.DeleteRouterVRFOSPF(routerID, vrfID)
	}()
	if err != nil && !gona.IsV3NotFound(err) {
		return diag.FromErr(err)
	}

	d.SetId("")
	return nil
}

// buildRouterVRFOSPFRequest builds the OSPF request from config.
func buildRouterVRFOSPFRequest(d *schema.ResourceData) gona.UpdateRouterVRFOSPFRequest {
	req := gona.UpdateRouterVRFOSPFRequest{Enabled: true}

	if v, set := ospfRouterIDInConfig(d.GetRawConfig()); set && v.IsKnown() {
		routerID := v.AsString()
		req.OSPFRouterID = &routerID
	}

	for _, a := range d.Get("area").([]interface{}) {
		area, _ := a.(map[string]interface{})
		item := gona.RouterVRFOSPFArea{
			AreaID:   gona.RouterVRFOSPFAreaID(area["area_id"].(string)),
			Networks: []gona.RouterVRFOSPFNetwork{},
		}
		networks, _ := area["networks"].([]interface{})
		for _, n := range networks {
			item.Networks = append(item.Networks, gona.RouterVRFOSPFNetwork{Network: gona.RouterVRFOSPFCIDR(n.(string))})
		}
		req.Areas = append(req.Areas, item)
	}

	req.Interfaces = []gona.RouterVRFOSPFInterface{}
	for _, p := range d.Get("interface").([]interface{}) {
		port, _ := p.(map[string]interface{})
		item := gona.RouterVRFOSPFInterface{
			Area:    gona.RouterVRFOSPFAreaID(port["area"].(string)),
			Type:    port["network_type"].(string),
			Cost:    port["cost"].(int),
			Hello:   port["hello_interval"].(int),
			Dead:    port["dead_interval"].(int),
			Passive: port["passive"].(bool),
		}
		if id := port["interface_id"].(int); id != 0 {
			item.InterfaceID = &id
		}
		if id := port["tunnel_id"].(int); id != 0 {
			item.TunnelID = &id
		}
		req.Interfaces = append(req.Interfaces, item)
	}

	return req
}

// ospfRouterIDInConfig returns ospf_router_id from the raw configuration and
// whether it is set there.
func ospfRouterIDInConfig(raw cty.Value) (cty.Value, bool) {
	if raw.IsNull() || !raw.IsKnown() || !raw.Type().HasAttribute("ospf_router_id") {
		return cty.NilVal, false
	}
	v := raw.GetAttr("ospf_router_id")
	return v, !v.IsNull()
}

func resourceRouterVRFOSPFImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	routerID, vrfID, err := parseRouterVRFOSPFImportID(d.Id())
	if err != nil {
		return nil, err
	}

	d.SetId(fmt.Sprintf("%d/%d", routerID, vrfID))
	d.Set("router_id", routerID)
	d.Set("vrf_id", vrfID)

	return []*schema.ResourceData{d}, nil
}

func parseRouterVRFOSPFImportID(id string) (int, int, error) {
	parts := strings.Split(id, "/")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid OSPF ID %q, expected \"routerId/vrfId\"", id)
	}

	routerID, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, fmt.Errorf("invalid router_id %q: %w", parts[0], err)
	}

	vrfID, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, fmt.Errorf("invalid vrf_id %q: %w", parts[1], err)
	}

	return routerID, vrfID, nil
}
