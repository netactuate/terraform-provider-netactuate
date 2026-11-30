package netactuate

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/netactuate/gona/gona"
)

func resourceMagicMeshRouter() *schema.Resource {
	return &schema.Resource{
		CreateContext: resourceMagicMeshRouterCreate,
		ReadContext:   resourceMagicMeshRouterRead,
		UpdateContext: resourceMagicMeshRouterRead,
		DeleteContext: resourceMagicMeshRouterDelete,
		Description:   "Beta. The cloud router family is in beta: behaviour and schema may change. Adds a cloud router to a magic mesh. Routers in magic mesh can only use the default VRF, so they cannot be managed with netactuate_router_vrf additional VRFs.",
		CustomizeDiff: func(ctx context.Context, diff *schema.ResourceDiff, meta interface{}) error {
			if !diff.NewValueKnown("router_id") {
				return nil
			}
			routerID := diff.Get("router_id").(int)
			c := meta.(*ProviderClients).V3
			return ensureRouterHasOnlyDefaultVRF(c, routerID)
		},
		Importer: &schema.ResourceImporter{
			StateContext: resourceMagicMeshRouterImport,
		},
		Schema: map[string]*schema.Schema{
			"mesh_id": {
				Type:        schema.TypeInt,
				Required:    true,
				ForceNew:    true,
				Description: "The ID of the magic mesh.",
			},
			"router_id": {
				Type:        schema.TypeInt,
				Required:    true,
				ForceNew:    true,
				Description: "The ID of the cloud router to add to the mesh. Only routers with canJoinMagicMesh=true are eligible.",
			},
			"confirm_asn_change": {
				Type:     schema.TypeBool,
				Optional: true,
				Description: "Confirms that joining the mesh changes the router's BGP ASN to 65432 and resets its router ID. " +
					"Needed when the router's ASN is not already 65432. " +
					"It is used only when the router joins, so changing it later has no effect. " +
					"After the join, set local_asn = \"65432\" on the router's netactuate_router_vrf_bgp, or the next apply writes the old ASN back.",
			},
		},
	}
}

func resourceMagicMeshRouterCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	meshID := d.Get("mesh_id").(int)
	routerID := d.Get("router_id").(int)

	unlock := lockRouter(routerID)
	defer unlock()

	if err := ensureRouterHasOnlyDefaultVRF(c, routerID); err != nil {
		return diag.FromErr(err)
	}

	req := &gona.AddMeshRouterRequest{
		RouterID: routerID,
	}
	if v, ok := d.GetOk("confirm_asn_change"); ok {
		confirm := v.(bool)
		req.ConfirmAsnChange = &confirm
	}

	err := c.AddRouterToMesh(meshID, req)
	if err != nil {
		if strings.Contains(err.Error(), "Confirm to continue") {
			return diag.Errorf("%s\n\nTo join, set confirm_asn_change = true on the resource and apply again. The join changes the router's ASN to 65432, so then set local_asn = \"65432\" on the router's netactuate_router_vrf_bgp, or the next apply writes the old ASN back.", err)
		}
		return diag.FromErr(err)
	}

	d.SetId(fmt.Sprintf("%d/%d", meshID, routerID))

	return resourceMagicMeshRouterRead(ctx, d, m)
}

func resourceMagicMeshRouterRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	meshID, routerID, err := parseMeshRouterID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	routers, err := c.ListMeshRouters(meshID)
	if err != nil {
		if gona.IsV3NotFound(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}

	found := false
	for _, r := range routers {
		if r.RouterID == routerID {
			found = true
			break
		}
	}

	if !found {
		log.Printf("[WARN] Router %d not found in mesh %d, removing from state", routerID, meshID)
		d.SetId("")
		return nil
	}

	var diags diag.Diagnostics
	setValue("mesh_id", meshID, d, &diags)
	setValue("router_id", routerID, d, &diags)

	return diags
}

func resourceMagicMeshRouterDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	meshID, routerID, err := parseMeshRouterID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	unlock := lockRouter(routerID)
	defer unlock()

	err = c.RemoveRouterFromMesh(meshID, routerID)
	if err != nil && !gona.IsV3NotFound(err) && !strings.Contains(err.Error(), "is not assigned to the mesh") {
		return diag.FromErr(err)
	}

	d.SetId("")
	return nil
}

func resourceMagicMeshRouterImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	meshID, routerID, err := parseMeshRouterID(d.Id())
	if err != nil {
		return nil, fmt.Errorf("invalid import ID %q, expected \"meshId/routerId\" (e.g. \"42/10\")", d.Id())
	}

	d.SetId(fmt.Sprintf("%d/%d", meshID, routerID))
	d.Set("mesh_id", meshID)
	d.Set("router_id", routerID)

	return []*schema.ResourceData{d}, nil
}

func parseMeshRouterID(id string) (int, int, error) {
	parts := strings.SplitN(id, "/", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid mesh router ID %q, expected \"meshId/routerId\"", id)
	}
	meshID, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, fmt.Errorf("invalid mesh_id %q: %w", parts[0], err)
	}
	routerID, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, fmt.Errorf("invalid router_id %q: %w", parts[1], err)
	}
	return meshID, routerID, nil
}
