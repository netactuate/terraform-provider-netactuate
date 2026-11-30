package netactuate

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/customdiff"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

var iamPermissionScopes = map[string]int{"own": 10, "account": 20}

const federatedIdentityDescription = "Trusts a Google identity to exchange its tokens for short-lived API tokens with the grants below, " +
	"for use with the provider's federation block. Managing it needs the account owner's API key. " +
	"Changing its settings or grants revokes the tokens already issued for it"

func resourceIAMFederatedIdentity() *schema.Resource {
	return &schema.Resource{
		Description:   federatedIdentityDescription,
		CreateContext: resourceIAMFederatedIdentityCreate,
		ReadContext:   resourceIAMFederatedIdentityRead,
		UpdateContext: resourceIAMFederatedIdentityUpdate,
		DeleteContext: resourceIAMFederatedIdentityDelete,
		Importer:      &schema.ResourceImporter{StateContext: schema.ImportStatePassthroughContext},
		CustomizeDiff: customdiff.All(
			customdiff.ComputedIf("status", func(_ context.Context, d *schema.ResourceDiff, _ interface{}) bool {
				return d.HasChange("enabled")
			}),
			federatedIdentityIPPolicyCustomizeDiff,
		),
		Schema: map[string]*schema.Schema{
			"name": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validation.StringLenBetween(1, 128),
				Description:  "Name, also given to the API tokens issued for it",
			},
			"description": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validation.StringLenBetween(0, 255),
				Description:  "Description",
			},
			"token_type": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validation.StringInSlice([]string{"google_id_token", "google_sa_jwt"}, false),
				Description:  "google_id_token (a Google-signed ID token, as from the GCE metadata server) or google_sa_jwt (a JWT the service account signs itself)",
			},
			"subject": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateFederatedIdentitySubject,
				Description:  "The trusted identity: the service account's numeric unique ID for google_id_token, its email for google_sa_jwt",
			},
			"token_ttl": {
				Type:         schema.TypeInt,
				Optional:     true,
				Default:      3600,
				ValidateFunc: validation.IntBetween(60, 3600),
				Description:  "Lifetime of an issued API token in seconds, 60 to 3600, default 3600; it never outlives the Google token",
			},
			"enabled": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     true,
				Description: "Whether tokens can be exchanged, default true. Created as false, the identity is created and then disabled",
			},
			"allow_any_ip": {
				Type:        schema.TypeBool,
				Optional:    true,
				Description: "Issued tokens can be used from any address. Cannot be combined with acl or inherit_api_acl",
			},
			"inherit_api_acl": {
				Type:        schema.TypeBool,
				Optional:    true,
				Description: "Issued tokens can also be used from the account's API allowlist",
			},
			"acl": {
				Type:        schema.TypeSet,
				Optional:    true,
				Description: "Address ranges issued tokens can be used from. One of acl, inherit_api_acl and allow_any_ip is required",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"cidr": {
							Type:         schema.TypeString,
							Required:     true,
							ValidateFunc: validateCanonicalCIDR,
							Description:  "Range in canonical CIDR form, such as 192.0.2.0/24",
						},
						"description": {
							Type:        schema.TypeString,
							Optional:    true,
							Description: "Description",
						},
					},
				},
			},
			"role_ids": {
				Type:        schema.TypeSet,
				Optional:    true,
				Elem:        &schema.Schema{Type: schema.TypeInt},
				Description: "Roles granted to issued tokens; see data.netactuate_iam_roles. A role or a permission is required",
			},
			"permission": {
				Type:        schema.TypeSet,
				Optional:    true,
				Description: "Permissions granted to issued tokens",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"key": {
							Type:        schema.TypeString,
							Required:    true,
							Description: "Permission key, such as cloud.server.read",
						},
						"scope": {
							Type:         schema.TypeString,
							Optional:     true,
							Default:      "account",
							ValidateFunc: validation.StringInSlice([]string{"own", "account"}, false),
							Description:  "own or account (default)",
						},
					},
				},
			},
			"resource_mode": {
				Type:         schema.TypeString,
				Optional:     true,
				Default:      "partial",
				ValidateFunc: validation.StringInSlice([]string{"partial", "strict"}, false),
				Description:  "How resource limits issued tokens: partial (default) or strict",
			},
			"resource": {
				Type:        schema.TypeSet,
				Optional:    true,
				Description: "Resources issued tokens are limited to",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"type": {
							Type:         schema.TypeString,
							Required:     true,
							ValidateFunc: validation.StringInSlice([]string{"vm", "baremetal", "nke_cluster", "vpc", "cloud_router", "storage_block_volume", "storage_block_namespace", "storage_object_store", "storage_bucket"}, false),
							Description:  "Resource type",
						},
						"id": {
							Type:        schema.TypeInt,
							Required:    true,
							Description: "Resource ID",
						},
					},
				},
			},
			"public_id": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Public ID",
			},
			"audience": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Audience the Google token must carry; set it as the provider's federation audience",
			},
			"status": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "active or disabled",
			},
			"last_exchange": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "The most recent token exchange for this identity, as of the last refresh; empty before the first",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"result":         {Type: schema.TypeString, Computed: true, Description: "Outcome of the exchange"},
						"reason":         {Type: schema.TypeString, Computed: true, Description: "Why it was refused, such as subject_mismatch"},
						"reason_message": {Type: schema.TypeString, Computed: true, Description: "The reason in words"},
						"ip":             {Type: schema.TypeString, Computed: true, Description: "Address the exchange came from"},
						"created":        {Type: schema.TypeString, Computed: true, Description: "When it happened"},
					},
				},
			},
		},
	}
}

func validateFederatedIdentitySubject(v interface{}, k string) ([]string, []error) {
	if s := v.(string); s != strings.ToLower(s) {
		return nil, []error{fmt.Errorf("%s must be lower case", k)}
	}
	return nil, nil
}

func validateCanonicalCIDR(v interface{}, k string) ([]string, []error) {
	s := v.(string)
	_, network, err := net.ParseCIDR(s)
	if err != nil {
		return nil, []error{fmt.Errorf("%s: %q is not a CIDR", k, s)}
	}
	if network.String() != s {
		return nil, []error{fmt.Errorf("%s: write %q as %q", k, s, network.String())}
	}
	return nil, nil
}

func federatedIdentityRequest(d *schema.ResourceData) *gona.FederatedIdentityRequest {
	req := &gona.FederatedIdentityRequest{
		Name:          d.Get("name").(string),
		Description:   d.Get("description").(string),
		TokenType:     d.Get("token_type").(string),
		Subject:       d.Get("subject").(string),
		TokenTTL:      d.Get("token_ttl").(int),
		InheritAPIACL: d.Get("inherit_api_acl").(bool),
		AllowAnyIP:    d.Get("allow_any_ip").(bool),
		ResourceMode:  d.Get("resource_mode").(string),
		Permissions:   gona.FederatedIdentityPermissionGrants{},
	}
	for _, v := range d.Get("role_ids").(*schema.Set).List() {
		req.RoleIDs = append(req.RoleIDs, v.(int))
	}
	for _, v := range d.Get("permission").(*schema.Set).List() {
		m := v.(map[string]interface{})
		req.Permissions[m["key"].(string)] = iamPermissionScopes[m["scope"].(string)]
	}
	for _, v := range d.Get("acl").(*schema.Set).List() {
		m := v.(map[string]interface{})
		req.ACLs = append(req.ACLs, gona.FederatedIdentityACL{CIDR: m["cidr"].(string), Description: m["description"].(string)})
	}
	for _, v := range d.Get("resource").(*schema.Set).List() {
		m := v.(map[string]interface{})
		req.Resources = append(req.Resources, gona.FederatedIdentityResourceGrant{Type: m["type"].(string), ID: m["id"].(int)})
	}
	return req
}

func resourceIAMFederatedIdentityCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	req := federatedIdentityRequest(d)
	identity, err := c.CreateFederatedIdentity(req)
	if err != nil {
		return diag.FromErr(err)
	}
	d.SetId(strconv.Itoa(identity.ID))

	if !d.Get("enabled").(bool) {
		enabled := false
		req.Enabled = &enabled
		if _, err := c.UpdateFederatedIdentity(identity.ID, req); err != nil {
			return diag.FromErr(err)
		}
	}
	return resourceIAMFederatedIdentityRead(ctx, d, m)
}

func resourceIAMFederatedIdentityRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	id, err := strconv.Atoi(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	identity, err := c.GetFederatedIdentity(id)
	if err != nil {
		if gona.IsNotFound(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}

	var diags diag.Diagnostics
	setValue("name", identity.Name, d, &diags)
	setValue("description", identity.Description, d, &diags)
	setValue("token_type", identity.TokenType, d, &diags)
	setValue("subject", identity.Subject, d, &diags)
	setValue("token_ttl", identity.TokenTTL, d, &diags)
	setValue("enabled", identity.Enabled, d, &diags)
	setValue("allow_any_ip", identity.AllowAnyIP, d, &diags)
	setValue("inherit_api_acl", identity.InheritAPIACL, d, &diags)
	setValue("resource_mode", identity.ResourceMode, d, &diags)
	setValue("role_ids", identity.RoleIDs, d, &diags)
	setValue("public_id", identity.PublicID, d, &diags)
	setValue("audience", identity.Audience, d, &diags)
	setValue("status", identity.Status, d, &diags)
	lastExchange := []map[string]interface{}{}
	if e := identity.LastExchange; e != nil {
		lastExchange = append(lastExchange, map[string]interface{}{
			"result":         e.Result,
			"reason":         e.Reason,
			"reason_message": e.ReasonMessage,
			"ip":             e.IP,
			"created":        e.Created,
		})
	}
	setValue("last_exchange", lastExchange, d, &diags)

	permissions := make([]map[string]interface{}, 0, len(identity.Permissions))
	for _, p := range identity.Permissions {
		scope := strconv.Itoa(p.Scope)
		for name, n := range iamPermissionScopes {
			if n == p.Scope {
				scope = name
			}
		}
		permissions = append(permissions, map[string]interface{}{"key": p.PermissionKey, "scope": scope})
	}
	setValue("permission", permissions, d, &diags)

	acls := make([]map[string]interface{}, 0, len(identity.ACLs))
	for _, a := range identity.ACLs {
		acls = append(acls, map[string]interface{}{"cidr": a.CIDR, "description": a.Description})
	}
	setValue("acl", acls, d, &diags)

	resources := make([]map[string]interface{}, 0, len(identity.Resources))
	for _, r := range identity.Resources {
		resources = append(resources, map[string]interface{}{"type": r.Type, "id": r.ResourceID})
	}
	setValue("resource", resources, d, &diags)

	return diags
}

func resourceIAMFederatedIdentityUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	id, err := strconv.Atoi(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	req := federatedIdentityRequest(d)
	enabled := d.Get("enabled").(bool)
	req.Enabled = &enabled
	if _, err := c.UpdateFederatedIdentity(id, req); err != nil {
		d.Partial(true)
		return diag.FromErr(err)
	}
	return resourceIAMFederatedIdentityRead(ctx, d, m)
}

func resourceIAMFederatedIdentityDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V2
	id, err := strconv.Atoi(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	if err := c.DeleteFederatedIdentity(id); err != nil && !gona.IsNotFound(err) {
		return diag.FromErr(err)
	}
	return nil
}

func federatedIdentityIPPolicyCustomizeDiff(_ context.Context, d *schema.ResourceDiff, _ interface{}) error {
	for _, k := range []string{"acl", "inherit_api_acl", "allow_any_ip"} {
		if !d.NewValueKnown(k) {
			return nil
		}
	}
	hasACL := d.Get("acl").(*schema.Set).Len() > 0
	inherit := d.Get("inherit_api_acl").(bool)
	if d.Get("allow_any_ip").(bool) {
		if hasACL || inherit {
			return fmt.Errorf("allow_any_ip cannot be combined with acl or inherit_api_acl")
		}
		return nil
	}
	if !hasACL && !inherit {
		return fmt.Errorf("set where issued tokens can be used from: an acl block, inherit_api_acl = true or allow_any_ip = true")
	}
	return nil
}
