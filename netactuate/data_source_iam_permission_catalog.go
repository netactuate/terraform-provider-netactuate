package netactuate

import (
	"context"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func dataSourceIAMPermissionCatalog() *schema.Resource {
	return &schema.Resource{
		Description: "Every IAM permission key, with the scopes it can be granted at, and the baseline keys every principal holds.",
		ReadContext: dataSourceIAMPermissionCatalogRead,
		Schema: map[string]*schema.Schema{
			"permissions": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Permission keys, sorted by key.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"key":         {Type: schema.TypeString, Computed: true, Description: "Permission key."},
						"label":       {Type: schema.TypeString, Computed: true, Description: "Label."},
						"description": {Type: schema.TypeString, Computed: true, Description: "Description."},
						"group":       {Type: schema.TypeString, Computed: true, Description: "Group."},
						"risk":        {Type: schema.TypeString, Computed: true, Description: "Risk: low, medium or high."},
						"scopes": {
							Type:        schema.TypeList,
							Computed:    true,
							Elem:        &schema.Schema{Type: schema.TypeString},
							Description: "Scopes it can be granted at: own, account.",
						},
						"owner_only": {Type: schema.TypeBool, Computed: true, Description: "Held only by the account owner; cannot be granted."},
						"blessed":    {Type: schema.TypeBool, Computed: true, Description: "Whether the key can be granted."},
						"baseline":   {Type: schema.TypeBool, Computed: true, Description: "Held by every principal."},
					},
				},
			},
			"baseline": {
				Type:        schema.TypeList,
				Computed:    true,
				Elem:        &schema.Schema{Type: schema.TypeString},
				Description: "Keys every principal holds.",
			},
		},
	}
}

func dataSourceIAMPermissionCatalogRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	baseline, catalog, err := iamBaselineKeys(c)
	if err != nil {
		return diag.FromErr(err)
	}
	permissions := make([]map[string]interface{}, len(catalog.Permissions))
	for i, p := range catalog.Permissions {
		permissions[i] = map[string]interface{}{
			"key":         p.Key,
			"label":       p.Label,
			"description": p.Description,
			"group":       p.Group,
			"risk":        p.Risk,
			"scopes":      p.Scopes,
			"owner_only":  p.OwnerOnly,
			"blessed":     p.Blessed,
			"baseline":    baseline[p.Key],
		}
	}
	var diags diag.Diagnostics
	setValue("permissions", permissions, d, &diags)
	setValue("baseline", catalog.Baseline, d, &diags)
	d.SetId("iam-permission-catalog")
	return diags
}
