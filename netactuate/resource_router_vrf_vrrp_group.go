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

// vrrpMaskedAuthentication is the authentication value for a password that is
// set but not known.
const vrrpMaskedAuthentication = "********"

var vrrpAuthenticationPattern = regexp.MustCompile(`^[\x21-\x7e]{1,8}$`)

func resourceRouterVRFVRRPGroup() *schema.Resource {
	return &schema.Resource{
		Description: "Beta. The cloud router family is in beta: behaviour and schema may change. " +
			"Manages a VRRP group on an interface in a cloud router VRF. " +
			"The routers sharing the virtual addresses need a shared layer 2 segment, such as the ethernet interface of a VLAN attachment; a router with no peer is always master. " +
			"Every change rewrites the whole group in one commit. " +
			"Set interface_id from netactuate_router_vrf_interface rather than as a literal ID, so that Terraform destroys the group before its interface.",
		CreateContext: resourceRouterVRFVRRPGroupCreate,
		ReadContext:   resourceRouterVRFVRRPGroupRead,
		UpdateContext: resourceRouterVRFVRRPGroupUpdate,
		DeleteContext: resourceRouterVRFVRRPGroupDelete,
		Importer: &schema.ResourceImporter{
			StateContext: resourceRouterVRFVRRPGroupImport,
		},
		CustomizeDiff: resourceRouterVRFVRRPGroupCustomizeDiff,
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
			"vrrp_group_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The ID of the VRRP group. The router names the group vrrp<vrrp_group_id>.",
			},
			"name": {
				Type:             schema.TypeString,
				Required:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringLenBetween(1, 64)),
				Description:      "The name of the group, 1 to 64 characters. NetActuate stores it; it isn't part of the router configuration.",
			},
			"interface_id": {
				Type:             schema.TypeInt,
				Required:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
				Description:      "The ID of the interface in this VRF that the group runs on, from netactuate_router_vrf_interface. Changing it moves the group in place.",
			},
			"vrid": {
				Type:             schema.TypeInt,
				Required:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(1, 255)),
				Description:      "The VRRP virtual router ID, 1 to 255. It must be unique on the interface and the same on every router in the group.",
			},
			"virtual_addresses": {
				Type:     schema.TypeSet,
				Required: true,
				MinItems: 1,
				Elem: &schema.Schema{
					Type:             schema.TypeString,
					ValidateDiagFunc: validateVRRPVirtualAddress,
				},
				Description: "The virtual addresses, each as address/prefix (for example 10.0.0.1/24). Each must be inside one of the interface's subnets, with a prefix at least as long as the subnet's. Addresses are compared by value, so another spelling of the same address (IPv6 letter case or zero compression) doesn't plan a change.",
			},
			"priority": {
				Type:             schema.TypeInt,
				Optional:         true,
				Default:          100,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(1, 254)),
				Description:      "The election priority, 1 to 254. The router with the highest priority becomes master. Defaults to 100.",
			},
			"preempt": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     true,
				Description: "Whether this router takes over as master from a router with a lower priority. Defaults to true.",
			},
			"advertise_interval_seconds": {
				Type:             schema.TypeInt,
				Optional:         true,
				Default:          1,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(1, 255)),
				Description:      "Seconds between VRRP advertisements, 1 to 255. Defaults to 1.",
			},
			"authentication": {
				Type:             schema.TypeString,
				Optional:         true,
				Sensitive:        true,
				ValidateDiagFunc: validateVRRPAuthentication,
				Description: "A plaintext VRRP password, 1 to 8 printable ASCII characters without spaces. VRRP sends it unencrypted in every advertisement. " +
					"It isn't returned, so Terraform keeps the configured value and detects only whether a password is set: one set outside Terraform, or found by an import, is held in state as `********` and is replaced or removed on the next apply. " +
					"Leaving it out removes the password.",
			},
		},
	}
}

// validateVRRPVirtualAddress accepts address/prefix with the host address
// kept (10.0.0.1/24), IPv4 or IPv6, without zones or IPv4-mapped IPv6.
func validateVRRPVirtualAddress(v interface{}, p cty.Path) diag.Diagnostics {
	s, _ := v.(string)
	prefix, err := netip.ParsePrefix(s)
	if err != nil || prefix.Addr().Is4In6() {
		return diag.Diagnostics{{
			Severity:      diag.Error,
			Summary:       "Invalid virtual address",
			Detail:        fmt.Sprintf("%q is not an IPv4 or IPv6 address with a prefix length, such as 10.0.0.1/24.", s),
			AttributePath: p,
		}}
	}
	return nil
}

func validateVRRPAuthentication(v interface{}, p cty.Path) diag.Diagnostics {
	s, _ := v.(string)
	detail := ""
	switch {
	case s == vrrpMaskedAuthentication:
		detail = "******** is how the API shows a set password and can't be used as one."
	case !vrrpAuthenticationPattern.MatchString(s):
		detail = "The password must be 1 to 8 printable ASCII characters without spaces."
	}
	if detail == "" {
		return nil
	}
	return diag.Diagnostics{{Severity: diag.Error, Summary: "Invalid VRRP authentication", Detail: detail, AttributePath: p}}
}

// sameVRRPAddress reports whether two address/prefix strings are the same
// address and prefix length.
func sameVRRPAddress(a, b string) bool {
	pa, errA := netip.ParsePrefix(a)
	pb, errB := netip.ParsePrefix(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return pa == pb
}

// resourceRouterVRFVRRPGroupCustomizeDiff refuses duplicate virtual addresses.
func resourceRouterVRFVRRPGroupCustomizeDiff(_ context.Context, d *schema.ResourceDiff, _ interface{}) error {
	if !d.NewValueKnown("virtual_addresses") {
		return nil
	}
	set, _ := d.Get("virtual_addresses").(*schema.Set)
	if set == nil {
		return nil
	}
	var seen []string
	for _, v := range set.List() {
		s, _ := v.(string)
		for _, prev := range seen {
			if sameVRRPAddress(s, prev) {
				return fmt.Errorf("virtual_addresses %q and %q are the same address", prev, s)
			}
		}
		seen = append(seen, s)
	}
	return nil
}

func buildRouterVRFVRRPGroupRequest(d *schema.ResourceData) gona.CreateRouterVRFVRRPGroupRequest {
	req := gona.CreateRouterVRFVRRPGroupRequest{
		Name:                     d.Get("name").(string),
		InterfaceID:              d.Get("interface_id").(int),
		VRID:                     d.Get("vrid").(int),
		Priority:                 d.Get("priority").(int),
		VirtualAddresses:         []string{},
		Preempt:                  d.Get("preempt").(bool),
		AdvertiseIntervalSeconds: d.Get("advertise_interval_seconds").(int),
	}
	if set, ok := d.Get("virtual_addresses").(*schema.Set); ok {
		for _, v := range set.List() {
			req.VirtualAddresses = append(req.VirtualAddresses, v.(string))
		}
	}
	if v, ok := d.GetOk("authentication"); ok {
		password := v.(string)
		req.Authentication = &password
	}
	return req
}

func resourceRouterVRFVRRPGroupCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return createRouterVRFVRRPGroup(ctx, d, m, lockRouter)
}

// createRouterVRFVRRPGroup is Create with the router lock as a parameter.
func createRouterVRFVRRPGroup(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	req := buildRouterVRFVRRPGroupRequest(d)

	err := func() error {
		unlock := lock(routerID)
		defer unlock()

		if err := refreshRouterVRFVRRPCache(c, routerID, vrfID); err != nil {
			return err
		}

		resp, err := c.CreateRouterVRFVRRPGroup(routerID, vrfID, req)
		if err != nil {
			return err
		}
		d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, resp.VRRPGroupID))
		return nil
	}()
	if err != nil {
		return diag.FromErr(err)
	}

	return resourceRouterVRFVRRPGroupRead(ctx, d, m)
}

// refreshRouterVRFVRRPCache lists the VRF's interfaces before a write.
func refreshRouterVRFVRRPCache(c *gona.V3Client, routerID, vrfID int) error {
	_, err := c.ListRouterVRFInterfaces(routerID, vrfID)
	return err
}

func resourceRouterVRFVRRPGroupRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, groupID, err := parseRouterVRFVRRPGroupID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	group, err := c.GetRouterVRFVRRPGroup(routerID, vrfID, groupID)
	if err != nil {
		if gona.IsV3NotFound(err) {
			log.Printf("[WARN] VRRP group %d not found on router %d VRF %d, removing it from state", groupID, routerID, vrfID)
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}

	var diags diag.Diagnostics

	setValue("router_id", routerID, d, &diags)
	setValue("vrf_id", vrfID, d, &diags)
	setValue("vrrp_group_id", groupID, d, &diags)
	if group.Name != nil {
		setValue("name", *group.Name, d, &diags)
	}
	setValue("interface_id", group.InterfaceID, d, &diags)
	setValue("vrid", group.VRID, d, &diags)
	setValue("priority", group.Priority, d, &diags)
	setValue("preempt", group.Preempt, d, &diags)
	setValue("advertise_interval_seconds", group.AdvertiseIntervalSeconds, d, &diags)
	setValue("virtual_addresses", vrrpAddressesPreservingSpelling(group.VirtualAddresses, d), d, &diags)

	switch {
	case group.Authentication == nil:
		setValue("authentication", "", d, &diags)
	case d.Get("authentication").(string) == "":
		setValue("authentication", vrrpMaskedAuthentication, d, &diags)
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, groupID))

	return diags
}

// vrrpAddressesPreservingSpelling returns the API's addresses, each written
// as state already spells it when that is the same address.
func vrrpAddressesPreservingSpelling(addresses []string, d *schema.ResourceData) []interface{} {
	var current []interface{}
	if set, ok := d.Get("virtual_addresses").(*schema.Set); ok {
		current = set.List()
	}
	result := make([]interface{}, 0, len(addresses))
	for _, address := range addresses {
		value := address
		for _, v := range current {
			if s, _ := v.(string); sameVRRPAddress(s, address) {
				value = s
				break
			}
		}
		result = append(result, value)
	}
	return result
}

func resourceRouterVRFVRRPGroupUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return updateRouterVRFVRRPGroup(ctx, d, m, lockRouter)
}

// updateRouterVRFVRRPGroup is Update with the router lock as a parameter.
func updateRouterVRFVRRPGroup(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, groupID, err := parseRouterVRFVRRPGroupID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	req := buildRouterVRFVRRPGroupRequest(d)

	err = func() error {
		unlock := lock(routerID)
		defer unlock()

		if err := refreshRouterVRFVRRPCache(c, routerID, vrfID); err != nil {
			return err
		}
		return c.UpdateRouterVRFVRRPGroup(routerID, vrfID, groupID, req)
	}()
	if err != nil {
		return diag.FromErr(err)
	}

	return resourceRouterVRFVRRPGroupRead(ctx, d, m)
}

func resourceRouterVRFVRRPGroupDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return deleteRouterVRFVRRPGroup(ctx, d, m, lockRouter)
}

// deleteRouterVRFVRRPGroup is Delete with the router lock as a parameter.
func deleteRouterVRFVRRPGroup(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, groupID, err := parseRouterVRFVRRPGroupID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	err = func() error {
		unlock := lock(routerID)
		defer unlock()

		if _, err := c.GetRouterVRFVRRPGroup(routerID, vrfID, groupID); err != nil {
			return err
		}
		return c.DeleteRouterVRFVRRPGroup(routerID, vrfID, groupID)
	}()
	if err != nil && !gona.IsV3NotFound(err) {
		return diag.FromErr(err)
	}
	if err != nil {
		log.Printf("[WARN] VRRP group %d not found on router %d VRF %d, treating it as deleted", groupID, routerID, vrfID)
	}

	d.SetId("")
	return nil
}

func resourceRouterVRFVRRPGroupImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	routerID, vrfID, groupID, err := parseRouterVRFVRRPGroupID(d.Id())
	if err != nil {
		return nil, err
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, groupID))
	d.Set("router_id", routerID)
	d.Set("vrf_id", vrfID)
	d.Set("vrrp_group_id", groupID)

	return []*schema.ResourceData{d}, nil
}

func parseRouterVRFVRRPGroupID(id string) (int, int, int, error) {
	parts := strings.Split(id, "/")
	if len(parts) != 3 {
		return 0, 0, 0, fmt.Errorf("invalid VRRP group ID %q, expected \"routerId/vrfId/vrrpGroupId\"", id)
	}

	routerID, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid router_id %q: %w", parts[0], err)
	}

	vrfID, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid vrf_id %q: %w", parts[1], err)
	}

	groupID, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid vrrp_group_id %q: %w", parts[2], err)
	}

	return routerID, vrfID, groupID, nil
}
