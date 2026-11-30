package netactuate

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

const iamBlankRoleSlug = "blank"

func resourceIAMRole() *schema.Resource {
	return &schema.Resource{
		Description: "A custom IAM role holding exactly the permissions listed. Managing roles needs the account owner's " +
			"API key, or a team member's key with access.role.manage that can delegate every permission it hands out. " +
			"Role names must differ from the system role " +
			"names, such as Viewer. A role created in the portal can be imported; it keeps the system role it was " +
			"built on, and the provider adjusts it so it holds exactly the permissions listed.",
		CreateContext: resourceIAMRoleCreate,
		ReadContext:   resourceIAMRoleRead,
		UpdateContext: resourceIAMRoleUpdate,
		DeleteContext: resourceIAMRoleDelete,
		CustomizeDiff: resourceIAMRoleCustomizeDiff,
		Importer:      &schema.ResourceImporter{StateContext: schema.ImportStatePassthroughContext},
		Schema: map[string]*schema.Schema{
			"slug": {
				Type:     schema.TypeString,
				Required: true,
				ForceNew: true,
				ValidateFunc: validation.All(validation.StringLenBetween(1, 64),
					validation.StringMatch(regexp.MustCompile(`^[a-z][a-z0-9-]*$`), "must start with a lower-case letter and hold only lower-case letters, digits and hyphens")),
				Description: "Role identifier. Changing it replaces the role.",
			},
			"name": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validation.StringLenBetween(1, 128),
				Description:  "Role name. It must differ from every system and custom role name on the account.",
			},
			"description": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validation.StringLenBetween(0, 255),
				Description:  "Role description.",
			},
			"permissions": {
				Type:     schema.TypeMap,
				Optional: true,
				Elem: &schema.Schema{
					Type:         schema.TypeString,
					ValidateFunc: validation.StringInSlice([]string{"own", "account"}, false),
				},
				Description: "Permission keys the role grants, each with its scope: own or account. The baseline " +
					"permissions every principal holds are not listed.",
			},
			"delegable_permissions": {
				Type:        schema.TypeSet,
				Optional:    true,
				Elem:        &schema.Schema{Type: schema.TypeString},
				Description: "Keys from permissions that holders may also hand out to others.",
			},
			"session_idle_timeout": {
				Type:         schema.TypeInt,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validation.IntInSlice([]int{30, 45, 60}),
				Description:  "Minutes of inactivity before a holder's portal session ends: 30, 45 or 60.",
			},
			"session_max_duration": {
				Type:         schema.TypeInt,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validation.IntInSlice([]int{30, 60, 120, 240, 480, 720}),
				Description:  "Longest a holder's portal session lasts, in minutes: 30, 60, 120, 240, 480 or 720.",
			},
			"parent_role": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "System role the role is built on: blank for roles created here.",
			},
			"effective_permissions": {
				Type:        schema.TypeMap,
				Computed:    true,
				Elem:        &schema.Schema{Type: schema.TypeString},
				Description: "Every permission the role grants, baseline included, with its scope.",
			},
		},
	}
}

func iamScopeName(scope int) string {
	for name, n := range iamPermissionScopes {
		if n == scope {
			return name
		}
	}
	return strconv.Itoa(scope)
}

func iamRoleGone(err error) bool {
	return gona.IsNotFound(err) || strings.Contains(err.Error(), "The selected role does not exist")
}

func iamBaselineKeys(c *gona.Client) (map[string]bool, *gona.IAMPermissionCatalog, error) {
	catalog, err := c.GetIAMPermissionCatalog()
	if err != nil {
		return nil, nil, err
	}
	baseline := make(map[string]bool, len(catalog.Baseline))
	for _, k := range catalog.Baseline {
		baseline[k] = true
	}
	return baseline, catalog, nil
}

func iamRoleOverrides(desired map[string]string, delegable map[string]bool, parent gona.IAMRolePermissions, baseline map[string]bool) map[string]gona.IAMRolePermissionOverride {
	rows := make(map[string]gona.IAMRolePermissionOverride, len(desired))
	for key, scopeName := range desired {
		scope := iamPermissionScopes[scopeName]
		rows[key] = gona.IAMRolePermissionOverride{Scope: &scope, Use: true, Delegate: delegable[key]}
	}
	for key, p := range parent {
		if baseline[key] || (!p.Use && !p.Delegate) {
			continue
		}
		if _, ok := desired[key]; ok {
			continue
		}
		scope := p.Scope
		rows[key] = gona.IAMRolePermissionOverride{Scope: &scope}
	}
	return rows
}

func iamRoleDesired(d *schema.ResourceData) (map[string]string, map[string]bool) {
	desired := map[string]string{}
	for k, v := range d.Get("permissions").(map[string]interface{}) {
		desired[k] = v.(string)
	}
	delegable := map[string]bool{}
	for _, k := range d.Get("delegable_permissions").(*schema.Set).List() {
		delegable[k.(string)] = true
	}
	return desired, delegable
}

func iamRoleRequest(d *schema.ResourceData, parent gona.IAMRolePermissions, baseline map[string]bool) *gona.IAMRoleRequest {
	desired, delegable := iamRoleDesired(d)
	req := &gona.IAMRoleRequest{
		Slug:        d.Get("slug").(string),
		Name:        d.Get("name").(string),
		Description: d.Get("description").(string),
		Permissions: iamRoleOverrides(desired, delegable, parent, baseline),
	}
	if v, ok := d.GetOk("session_idle_timeout"); ok {
		n := v.(int)
		req.SessionIdleTimeout = &n
	}
	if v, ok := d.GetOk("session_max_duration"); ok {
		n := v.(int)
		req.SessionMaxDuration = &n
	}
	return req
}

func resourceIAMRoleCustomizeDiff(ctx context.Context, d *schema.ResourceDiff, m interface{}) error {
	permissions := d.Get("permissions").(map[string]interface{})
	if d.Id() != "" && d.HasChange("permissions") {
		if err := d.SetNewComputed("effective_permissions"); err != nil {
			return err
		}
	}
	for _, k := range d.Get("delegable_permissions").(*schema.Set).List() {
		if _, ok := permissions[k.(string)]; !ok {
			return fmt.Errorf("delegable_permissions: %q is not in permissions", k)
		}
	}
	if len(permissions) == 0 || !d.HasChange("permissions") {
		return nil
	}
	baseline, catalog, err := iamBaselineKeys(m.(*ProviderClients).V2)
	if err != nil {
		return err
	}
	known := make(map[string]gona.IAMPermissionDefinition, len(catalog.Permissions))
	for _, p := range catalog.Permissions {
		known[p.Key] = p
	}
	keys := make([]string, 0, len(permissions))
	for k := range permissions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		def, ok := known[k]
		switch {
		case !ok:
			return fmt.Errorf("permissions: %q is not a permission key; see the netactuate_iam_permission_catalog data source", k)
		case baseline[k]:
			return fmt.Errorf("permissions: %q is a baseline permission every principal holds; leave it out", k)
		case def.OwnerOnly:
			return fmt.Errorf("permissions: %q is held only by the account owner and cannot be put on a role", k)
		}
		scope := permissions[k].(string)
		allowed := false
		for _, s := range def.Scopes {
			allowed = allowed || s == scope
		}
		if !allowed {
			return fmt.Errorf("permissions: %q cannot be granted at scope %q; it allows %s", k, scope, strings.Join(def.Scopes, ", "))
		}
	}
	return nil
}

func iamBlankRoleID(c *gona.Client) (int, error) {
	roles, err := c.ListIAMRoles()
	if err != nil {
		return 0, err
	}
	for _, r := range roles {
		if r.IsSystem && r.Slug == iamBlankRoleSlug {
			return r.ID, nil
		}
	}
	return 0, fmt.Errorf("system role %q not found", iamBlankRoleSlug)
}

func resourceIAMRoleCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	parentID, err := iamBlankRoleID(c)
	if err != nil {
		return diag.FromErr(err)
	}
	parent, err := c.GetIAMRole(parentID)
	if err != nil {
		return diag.FromErr(err)
	}
	baseline, _, err := iamBaselineKeys(c)
	if err != nil {
		return diag.FromErr(err)
	}
	req := iamRoleRequest(d, parent.Permissions, baseline)
	req.ParentRoleID = parentID
	role, err := c.CreateIAMRole(req)
	if err != nil {
		return diag.FromErr(err)
	}
	d.SetId(strconv.Itoa(role.ID))
	return resourceIAMRoleRead(ctx, d, m)
}

func resourceIAMRoleRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	id, err := strconv.Atoi(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	role, err := c.GetIAMRole(id)
	if err != nil {
		if iamRoleGone(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}
	if role.IsSystem {
		return diag.Errorf("role %d (%s) is a system role; only custom roles can be managed", id, role.Slug)
	}
	baseline, _, err := iamBaselineKeys(c)
	if err != nil {
		return diag.FromErr(err)
	}

	permissions := map[string]string{}
	effective := map[string]string{}
	delegable := []string{}
	for k, p := range role.Permissions {
		effective[k] = iamScopeName(p.Scope)
		if baseline[k] || !p.Use {
			continue
		}
		permissions[k] = iamScopeName(p.Scope)
		if p.Delegate {
			delegable = append(delegable, k)
		}
	}
	parent := ""
	if role.Parent != nil {
		parent = role.Parent.Slug
	}

	var diags diag.Diagnostics
	setValue("slug", role.Slug, d, &diags)
	setValue("name", role.Name, d, &diags)
	setValue("description", role.Description, d, &diags)
	setValue("permissions", permissions, d, &diags)
	if len(delegable) > 0 || d.Get("delegable_permissions").(*schema.Set).Len() > 0 {
		setValue("delegable_permissions", delegable, d, &diags)
	}
	setValue("parent_role", parent, d, &diags)
	setValue("effective_permissions", effective, d, &diags)
	if role.SessionIdleTimeout != nil {
		setValue("session_idle_timeout", *role.SessionIdleTimeout, d, &diags)
	}
	if role.SessionMaxDuration != nil {
		setValue("session_max_duration", *role.SessionMaxDuration, d, &diags)
	}
	return diags
}

func resourceIAMRoleUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	id, err := strconv.Atoi(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	role, err := c.GetIAMRole(id)
	if err != nil {
		return diag.FromErr(err)
	}
	parent := gona.IAMRolePermissions{}
	if role.Parent != nil {
		p, err := c.GetIAMRole(role.Parent.ID)
		if err != nil {
			return diag.FromErr(err)
		}
		parent = p.Permissions
	}
	baseline, _, err := iamBaselineKeys(c)
	if err != nil {
		return diag.FromErr(err)
	}
	if _, err := c.UpdateIAMRole(id, iamRoleRequest(d, parent, baseline)); err != nil {
		d.Partial(true)
		return diag.FromErr(err)
	}
	return resourceIAMRoleRead(ctx, d, m)
}

func resourceIAMRoleDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	id, err := strconv.Atoi(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	if err := c.DeleteIAMRole(id); err != nil && !iamRoleGone(err) {
		return diag.FromErr(err)
	}
	return nil
}
