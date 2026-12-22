package netactuate

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/customdiff"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

func resourceNKEDNSAddon() *schema.Resource {
	return &schema.Resource{
		CreateContext: resourceNKEDNSAddonCreate,
		ReadContext:   resourceNKEDNSAddonRead,
		UpdateContext: resourceNKEDNSAddonUpdate,
		DeleteContext: resourceNKEDNSAddonDelete,
		Timeouts:      &schema.ResourceTimeout{Create: schema.DefaultTimeout(10 * time.Minute), Update: schema.DefaultTimeout(10 * time.Minute), Delete: schema.DefaultTimeout(10 * time.Minute)},
		Importer: &schema.ResourceImporter{
			StateContext: resourceNKEDNSAddonImport,
		},
		CustomizeDiff: customdiff.All(
			func(ctx context.Context, d *schema.ResourceDiff, m interface{}) error {
				return validateNKEAddonPlan(ctx, d, m, nkeDNSAddonType)
			},
		),
		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Type:        schema.TypeInt,
				Required:    true,
				ForceNew:    true,
				Description: "The NKE cluster ID",
			},
			"zone": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "DNS zone to attach to the cluster",
			},
			"mode": {
				Type:             schema.TypeString,
				Optional:         true,
				Computed:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice([]string{"full-zone", "subzone"}, false)),
				Description:      "DNS addon mode",
			},
			"version": {
				Type:        schema.TypeString,
				Optional:    true,
				Computed:    true,
				Description: "Addon version",
			},
			"channel": {
				Type:        schema.TypeString,
				Optional:    true,
				Computed:    true,
				Description: "Addon channel",
			},
			"dns_zone_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "NKE DNS zone ID",
			},
			"state": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Addon state",
			},
			"display_name": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Addon display name",
			},
			"update_available": {
				Type:        schema.TypeBool,
				Computed:    true,
				Description: "Whether an addon update is available",
			},
			"installed_on": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Addon installation timestamp",
			},
		},
	}
}

func resourceNKEDNSAddonCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3
	clusterID := d.Get("cluster_id").(int)

	req := &gona.CreateNKEAddonRequest{
		AddonType: nkeDNSAddonType,
		Config: gona.NKEDNSAddonWriteConfig{
			Zone: d.Get("zone").(string),
			Mode: d.Get("mode").(string),
		},
	}
	if v, ok := d.GetOk("version"); ok {
		req.Version = v.(string)
	}
	if v, ok := d.GetOk("channel"); ok {
		req.Channel = v.(string)
	}

	ctx, cancel := context.WithTimeout(ctx, d.Timeout(schema.TimeoutCreate))
	defer cancel()
	if err := nkeCreateAddon(ctx, c, clusterID, req, d.Timeout(schema.TimeoutCreate)); err != nil {
		return diag.FromErr(err)
	}

	d.SetId(nkeAddonStateID(clusterID, nkeDNSAddonType))
	if err := nkeWaitDNSAddon(ctx, d, c, schema.TimeoutCreate); err != nil {
		return diag.FromErr(err)
	}
	return resourceNKEDNSAddonRead(ctx, d, m)
}

func resourceNKEDNSAddonRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	clusterID, addonType, err := parseNKEAddonStateID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	addon, err := c.GetClusterAddon(clusterID, addonType)
	if err != nil {
		if gona.IsV3NotFound(err) {
			log.Printf("[WARN] NKE cluster %d addon %s not found, removing from state", clusterID, addonType)
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}

	var diags diag.Diagnostics
	setValue("cluster_id", clusterID, d, &diags)
	setValue("version", addon.Version, d, &diags)
	setValue("channel", addon.Channel, d, &diags)
	setValue("state", addon.State, d, &diags)
	setValue("display_name", addon.DisplayName, d, &diags)
	setValue("update_available", addon.UpdateAvailable, d, &diags)
	setValue("installed_on", addon.Timestamps.InstalledOn, d, &diags)

	desiredZone := d.Get("zone").(string)
	var matched *gona.NKEDNSAddonZone
	for i := range addon.Config.Zones {
		if nkeDNSZoneEqual(addon.Config.Zones[i].Zone, desiredZone) {
			matched = &addon.Config.Zones[i]
			break
		}
	}
	if matched == nil && len(addon.Config.Zones) > 0 {
		matched = &addon.Config.Zones[0]
	}
	if matched == nil {
		matched = &gona.NKEDNSAddonZone{}
	}
	zone := matched.Zone
	if zone != "" && nkeDNSZoneEqual(zone, desiredZone) {
		zone = desiredZone
	}
	setValue("dns_zone_id", matched.DNSZoneID, d, &diags)
	setValue("zone", zone, d, &diags)
	setValue("mode", matched.Mode, d, &diags)
	return diags
}

func resourceNKEDNSAddonUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3
	clusterID := d.Get("cluster_id").(int)

	req := &gona.UpdateNKEAddonRequest{}
	if d.HasChange("zone") || d.HasChange("mode") {
		req.Config = gona.NKEDNSAddonWriteConfig{Zone: d.Get("zone").(string), Mode: d.Get("mode").(string)}
	}
	if d.HasChange("version") {
		req.Version = d.Get("version").(string)
	}
	if d.HasChange("channel") {
		req.Channel = d.Get("channel").(string)
	}

	if _, err := c.UpdateClusterAddon(clusterID, nkeDNSAddonType, req); err != nil {
		d.Partial(true)
		return diag.FromErr(err)
	}

	if err := nkeWaitDNSAddon(ctx, d, c, schema.TimeoutUpdate); err != nil {
		d.Partial(true)
		return diag.FromErr(err)
	}
	diags := resourceNKEDNSAddonRead(ctx, d, m)
	if diags.HasError() {
		d.Partial(true)
	}
	return diags
}

func resourceNKEDNSAddonDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3
	clusterID := d.Get("cluster_id").(int)

	if err := nkeDeleteAddon(ctx, d, c, clusterID, nkeDNSAddonType); err != nil {
		return diag.FromErr(err)
	}
	d.SetId("")
	return nil
}

func resourceNKEDNSAddonImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	clusterID, addonType, err := parseNKEAddonStateID(d.Id())
	if err != nil || addonType != nkeDNSAddonType {
		return nil, fmt.Errorf("invalid import ID %q, expected \"cluster_id/%s\"", d.Id(), nkeDNSAddonType)
	}

	d.SetId(nkeAddonStateID(clusterID, addonType))
	d.Set("cluster_id", clusterID)

	return []*schema.ResourceData{d}, nil
}

func nkeDNSZoneEqual(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

func nkeWaitDNSAddon(ctx context.Context, d *schema.ResourceData, c *gona.V3Client, timeout string) error {
	clusterID := d.Get("cluster_id").(int)
	zone, mode := d.Get("zone").(string), d.Get("mode").(string)
	return drop2Wait(ctx, d.Timeout(timeout), "NKE DNS addon", nkeAddonStateID(clusterID, nkeDNSAddonType), func() (bool, string, string, error) {
		addon, err := c.GetClusterAddon(clusterID, nkeDNSAddonType)
		if err != nil {
			return false, "", err.Error(), nil
		}
		for _, z := range addon.Config.Zones {
			if nkeDNSZoneEqual(z.Zone, zone) && (!inConfig(d, "mode") || z.Mode == mode) {
				return true, addon.State, addon.FailureReason, nil
			}
		}
		return false, addon.State, fmt.Sprintf("zone %q mode %q not yet reported: %s", zone, mode, addon.FailureReason), nil
	})
}
