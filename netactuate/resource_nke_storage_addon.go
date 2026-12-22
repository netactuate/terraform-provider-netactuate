package netactuate

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/customdiff"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

func resourceNKEStorageAddon() *schema.Resource {
	return &schema.Resource{
		CreateContext: resourceNKEStorageAddonCreate,
		ReadContext:   resourceNKEStorageAddonRead,
		UpdateContext: resourceNKEStorageAddonUpdate,
		DeleteContext: resourceNKEStorageAddonDelete,
		Importer: &schema.ResourceImporter{
			StateContext: resourceNKEStorageAddonImport,
		},
		CustomizeDiff: customdiff.All(
			func(ctx context.Context, d *schema.ResourceDiff, m interface{}) error {
				log.Printf("[WARN] netactuate_nke_storage_addon is EXPERIMENTAL and not " +
					"fully verified: block_namespace_id is known not to round trip. See " +
					"the resource documentation before relying on it.")
				return nil
			},
			func(ctx context.Context, d *schema.ResourceDiff, m interface{}) error {
				return validateNKEAddonPlan(ctx, d, m, nkeStorageAddonType)
			},
		),
		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(20 * time.Minute),
			Delete: schema.DefaultTimeout(20 * time.Minute),
		},
		Schema: map[string]*schema.Schema{
			"cluster_id": {
				Type:        schema.TypeInt,
				Required:    true,
				ForceNew:    true,
				Description: "The NKE cluster ID",
			},
			"block_namespace_id": {
				Type:        schema.TypeInt,
				Optional:    true,
				Computed:    true,
				ForceNew:    true,
				Description: "Existing storage block namespace ID to attach, or the one the API assigned",
			},
			"pool_label": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "Storage pool label",
			},
			"capacity": {
				Type:        schema.TypeInt,
				Computed:    true,
				Optional:    true,
				Description: "Storage capacity in GB",
			},
			"enable_auto_scaling": {
				Type:        schema.TypeBool,
				Optional:    true,
				Description: "Enable storage auto scaling",
			},
			"storage_class_name": {
				Type:        schema.TypeString,
				ForceNew:    true,
				Computed:    true,
				Optional:    true,
				Description: "Kubernetes storage class name. Changing it replaces the add-on; volumes in the old class are not moved.",
			},
			"make_default": {
				Type:        schema.TypeBool,
				Computed:    true,
				Optional:    true,
				Description: "Make this the default storage class",
			},
			"reclaim_policy": {
				Type:             schema.TypeString,
				Computed:         true,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice([]string{"Delete", "Retain"}, false)),
				Description:      "Kubernetes reclaim policy",
			},
			"storage_integration_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The id of the StorageClass binding the addon created",
			},
			"volume_snapshot_class_name": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The VolumeSnapshotClass name, if the addon reports one",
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

func resourceNKEStorageAddonCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3
	clusterID := d.Get("cluster_id").(int)

	req := &gona.CreateNKEAddonRequest{
		AddonType: nkeStorageAddonType,
		Config:    nkeStorageAddonWriteConfig(d),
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

	d.SetId(nkeAddonStateID(clusterID, nkeStorageAddonType))

	if err := drop2Wait(ctx, d.Timeout(schema.TimeoutCreate), "NKE storage addon", d.Id(), func() (bool, string, string, error) {
		addon, err := c.GetClusterAddon(clusterID, nkeStorageAddonType)
		if err != nil {
			return false, "", err.Error(), nil
		}
		return len(addon.Config.Integrations) > 0, addon.State, addon.FailureReason, nil
	}); err != nil {
		return diag.FromErr(err)
	}

	return resourceNKEStorageAddonRead(ctx, d, m)
}

func resourceNKEStorageAddonRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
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

	if len(addon.Config.Integrations) > 0 {
		in := addon.Config.Integrations[0]
		setValue("storage_integration_id", in.StorageIntegrationID, d, &diags)
		// A newly reported integration can temporarily omit its namespace ID.
		if in.BlockNamespaceID != 0 {
			setValue("block_namespace_id", in.BlockNamespaceID, d, &diags)
		} else {
			setValue("block_namespace_id", d.Get("block_namespace_id").(int), d, &diags)
		}
		if in.BlockNamespaceID != 0 && !d.Get("enable_auto_scaling").(bool) {
			if namespace, err := c.GetStorageBlockNamespace(in.BlockNamespaceID); err == nil && !namespace.Metadata.Capacity.AutoScaling {
				capacity := namespace.Metadata.Capacity.TotalGB
				if namespace.Metadata.Capacity.RequestedGB != nil {
					capacity = *namespace.Metadata.Capacity.RequestedGB
				}
				setValue("capacity", capacity, d, &diags)
			}
		}
		setValue("storage_class_name", in.StorageClassName, d, &diags)
		setValue("volume_snapshot_class_name", in.VolumeSnapshotClassName, d, &diags)
		setValue("make_default", in.IsDefaultClass, d, &diags)
		setValue("reclaim_policy", in.ReclaimPolicy, d, &diags)
	} else {
		setValue("block_namespace_id", d.Get("block_namespace_id").(int), d, &diags)
		setValue("storage_class_name", d.Get("storage_class_name").(string), d, &diags)
		setValue("make_default", d.Get("make_default").(bool), d, &diags)
		setValue("reclaim_policy", d.Get("reclaim_policy").(string), d, &diags)
	}

	setValue("pool_label", d.Get("pool_label").(string), d, &diags)
	setValue("enable_auto_scaling", d.Get("enable_auto_scaling").(bool), d, &diags)

	return diags
}

func resourceNKEStorageAddonUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3
	clusterID := d.Get("cluster_id").(int)

	req := &gona.UpdateNKEAddonRequest{}
	config := map[string]interface{}{}
	for key, apiKey := range map[string]string{"capacity": "capacity", "make_default": "makeDefault", "reclaim_policy": "reclaimPolicy", "pool_label": "poolLabel", "enable_auto_scaling": "enableAutoScaling"} {
		if d.HasChange(key) {
			config[apiKey] = d.Get(key)
		}
	}
	if len(config) > 0 {
		if name, ok := d.GetOk("storage_class_name"); ok {
			config["storageClassName"] = name
		}
		req.Config = config
	}
	if d.HasChange("version") {
		req.Version = d.Get("version").(string)
	}
	if d.HasChange("channel") {
		req.Channel = d.Get("channel").(string)
	}

	if _, err := c.UpdateClusterAddon(clusterID, nkeStorageAddonType, req); err != nil {
		d.Partial(true)
		return diag.FromErr(err)
	}

	diags := resourceNKEStorageAddonRead(ctx, d, m)
	if diags.HasError() {
		d.Partial(true)
	}
	return diags
}

func resourceNKEStorageAddonDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3
	clusterID := d.Get("cluster_id").(int)

	if err := nkeDeleteAddon(ctx, d, c, clusterID, nkeStorageAddonType); err != nil {
		return diag.FromErr(err)
	}
	d.SetId("")
	return nil
}

func resourceNKEStorageAddonImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	clusterID, addonType, err := parseNKEAddonStateID(d.Id())
	if err != nil || addonType != nkeStorageAddonType {
		return nil, fmt.Errorf("invalid import ID %q, expected \"cluster_id/%s\"", d.Id(), nkeStorageAddonType)
	}

	d.SetId(nkeAddonStateID(clusterID, addonType))
	d.Set("cluster_id", clusterID)

	return []*schema.ResourceData{d}, nil
}

func nkeStorageAddonWriteConfig(d *schema.ResourceData) gona.NKEStorageAddonWriteConfig {
	config := gona.NKEStorageAddonWriteConfig{}
	if v, ok := d.GetOk("block_namespace_id"); ok {
		config.BlockNamespaceID = v.(int)
	}
	if v, ok := d.GetOk("pool_label"); ok {
		config.PoolLabel = v.(string)
	}
	if v, ok := d.GetOk("capacity"); ok {
		config.Capacity = v.(int)
	}
	if inConfig(d, "enable_auto_scaling") {
		value := d.Get("enable_auto_scaling").(bool)
		config.EnableAutoScaling = &value
	}
	if v, ok := d.GetOk("storage_class_name"); ok {
		config.StorageClassName = v.(string)
	}
	if inConfig(d, "make_default") {
		value := d.Get("make_default").(bool)
		config.MakeDefault = &value
	}
	if v, ok := d.GetOk("reclaim_policy"); ok {
		config.ReclaimPolicy = v.(string)
	}
	return config
}
