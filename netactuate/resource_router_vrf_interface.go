package netactuate

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

func resourceRouterVRFInterface() *schema.Resource {
	return &schema.Resource{
		Description:   "Beta. The cloud router family is in beta: behaviour and schema may change. Manages an interface in a cloud router VRF. Its delete waits for the BGP neighbours, static routes and NAT rules that use it to be destroyed, and fails naming any that remain. Give those `depends_on` to it so Terraform deletes them first. An ethernet interface needs a hardware id issued by NetActuate support.",
		CreateContext: resourceRouterVRFInterfaceCreate,
		ReadContext:   resourceRouterVRFInterfaceRead,
		UpdateContext: resourceRouterVRFInterfaceUpdate,
		DeleteContext: resourceRouterVRFInterfaceDelete,
		Importer: &schema.ResourceImporter{
			StateContext: resourceRouterVRFInterfaceImport,
		},
		Schema: map[string]*schema.Schema{
			"force_destroy": {
				Type:        schema.TypeBool,
				Optional:    true,
				Description: "Delete the BGP neighbours, static routes and NAT rules that use this interface along with it, instead of waiting for them to be destroyed. Use it for ones made outside this configuration; any this configuration manages are recreated on the next apply.",
			},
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
			"interface_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The ID of the interface.",
			},
			"type": {
				ForceNew: true,
				Type:     schema.TypeString,
				Required: true,
				ValidateFunc: validation.StringInSlice([]string{
					"dummy",
					"loopback",
					"wireguard",
					"ethernet",
				}, false),
				Description: "The type of interface. Valid values: dummy, loopback, wireguard, ethernet. Changing it replaces the interface.",
			},
			"name": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The name of the interface.",
			},
			"description": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "A description for the interface.",
			},
			"ipv4_cidr": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "An IPv4 address to apply to the interface in CIDR notation (e.g., 192.0.2.1/24).",
			},
			"ipv6_cidr": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "An IPv6 address to apply to the interface in CIDR notation.",
			},
			"ethernet_hardware_id": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "When creating a new ethernet interface, you must provide the Hardware ID NetActuate support provided you.",
			},
			"wireguard_port": {
				Type:         schema.TypeInt,
				Optional:     true,
				ValidateFunc: validation.IntBetween(1, 65535),
				Description:  "The port to use if this is a wireguard interface. Must be between 1 and 65535.",
			},
			"wireguard_public_key": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The WireGuard public key of this interface (router-generated). Use this as the peer public key when configuring the remote end of the tunnel.",
			},
		},
	}
}

func resourceRouterVRFInterfaceCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	interfaceType := d.Get("type").(string)
	name := d.Get("name").(string)
	description := d.Get("description").(string)
	ethernetHardwareID := d.Get("ethernet_hardware_id").(string)

	unlock := lockRouter(routerID)
	defer unlock()

	createRequest := gona.CreateRouterVRFInterfaceRequest{
		Type:        interfaceType,
		Name:        name,
		Description: &description,
	}

	// Only an ethernet interface carries a hardware id. A non-nil pointer to an empty string is
	// not dropped by omitempty, so assigning it unconditionally put "ethernetHardwareId": "" on
	// every dummy, loopback and wireguard create, and the platform rejected the set.
	if ethernetHardwareID != "" {
		createRequest.EthernetHardwareID = &ethernetHardwareID
	}

	if v, ok := d.GetOk("ipv4_cidr"); ok {
		ipv4 := v.(string)
		createRequest.IPv4CIDR = &ipv4
	}

	if v, ok := d.GetOk("ipv6_cidr"); ok {
		ipv6 := v.(string)
		createRequest.IPv6CIDR = &ipv6
	}

	if v, ok := d.GetOk("wireguard_port"); ok {
		port := v.(int)
		createRequest.WireguardPort = &port
	}

	interfaceVRF, err := c.CreateRouterVRFInterface(routerID, vrfID, createRequest)
	if err != nil {
		return diag.FromErr(err)
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, interfaceVRF.InterfaceID))

	return resourceRouterVRFInterfaceRead(ctx, d, m)
}

func resourceRouterVRFInterfaceRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, interfaceID, err := parseRouterVRFInterfaceResourceID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	interfaceVRF, err := c.GetRouterVRFInterface(routerID, vrfID, interfaceID)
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
	setValue("interface_id", interfaceVRF.InterfaceID, d, &diags)
	setValue("type", interfaceVRF.Type, d, &diags)
	setValue("name", interfaceVRF.Name, d, &diags)
	setValue("description", interfaceVRF.Description, d, &diags)
	setValue("ipv4_cidr", interfaceVRF.IPv4CIDR, d, &diags)
	setValue("ipv6_cidr", interfaceVRF.IPv6CIDR, d, &diags)
	setValue("ethernet_hardware_id", interfaceVRF.EthernetHardwareID, d, &diags)
	if interfaceVRF.WireguardPort != nil {
		setValue("wireguard_port", *interfaceVRF.WireguardPort, d, &diags)
	}
	if interfaceVRF.PublicKey != nil {
		setValue("wireguard_public_key", *interfaceVRF.PublicKey, d, &diags)
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, interfaceVRF.InterfaceID))

	return diags
}

func resourceRouterVRFInterfaceUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	if !d.HasChangeExcept("force_destroy") {
		return nil
	}

	routerID, vrfID, interfaceID, err := parseRouterVRFInterfaceResourceID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	unlock := lockRouter(routerID)
	defer unlock()

	interfaceType := d.Get("type").(string)
	name := d.Get("name").(string)
	description := d.Get("description").(string)
	ethernetHardwareID := d.Get("ethernet_hardware_id").(string)

	updateRequest := gona.UpdateRouterVRFInterfaceRequest{
		Type:        interfaceType,
		Name:        name,
		Description: &description,
	}

	if ethernetHardwareID != "" {
		updateRequest.EthernetHardwareID = &ethernetHardwareID
	}

	if v, ok := d.GetOk("ipv4_cidr"); ok {
		ipv4 := v.(string)
		updateRequest.IPv4CIDR = &ipv4
	}

	if v, ok := d.GetOk("ipv6_cidr"); ok {
		ipv6 := v.(string)
		updateRequest.IPv6CIDR = &ipv6
	}

	if v, ok := d.GetOk("wireguard_port"); ok {
		port := v.(int)
		updateRequest.WireguardPort = &port
	}

	_, err = c.UpdateRouterVRFInterface(routerID, vrfID, interfaceID, updateRequest)
	if err != nil {
		return diag.FromErr(err)
	}

	return resourceRouterVRFInterfaceRead(ctx, d, m)
}

func resourceRouterVRFInterfaceDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, interfaceID, err := parseRouterVRFInterfaceResourceID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	force := d.Get("force_destroy").(bool)
	err = deleteRouterLink(ctx, routerLinkDelete{
		routerID: routerID,
		what:     fmt.Sprintf("interface %d on router %d VRF %d", interfaceID, routerID, vrfID),
		impact: func() (*gona.RouterLinkDeleteImpact, error) {
			return c.GetRouterVRFInterfaceDeleteImpact(routerID, vrfID, interfaceID)
		},
		del: func() error {
			if force {
				return c.DeleteRouterVRFInterfaceCascade(routerID, vrfID, interfaceID)
			}
			return c.DeleteRouterVRFInterface(routerID, vrfID, interfaceID)
		},
		force: force,
	}, lockRouter, time.Now().Add(d.Timeout(schema.TimeoutDelete)))
	return diag.FromErr(err)
}

func resourceRouterVRFInterfaceImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	routerID, vrfID, interfaceID, err := parseRouterVRFInterfaceResourceID(d.Id())
	if err != nil {
		return nil, fmt.Errorf("invalid import ID %q", d.Id())
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, interfaceID))
	d.Set("router_id", routerID)
	d.Set("vrf_id", vrfID)
	d.Set("interface_id", interfaceID)

	return []*schema.ResourceData{d}, nil
}

func parseRouterVRFInterfaceResourceID(id string) (int, int, int, error) {
	parts := strings.SplitN(id, "/", 3)
	if len(parts) != 3 {
		return 0, 0, 0, fmt.Errorf("invalid interface ID %q, expected \"routerId/vrfId/interfaceId\"", id)
	}

	routerID, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid router_id %q: %w", parts[0], err)
	}

	vrfID, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid vrf_id %q: %w", parts[1], err)
	}

	interfaceID, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid interface_id %q: %w", parts[2], err)
	}

	return routerID, vrfID, interfaceID, nil
}
