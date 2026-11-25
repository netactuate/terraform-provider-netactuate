package netactuate

import (
	"context"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func dataSourceIAMTeamMembers() *schema.Resource {
	return &schema.Resource{
		Description: "The account's team members, with their sub_id and the roles they hold.",
		ReadContext: dataSourceIAMTeamMembersRead,
		Schema: map[string]*schema.Schema{
			"members": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Team members.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"sub_id":     {Type: schema.TypeInt, Computed: true, Description: "Team member ID, the sub_user_id used elsewhere."},
						"email":      {Type: schema.TypeString, Computed: true, Description: "Email address."},
						"first_name": {Type: schema.TypeString, Computed: true, Description: "First name."},
						"last_name":  {Type: schema.TypeString, Computed: true, Description: "Last name."},
						"roles": {
							Type:        schema.TypeList,
							Computed:    true,
							Elem:        &schema.Schema{Type: schema.TypeString},
							Description: "Slugs of the roles the member holds.",
						},
					},
				},
			},
		},
	}
}

func dataSourceIAMTeamMembersRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	principals, err := c.ListIAMPrincipals()
	if err != nil {
		return diag.FromErr(err)
	}
	members := make([]map[string]interface{}, len(principals))
	for i, p := range principals {
		roles := make([]string, len(p.Roles))
		for j, r := range p.Roles {
			roles[j] = r.Slug
		}
		members[i] = map[string]interface{}{
			"sub_id":     p.SubID,
			"email":      p.Email,
			"first_name": p.FirstName,
			"last_name":  p.LastName,
			"roles":      roles,
		}
	}
	var diags diag.Diagnostics
	setValue("members", members, d, &diags)
	d.SetId("iam-team-members")
	return diags
}
