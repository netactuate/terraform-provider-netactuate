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

func resourceIAMRoleAssignment() *schema.Resource {
	return &schema.Resource{
		Description: "Gives a team member a role. A member's first role assignment replaces the roles they were given " +
			"when invited, and destroying the assignment does not restore them. Assignments made in the portal, a re-invite, or removing the member also change assignments. " +
			"Managing assignments needs the account owner's API key, or a team member's key with access.role.manage.",
		CreateContext: resourceIAMRoleAssignmentCreate,
		ReadContext:   resourceIAMRoleAssignmentRead,
		UpdateContext: resourceIAMRoleAssignmentUpdate,
		DeleteContext: resourceIAMRoleAssignmentDelete,
		CustomizeDiff: checkIAMExpiresAt,
		Importer:      &schema.ResourceImporter{StateContext: resourceIAMRoleAssignmentImport},
		Schema: map[string]*schema.Schema{
			"member": {
				Type:             schema.TypeString,
				Required:         true,
				ForceNew:         true,
				DiffSuppressFunc: suppressIAMMemberDiff,
				Description:      "Team member: their email address or sub_id.",
			},
			"role": {
				Type:             schema.TypeString,
				Required:         true,
				ForceNew:         true,
				DiffSuppressFunc: suppressIAMRoleRefDiff,
				Description:      "Role: its slug, such as viewer, or its ID.",
			},
			"expires_at": iamExpiresAtSchema("When the assignment ends, in RFC 3339 form such as 2027-01-31T00:00:00Z. " +
				"Once it passes, the assignment is gone and Terraform reports a past expires_at until it is changed or removed."),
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
			"role_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "Role ID.",
			},
			"role_slug": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Role slug.",
			},
		},
	}
}

func iamMemberGone(err error) bool {
	return gona.IsNotFound(err) || strings.Contains(err.Error(), "Not a team member of this account")
}

func suppressIAMMemberDiff(k, old, new string, d *schema.ResourceData) bool {
	if old == new || d.Id() == "" {
		return old == new
	}
	if sub := d.Get("sub_id").(int); sub != 0 && new == strconv.Itoa(sub) {
		return true
	}
	email := d.Get("email").(string)
	return email != "" && strings.EqualFold(new, email)
}

func suppressIAMRoleRefDiff(k, old, new string, d *schema.ResourceData) bool {
	if old == new || d.Id() == "" {
		return old == new
	}
	if id := d.Get("role_id").(int); id != 0 && new == strconv.Itoa(id) {
		return true
	}
	return new == d.Get("role_slug").(string)
}

func resolveIAMMember(c *gona.Client, member string) (*gona.IAMPrincipal, error) {
	principals, err := c.ListIAMPrincipals()
	if err != nil {
		return nil, err
	}
	sub, numErr := strconv.Atoi(member)
	for i := range principals {
		p := &principals[i]
		if (numErr == nil && p.SubID == sub) || (numErr != nil && strings.EqualFold(p.Email, member)) {
			return p, nil
		}
	}
	return nil, fmt.Errorf("no team member %q on this account; see the netactuate_iam_team_members data source", member)
}

func resolveIAMRole(c *gona.Client, ref string) (*gona.IAMRole, error) {
	roles, err := c.ListIAMRoles()
	if err != nil {
		return nil, err
	}
	id, numErr := strconv.Atoi(ref)
	var found []gona.IAMRole
	for _, r := range roles {
		if (numErr == nil && r.ID == id) || (numErr != nil && r.Slug == ref) {
			found = append(found, r)
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no role %q; see the netactuate_iam_roles data source", ref)
	case 1:
		return &found[0], nil
	}
	return nil, fmt.Errorf("role slug %q matches more than one role; use the role ID", ref)
}

func parseIAMPairID(id, what string) (int, string, error) {
	parts := strings.SplitN(id, "/", 2)
	if len(parts) != 2 || parts[1] == "" {
		return 0, "", fmt.Errorf("ID %q: want <sub_id>/<%s>", id, what)
	}
	sub, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, "", fmt.Errorf("ID %q: want <sub_id>/<%s>", id, what)
	}
	return sub, parts[1], nil
}

func resourceIAMRoleAssignmentCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	member, err := resolveIAMMember(c, d.Get("member").(string))
	if err != nil {
		return diag.FromErr(err)
	}
	role, err := resolveIAMRole(c, d.Get("role").(string))
	if err != nil {
		return diag.FromErr(err)
	}
	principal, err := c.GetIAMPrincipal(member.SubID)
	if err != nil {
		return diag.FromErr(err)
	}
	for _, r := range principal.Roles {
		if r.ID == role.ID {
			return diag.Errorf("team member %d already holds role %s; import it as %d/%d", member.SubID, role.Slug, member.SubID, role.ID)
		}
	}
	if err := c.AssignIAMRole(member.SubID, role.ID, iamExpiresAt(d)); err != nil {
		return diag.FromErr(err)
	}
	d.SetId(fmt.Sprintf("%d/%d", member.SubID, role.ID))
	var diags diag.Diagnostics
	setValue("email", member.Email, d, &diags)
	if diags.HasError() {
		return diags
	}
	return resourceIAMRoleAssignmentRead(ctx, d, m)
}

func resourceIAMRoleAssignmentRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	sub, ref, err := parseIAMPairID(d.Id(), "role_id")
	if err != nil {
		return diag.FromErr(err)
	}
	roleID, err := strconv.Atoi(ref)
	if err != nil {
		return diag.Errorf("ID %q: want <sub_id>/<role_id>", d.Id())
	}
	principal, err := c.GetIAMPrincipal(sub)
	if err != nil {
		if iamMemberGone(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}
	var held *gona.IAMRoleAssignment
	for i := range principal.Roles {
		if principal.Roles[i].ID == roleID {
			held = &principal.Roles[i]
		}
	}
	if held == nil {
		d.SetId("")
		return nil
	}

	var diags diag.Diagnostics
	if d.Get("email").(string) == "" {
		if p, err := resolveIAMMember(c, strconv.Itoa(sub)); err == nil {
			setValue("email", p.Email, d, &diags)
		}
	}
	if d.Get("member").(string) == "" {
		setValue("member", strconv.Itoa(sub), d, &diags)
	}
	if d.Get("role").(string) == "" {
		setValue("role", held.Slug, d, &diags)
	}
	setIAMExpiresAt(d, held.ExpiresAt, &diags)
	setValue("sub_id", sub, d, &diags)
	setValue("role_id", roleID, d, &diags)
	setValue("role_slug", held.Slug, d, &diags)
	return diags
}

func resourceIAMRoleAssignmentUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	if err := c.AssignIAMRole(d.Get("sub_id").(int), d.Get("role_id").(int), iamExpiresAt(d)); err != nil {
		d.Partial(true)
		return diag.FromErr(err)
	}
	return resourceIAMRoleAssignmentRead(ctx, d, m)
}

func resourceIAMRoleAssignmentDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	sub, ref, err := parseIAMPairID(d.Id(), "role_id")
	if err != nil {
		return diag.FromErr(err)
	}
	roleID, err := strconv.Atoi(ref)
	if err != nil {
		return diag.Errorf("ID %q: want <sub_id>/<role_id>", d.Id())
	}
	if err := c.UnassignIAMRole(sub, roleID); err != nil && !iamMemberGone(err) && !iamRoleGone(err) {
		return diag.FromErr(err)
	}
	return nil
}

func resourceIAMRoleAssignmentImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	_, ref, err := parseIAMPairID(d.Id(), "role_id")
	if err != nil {
		return nil, err
	}
	if _, err := strconv.Atoi(ref); err != nil {
		return nil, fmt.Errorf("ID %q: want <sub_id>/<role_id>", d.Id())
	}
	return []*schema.ResourceData{d}, nil
}

var iamTimeLayouts = []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"}

func parseIAMTime(s string) (time.Time, bool) {
	for _, layout := range iamTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func iamExpiresAtSchema(description string) *schema.Schema {
	return &schema.Schema{
		Type:         schema.TypeString,
		Optional:     true,
		ValidateFunc: validation.IsRFC3339Time,
		DiffSuppressFunc: func(k, old, new string, d *schema.ResourceData) bool {
			a, okA := parseIAMTime(old)
			b, okB := parseIAMTime(new)
			return old == new || (okA && okB && a.Equal(b))
		},
		Description: description,
	}
}

func iamExpiresAt(d *schema.ResourceData) *string {
	v := d.Get("expires_at").(string)
	if v == "" {
		return nil
	}
	if t, ok := parseIAMTime(v); ok {
		v = t.UTC().Format(time.RFC3339)
	}
	return &v
}

func setIAMExpiresAt(d *schema.ResourceData, api *string, diags *diag.Diagnostics) {
	v := iamExpiresAtFromAPI(d, api)
	if v != "" || d.Get("expires_at").(string) != "" {
		setValue("expires_at", v, d, diags)
	}
}

func iamExpiresAtFromAPI(d *schema.ResourceData, api *string) string {
	if api == nil || *api == "" {
		return ""
	}
	t, ok := parseIAMTime(*api)
	if !ok {
		return *api
	}
	if cur, ok := parseIAMTime(d.Get("expires_at").(string)); ok && cur.Equal(t) {
		return d.Get("expires_at").(string)
	}
	return t.UTC().Format(time.RFC3339)
}

func checkIAMExpiresAt(ctx context.Context, d *schema.ResourceDiff, m interface{}) error {
	v := d.Get("expires_at").(string)
	if v == "" {
		return nil
	}
	if t, ok := parseIAMTime(v); ok && !t.After(time.Now()) {
		return fmt.Errorf("expires_at %s is in the past; remove it or set a future time", v)
	}
	return nil
}
