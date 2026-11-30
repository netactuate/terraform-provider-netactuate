package netactuate

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

func resourceAPIACL() *schema.Resource {
	return &schema.Resource{
		Description: "An entry on the account's API key allowlist. Entries added by the platform for a VPC " +
			"(allow_api_access) or an NKE add-on can be imported; changing an imported entry makes it yours, " +
			"so the platform no longer removes it with that resource. A range can be listed once per scope.",
		CreateContext: resourceAPIACLCreate,
		ReadContext:   resourceAPIACLRead,
		UpdateContext: resourceAPIACLUpdate,
		DeleteContext: resourceAPIACLDelete,
		Importer:      &schema.ResourceImporter{StateContext: resourceAPIACLImport},
		Schema: map[string]*schema.Schema{
			"cidr": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validateAPIACLCIDR,
				StateFunc:    func(v interface{}) string { return canonicalAPIACLCIDR(v.(string)) },
				Description:  "Address or range, such as 192.0.2.10 or 192.0.2.0/24. Stored as the network range, so 192.0.2.5/24 is 192.0.2.0/24.",
			},
			"description": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validation.StringIsNotEmpty,
				Description:  "Entry description.",
			},
			"sub_user_id": {
				Type:     schema.TypeInt,
				Optional: true,
				Computed: true,
				ForceNew: true,
				Description: "Team member the entry belongs to; 0 for the account. Defaults to the caller's own scope, " +
					"which is the account for the account owner. Changing it replaces the entry.",
			},
			"sub_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "Scope the entry is in; 0 for the account.",
			},
			"type": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "Entry type.",
			},
			"created_at": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "When the entry was created.",
			},
			"editable": {
				Type:        schema.TypeBool,
				Computed:    true,
				Description: "Whether the caller may change the entry.",
			},
			"resources": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Platform resources holding the entry; empty for entries added by hand.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"resource_type":  {Type: schema.TypeString, Computed: true, Description: "vpc or nke_cluster."},
						"resource_id":    {Type: schema.TypeInt, Computed: true, Description: "Resource ID."},
						"resource_label": {Type: schema.TypeString, Computed: true, Description: "Resource label."},
					},
				},
			},
		},
	}
}

func parseAPIACLCIDR(s string) (*net.IPNet, error) {
	addr, _, _ := strings.Cut(s, "/")
	if ip := net.ParseIP(addr); ip != nil && strings.Contains(addr, ":") &&
		(ip.To4() != nil || (ip[:12].Equal(net.IPv6zero[:12]) && !ip.Equal(net.IPv6zero) && !ip.Equal(net.IPv6loopback))) {
		return nil, fmt.Errorf("%q: write IPv4 addresses in IPv4 form", s)
	}
	if !strings.Contains(s, "/") {
		ip := net.ParseIP(s)
		if ip == nil {
			return nil, fmt.Errorf("%q is not an IP address or CIDR", s)
		}
		bits := 128
		if ip.To4() != nil {
			ip, bits = ip.To4(), 32
		}
		return &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}, nil
	}
	_, network, err := net.ParseCIDR(s)
	if err != nil {
		return nil, fmt.Errorf("%q is not an IP address or CIDR", s)
	}
	return network, nil
}

func canonicalAPIACLCIDR(s string) string {
	network, err := parseAPIACLCIDR(s)
	if err != nil {
		return s
	}
	return network.String()
}

func validateAPIACLCIDR(v interface{}, k string) ([]string, []error) {
	if _, err := parseAPIACLCIDR(v.(string)); err != nil {
		return nil, []error{fmt.Errorf("%s: %w", k, err)}
	}
	return nil, nil
}

func resourceAPIACLCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	req := gona.APIACLRequest{
		CIDR:        canonicalAPIACLCIDR(d.Get("cidr").(string)),
		Description: d.Get("description").(string),
	}
	req.SubUserID = configuredSubUserID(d)
	acl, err := c.CreateAPIACL(req)
	if err != nil {
		return diag.FromErr(err)
	}
	d.SetId(strconv.Itoa(acl.ID))
	var diags diag.Diagnostics
	setValue("sub_id", acl.SubID, d, &diags)
	if diags.HasError() {
		return diags
	}
	return resourceAPIACLRead(ctx, d, m)
}

func configuredSubUserID(d *schema.ResourceData) *int {
	v, ok := d.GetOkExists("sub_user_id")
	if !ok {
		return nil
	}
	n := v.(int)
	return &n
}

// findAPIACL returns the entry, or nil when it is gone.
func findAPIACL(c *gona.Client, id, subID int) (*gona.APIACL, error) {
	acl, err := c.GetAPIACL(id)
	if err == nil {
		return acl, nil
	}
	if !gona.IsNotFound(err) {
		return nil, err
	}
	acls, err := c.ListAPIACLs(&subID)
	if err != nil {
		return nil, err
	}
	for i := range acls {
		if acls[i].ID == id {
			return &acls[i], nil
		}
	}
	return nil, nil
}

func resourceAPIACLRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	id, err := strconv.Atoi(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	acl, err := findAPIACL(c, id, d.Get("sub_id").(int))
	if err != nil {
		return diag.FromErr(err)
	}
	if acl == nil {
		d.SetId("")
		return nil
	}

	resources := make([]map[string]interface{}, len(acl.Resources))
	for i, r := range acl.Resources {
		resources[i] = map[string]interface{}{
			"resource_type":  r.ResourceType,
			"resource_id":    r.ResourceID,
			"resource_label": r.ResourceLabel,
		}
	}

	var diags diag.Diagnostics
	setValue("cidr", canonicalAPIACLCIDR(fmt.Sprintf("%s/%d", acl.StartIP, acl.Bits)), d, &diags)
	setValue("description", acl.Description, d, &diags)
	setValue("sub_user_id", acl.SubID, d, &diags)
	setValue("sub_id", acl.SubID, d, &diags)
	setValue("type", acl.Type, d, &diags)
	setValue("created_at", acl.CreatedAt, d, &diags)
	setValue("editable", acl.Editable, d, &diags)
	setValue("resources", resources, d, &diags)
	return diags
}

func resourceAPIACLUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	id, err := strconv.Atoi(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	if _, err := c.UpdateAPIACL(id, canonicalAPIACLCIDR(d.Get("cidr").(string)), d.Get("description").(string)); err != nil {
		d.Partial(true)
		return diag.FromErr(err)
	}
	return resourceAPIACLRead(ctx, d, m)
}

func resourceAPIACLDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	id, err := strconv.Atoi(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	if err := c.DeleteAPIACL(id); err != nil {
		acl, findErr := findAPIACL(c, id, d.Get("sub_id").(int))
		if findErr != nil || acl != nil {
			return diag.FromErr(err)
		}
	}
	return nil
}

func resourceAPIACLImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	subID, id := 0, d.Id()
	if parts := strings.Split(d.Id(), "/"); len(parts) == 2 {
		n, err := strconv.Atoi(parts[0])
		if err != nil {
			return nil, fmt.Errorf("import ID %q: want <id> or <sub_user_id>/<id>", d.Id())
		}
		subID, id = n, parts[1]
	}
	if _, err := strconv.Atoi(id); err != nil {
		return nil, fmt.Errorf("import ID %q: want <id> or <sub_user_id>/<id>", d.Id())
	}
	d.SetId(id)
	if err := d.Set("sub_id", subID); err != nil {
		return nil, err
	}
	return []*schema.ResourceData{d}, nil
}
