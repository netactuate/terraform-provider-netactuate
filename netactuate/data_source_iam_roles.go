package netactuate

import (
	"context"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func dataSourceIAMRoles() *schema.Resource {
	return &schema.Resource{
		Description: "Lists the roles that can be granted to API tokens and federated identities",
		ReadContext: dataSourceIAMRolesRead,
		Schema: map[string]*schema.Schema{
			"roles": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Roles",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"id": {
							Type:        schema.TypeInt,
							Computed:    true,
							Description: "Role ID",
						},
						"slug": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "Role slug, such as viewer",
						},
						"name": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "Role name",
						},
						"description": {
							Type:        schema.TypeString,
							Computed:    true,
							Description: "Role description",
						},
						"is_system": {
							Type:        schema.TypeBool,
							Computed:    true,
							Description: "Whether it is a built-in role",
						},
						"assignable": {
							Type:        schema.TypeBool,
							Computed:    true,
							Description: "Whether it can be granted",
						},
					},
				},
			},
		},
	}
}

func dataSourceIAMRolesRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2

	roles, err := c.ListIAMRoles()
	if err != nil {
		return diag.FromErr(err)
	}

	var diags diag.Diagnostics

	roleList := make([]map[string]interface{}, 0, len(roles))
	for _, r := range roles {
		roleList = append(roleList, map[string]interface{}{
			"id":          r.ID,
			"slug":        r.Slug,
			"name":        r.Name,
			"description": r.Description,
			"is_system":   r.IsSystem,
			"assignable":  r.Assignable,
		})
	}

	setValue("roles", roleList, d, &diags)
	d.SetId("iam-roles")

	return diags
}
