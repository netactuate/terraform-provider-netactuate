package netactuate

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

func resourceIAMGrant() *schema.Resource {
	return &schema.Resource{
		Description: "Grants one permission directly to a team member, alongside whatever their roles give. Managing grants needs the account owner's API key, " +
			"or a team member's key with access.role.manage that can delegate the permission.",
		CreateContext: resourceIAMGrantCreate,
		ReadContext:   resourceIAMGrantRead,
		UpdateContext: resourceIAMGrantUpdate,
		DeleteContext: resourceIAMGrantDelete,
		CustomizeDiff: checkIAMExpiresAt,
		Importer:      &schema.ResourceImporter{StateContext: resourceIAMGrantImport},
		Schema: map[string]*schema.Schema{
			"member": {
				Type:             schema.TypeString,
				Required:         true,
				ForceNew:         true,
				DiffSuppressFunc: suppressIAMMemberDiff,
				Description:      "Team member: their email address or sub_id.",
			},
			"key": {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "Permission key, such as account.api-acl.manage.",
			},
			"scope": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validation.StringInSlice([]string{"own", "account"}, false),
				Description:  "Scope: own or account.",
			},
			"delegate": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     false,
				Description: "Whether the member may also hand the permission out to others.",
			},
			"expires_at": iamExpiresAtSchema("When the grant ends, in RFC 3339 form such as 2027-01-31T00:00:00Z. " +
				"Once it passes, the grant is gone and Terraform reports a past expires_at until it is changed or removed."),
			"sub_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "Team member's sub_id.",
			},
			"email": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Team member's email address.",
			},
		},
	}
}

func directIAMGrant(p *gona.IAMPrincipal, key string) (*gona.IAMEffectivePermission, *gona.IAMPermissionSource) {
	for i := range p.Permissions {
		perm := &p.Permissions[i]
		if perm.Key != key {
			continue
		}
		for j := range perm.Sources {
			if perm.Sources[j].Source == "direct" {
				return perm, &perm.Sources[j]
			}
		}
	}
	return nil, nil
}

func iamGrant(d *schema.ResourceData) []gona.IAMPermissionGrant {
	return []gona.IAMPermissionGrant{{
		PermissionKey: d.Get("key").(string),
		Scope:         iamPermissionScopes[d.Get("scope").(string)],
		Use:           true,
		Delegate:      d.Get("delegate").(bool),
		ExpiresAt:     iamExpiresAt(d),
	}}
}

func resourceIAMGrantCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	member, err := resolveIAMMember(c, d.Get("member").(string))
	if err != nil {
		return diag.FromErr(err)
	}
	key := d.Get("key").(string)
	principal, err := c.GetIAMPrincipal(member.SubID)
	if err != nil {
		return diag.FromErr(err)
	}
	if perm, _ := directIAMGrant(principal, key); perm != nil {
		return diag.Errorf("team member %d already holds %s as a direct grant; import it as %d/%s", member.SubID, key, member.SubID, key)
	}
	if err := c.GrantIAMPermissions(member.SubID, iamGrant(d)); err != nil {
		return diag.FromErr(err)
	}
	d.SetId(fmt.Sprintf("%d/%s", member.SubID, key))
	var diags diag.Diagnostics
	setValue("email", member.Email, d, &diags)
	if diags.HasError() {
		return diags
	}
	return resourceIAMGrantRead(ctx, d, m)
}

func resourceIAMGrantRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	sub, key, err := parseIAMPairID(d.Id(), "key")
	if err != nil {
		return diag.FromErr(err)
	}
	principal, err := c.GetIAMPrincipal(sub)
	if err != nil {
		if iamMemberGone(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}
	perm, source := directIAMGrant(principal, key)
	if perm == nil {
		d.SetId("")
		return nil
	}

	var diags diag.Diagnostics
	if d.Get("email").(string) == "" {
		if p, err := resolveIAMMember(c, fmt.Sprint(sub)); err == nil {
			setValue("email", p.Email, d, &diags)
		}
	}
	if d.Get("member").(string) == "" {
		setValue("member", fmt.Sprint(sub), d, &diags)
	}
	if d.Get("scope").(string) == "" {
		setValue("scope", iamScopeName(perm.Scope), d, &diags)
	}
	setValue("key", key, d, &diags)
	setValue("delegate", source.Delegate, d, &diags)
	setIAMExpiresAt(d, source.ExpiresAt, &diags)
	setValue("sub_id", sub, d, &diags)
	return diags
}

func resourceIAMGrantUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	sub, _, err := parseIAMPairID(d.Id(), "key")
	if err != nil {
		return diag.FromErr(err)
	}
	if err := c.GrantIAMPermissions(sub, iamGrant(d)); err != nil {
		d.Partial(true)
		return diag.FromErr(err)
	}
	return resourceIAMGrantRead(ctx, d, m)
}

func resourceIAMGrantDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	sub, key, err := parseIAMPairID(d.Id(), "key")
	if err != nil {
		return diag.FromErr(err)
	}
	if err := c.RevokeIAMPermissions(sub, []string{key}); err != nil && !iamMemberGone(err) {
		return diag.FromErr(err)
	}
	return nil
}

func resourceIAMGrantImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	if _, _, err := parseIAMPairID(d.Id(), "key"); err != nil {
		return nil, err
	}
	return []*schema.ResourceData{d}, nil
}
