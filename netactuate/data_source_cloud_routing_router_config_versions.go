package netactuate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

// routerConfigVersionsNotes is appended to each config version data source's
// description.
const routerConfigVersionsNotes = " " +
	"A config version is stored after each configuration change made through the API, including a restore. " +
	"Only the customer configuration sections are exposed, with secret values masked as `********`. " +
	"Restoring a version is not available in Terraform; on a router managed by Terraform a restore causes drift, so change the Terraform configuration instead."

func dataSourceCloudRoutingRouterConfigVersions() *schema.Resource {
	return &schema.Resource{
		Description: "Beta. The cloud router family is in beta: behaviour and schema may change. Lists a cloud router's stored config versions, newest first, without their configuration. " +
			"Use limit and before to page through history." + routerConfigVersionsNotes,
		ReadContext: dataSourceCloudRoutingRouterConfigVersionsRead,
		Schema: map[string]*schema.Schema{
			"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"limit": {
				Type:             schema.TypeInt,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntBetween(1, 200)),
				Description:      "Maximum number of versions to return, 1 to 200. Defaults to 50.",
			},
			"before": {
				Type:             schema.TypeInt,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
				Description:      "Return only versions lower than this one, for paging back through history.",
			},
			"versions": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Stored config versions, newest first.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"version":    {Type: schema.TypeInt, Computed: true, Description: "Config version number."},
					"created_on": {Type: schema.TypeString, Computed: true, Description: "When the version was stored."},
					"summary":    {Type: schema.TypeString, Computed: true, Description: "What changed, for example \"Interface 4 created\"."},
				}},
			},
		},
	}
}

func dataSourceCloudRoutingRouterConfigVersionsRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	versions, err := m.(*ProviderClients).V3.ListRouterConfigVersions(routerID, d.Get("limit").(int), d.Get("before").(int))
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(versions))
	for i, version := range versions {
		out[i] = map[string]interface{}{
			"version":    version.Version,
			"created_on": version.CreatedOn,
			"summary":    version.Summary,
		}
	}
	var diags diag.Diagnostics
	setValue("versions", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-config-versions", routerID))
	return diags
}

func dataSourceCloudRoutingRouterConfigVersion() *schema.Resource {
	return &schema.Resource{
		Description: "Beta. The cloud router family is in beta: behaviour and schema may change. Reads one stored config version of a cloud router and its changes " +
			"against the previous stored version, or against another version. A version that isn't stored is an error." + routerConfigVersionsNotes,
		ReadContext: dataSourceCloudRoutingRouterConfigVersionRead,
		Schema: map[string]*schema.Schema{
			"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"version": {
				Type:             schema.TypeInt,
				Required:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
				Description:      "Config version number.",
			},
			"against": {
				Type:             schema.TypeInt,
				Optional:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
				Description:      "Version to compare with in `changes_json`. Defaults to the previous stored version. A version that isn't stored is an error.",
			},
			"created_on":   {Type: schema.TypeString, Computed: true, Description: "When the version was stored."},
			"summary":      {Type: schema.TypeString, Computed: true, Description: "What changed, for example \"Interface 4 created\"."},
			"config_json":  rawJSONDataSourceSchema("The customer sections of the stored VyOS configuration as compact JSON. Other sections are dropped and secret-looking values are masked as `********`."),
			"changes_json": rawJSONDataSourceSchema("Changes from the compared version to this one as a compact JSON list of {op, path, value}: op is set or delete, path is the VyOS path, and value is the leaf as VyOS stores it. Only changes in the customer sections are kept, with secret-looking values masked as `********`. null when against is unset and no earlier version is stored."),
		},
	}
}

func dataSourceCloudRoutingRouterConfigVersionRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3
	routerID := d.Get("router_id").(int)
	versionNumber := d.Get("version").(int)
	against := d.Get("against").(int)

	version, err := c.GetRouterConfigVersion(routerID, versionNumber)
	if err != nil {
		return diag.FromErr(err)
	}
	config, err := filterRouterConfigJSON(version.Config)
	if err != nil {
		return diag.FromErr(err)
	}

	changes := "null"
	diff, err := c.GetRouterConfigVersionDiff(routerID, versionNumber, against)
	switch {
	case err == nil:
		changes, err = flattenRouterConfigChanges(diff)
		if err != nil {
			return diag.FromErr(err)
		}
	case against == 0 && gona.IsV3NotFound(err):
		// No earlier version to compare with.
	default:
		return diag.FromErr(err)
	}

	var diags diag.Diagnostics
	setValue("created_on", version.CreatedOn, d, &diags)
	setValue("summary", version.Summary, d, &diags)
	setValue("config_json", config, d, &diags)
	setValue("changes_json", changes, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-config-version-%d", routerID, versionNumber))
	return diags
}

// routerConfigCustomerRoots and routerConfigCustomerServices are the VyOS
// sections kept in state.
var routerConfigCustomerRoots = map[string]bool{
	"interfaces": true, "protocols": true, "vrf": true, "nat": true, "firewall": true,
	"policy": true, "vpn": true, "high-availability": true,
}

var routerConfigCustomerServices = map[string]bool{"dhcp-server": true, "ntp": true}

const routerConfigMask = "********"

// routerConfigPathAllowed reports whether a VyOS path lies in a customer
// section.
func routerConfigPathAllowed(path []string) bool {
	if len(path) == 0 {
		return false
	}
	if path[0] == "service" {
		return len(path) > 1 && routerConfigCustomerServices[path[1]]
	}
	return routerConfigCustomerRoots[path[0]]
}

// routerConfigSecretPart reports whether a path part looks like it names a
// secret.
func routerConfigSecretPart(part string) bool {
	lower := strings.ToLower(part)
	for _, word := range []string{"key", "secret", "password", "psk", "private", "passphrase", "cak", "authentication"} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

// maskRouterConfigValue replaces every scalar leaf under a secret-looking path
// with the mask. secret says whether the path so far already looks secret.
func maskRouterConfigValue(value interface{}, secret bool) interface{} {
	switch v := value.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(v))
		for key, child := range v {
			out[key] = maskRouterConfigValue(child, secret || routerConfigSecretPart(key))
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(v))
		for i, child := range v {
			out[i] = maskRouterConfigValue(child, secret)
		}
		return out
	case nil:
		return nil
	default:
		if secret {
			return routerConfigMask
		}
		return v
	}
}

// filterRouterConfigJSON keeps only the customer sections of a stored VyOS
// tree and masks secret-looking leaves in them, as compact JSON.
func filterRouterConfigJSON(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "null", nil
	}
	var tree interface{}
	if err := json.Unmarshal(raw, &tree); err != nil {
		return "", err
	}
	root, ok := tree.(map[string]interface{})
	if !ok {
		return "null", nil
	}
	kept := map[string]interface{}{}
	for key, child := range root {
		if routerConfigCustomerRoots[key] {
			kept[key] = maskRouterConfigValue(child, routerConfigSecretPart(key))
		}
	}
	if services, ok := root["service"].(map[string]interface{}); ok {
		keptServices := map[string]interface{}{}
		for key, child := range services {
			if routerConfigCustomerServices[key] {
				keptServices[key] = maskRouterConfigValue(child, routerConfigSecretPart(key))
			}
		}
		if len(keptServices) > 0 {
			kept["service"] = keptServices
		}
	}
	out, err := json.Marshal(kept)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// flattenRouterConfigChanges keeps only changes in customer sections and masks
// their values like filterRouterConfigJSON, as a compact JSON list.
func flattenRouterConfigChanges(changes []gona.RouterConfigChange) (string, error) {
	kept := make([]gona.RouterConfigChange, 0, len(changes))
	for _, change := range changes {
		if !routerConfigPathAllowed(change.Path) {
			continue
		}
		secret := false
		for _, part := range change.Path {
			if routerConfigSecretPart(part) {
				secret = true
			}
		}
		if len(change.Value) > 0 {
			var value interface{}
			if err := json.Unmarshal(change.Value, &value); err != nil {
				return "", err
			}
			masked, err := json.Marshal(maskRouterConfigValue(value, secret))
			if err != nil {
				return "", err
			}
			change.Value = masked
		}
		kept = append(kept, change)
	}
	out, err := json.Marshal(kept)
	if err != nil {
		return "", err
	}
	return string(out), nil
}
