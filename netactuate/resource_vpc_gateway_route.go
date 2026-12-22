package netactuate

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/netactuate/gona/gona"
)

func gatewayRouteValidate(kind string) schema.SchemaValidateDiagFunc {
	return func(value interface{}, path cty.Path) diag.Diagnostics {
		s, ok := value.(string)
		if !ok {
			return nil
		}
		switch kind {
		case "destination":
			p, err := netip.ParsePrefix(s)
			if err != nil || !p.Addr().Is4() {
				return diag.Errorf("destination must be an IPv4 prefix")
			}
			if p != p.Masked() {
				return diag.Errorf("destination has host bits set; use %s", p.Masked())
			}
			if s != p.String() {
				return diag.Errorf("destination must be canonical: use %s", p)
			}
		case "next_hop":
			a, err := netip.ParseAddr(s)
			if err != nil || !a.Is4() || a.Zone() != "" {
				return diag.Errorf("next_hop must be an IPv4 address without a prefix or zone")
			}
		case "description":
			if n := utf8.RuneCountInString(s); n < 1 || n > 255 {
				return diag.Errorf("description must contain 1 to 255 characters")
			}
		}
		return nil
	}
}

func resourceVPCGatewayRoute() *schema.Resource {
	return &schema.Resource{
		Description:   "Manages a static IPv4 route on a VPC gateway.",
		CreateContext: resourceVPCGatewayRouteCreate, ReadContext: resourceVPCGatewayRouteRead,
		UpdateContext: resourceVPCGatewayRouteUpdate, DeleteContext: resourceVPCGatewayRouteDelete,
		Timeouts: drop2Timeouts(), Importer: &schema.ResourceImporter{StateContext: gatewayRouteImport},
		CustomizeDiff: func(_ context.Context, d *schema.ResourceDiff, _ interface{}) error {
			if d.Id() == "" || d.HasChange("vpc_id") || d.HasChange("destination") {
				return nil
			}
			if d.Get("state") == "failed" || d.HasChange("next_hop") {
				for _, key := range []string{"state", "failure_reason"} {
					if err := d.SetNewComputed(key); err != nil {
						return err
					}
				}
			}
			return nil
		},
		Schema: map[string]*schema.Schema{
			"vpc_id":      drop2IDSchema(),
			"destination": {Type: schema.TypeString, Required: true, ForceNew: true, ValidateDiagFunc: gatewayRouteValidate("destination")},
			"next_hop":    {Type: schema.TypeString, Required: true, ValidateDiagFunc: gatewayRouteValidate("next_hop")},
			"description": {Type: schema.TypeString, Optional: true, ValidateDiagFunc: gatewayRouteValidate("description")},
			"route_id":    {Type: schema.TypeInt, Computed: true},
			"state":       drop2String(true), "failure_reason": drop2String(true), "created_on": drop2String(true), "first_applied_on": drop2String(true),
		},
	}
}

func gatewayRouteStatic(r *gona.VPCGatewayRoute) error {
	if r.Kind != "static" {
		return fmt.Errorf("route belongs to a VPC attachment and is managed there")
	}
	return nil
}

func gatewayRouteWait(ctx context.Context, timeout time.Duration, c *gona.V3Client, v, id int, deleted bool) error {
	return drop2Wait(ctx, timeout, "VPC gateway route", fmt.Sprintf("%d/%d", v, id), func() (bool, string, string, error) {
		r, err := c.GetVPCGatewayRoute(v, id)
		if gona.IsV3NotFound(err) {
			if deleted {
				return true, "", "", nil
			}
			return false, "missing", "", fmt.Errorf("VPC gateway route %d/%d disappeared", v, id)
		}
		if err != nil {
			return false, "", "", err
		}
		if deleted {
			return false, r.State, r.FailureReason, nil
		}
		if err := gatewayRouteStatic(r); err != nil {
			return false, r.State, r.FailureReason, err
		}
		switch r.State {
		case "failed":
			return false, r.State, r.FailureReason, fmt.Errorf("route failed: %s; the route has to be changed or applied again", r.FailureReason)
		case "deleting":
			return false, r.State, r.FailureReason, fmt.Errorf("route is deleting")
		}
		return r.State == "applied", r.State, r.FailureReason, nil
	})
}

func resourceVPCGatewayRouteCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	ctx, cancel := context.WithTimeout(ctx, d.Timeout(schema.TimeoutCreate))
	defer cancel()
	c := m.(*ProviderClients).V3
	v := d.Get("vpc_id").(int)
	destination := d.Get("destination").(string)
	wanted, err := netip.ParsePrefix(destination)
	if err != nil {
		return drop2Error(err)
	}
	err = drop2Wait(ctx, d.Timeout(schema.TimeoutCreate), "VPC gateway route withdrawal", destination, func() (bool, string, string, error) {
		rows, err := c.ListVPCGatewayRoutes(v)
		if err != nil {
			return false, "", "", err
		}
		for _, row := range rows {
			p, err := netip.ParsePrefix(row.Destination)
			if err == nil && row.State == "deleting" && p.Overlaps(wanted) {
				return false, row.State, row.Destination, nil
			}
		}
		return true, "", "", nil
	})
	if err != nil {
		return drop2Error(err)
	}
	if err := ctx.Err(); err != nil {
		return drop2Error(fmt.Errorf("VPC gateway route was not created: %w", err))
	}
	id, err := c.CreateVPCGatewayRoute(v, &gona.CreateVPCGatewayRouteRequest{Network: destination, NextHop: d.Get("next_hop").(string), Description: d.Get("description").(string)})
	if err != nil {
		return drop2Error(err)
	}
	d.SetId(fmt.Sprintf("%d/%d", v, id))
	if err := d.Set("route_id", id); err != nil {
		return drop2Error(err)
	}
	if err := gatewayRouteWait(ctx, d.Timeout(schema.TimeoutCreate), c, v, id, false); err != nil {
		return drop2Error(err)
	}
	return resourceVPCGatewayRouteRead(ctx, d, m)
}

func resourceVPCGatewayRouteRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	v, id, err := drop2AttachmentIDs(d)
	if err != nil {
		return drop2Error(err)
	}
	r, err := m.(*ProviderClients).V3.GetVPCGatewayRoute(v, id)
	if err != nil {
		return drop2ReadError(d, err)
	}
	if r.State == "deleting" {
		d.SetId("")
		return nil
	}
	if err := gatewayRouteStatic(r); err != nil {
		return drop2Error(err)
	}
	next := ""
	if len(r.NextHops) > 0 {
		next = r.NextHops[0]
	}
	var diags diag.Diagnostics
	for key, value := range map[string]interface{}{"vpc_id": v, "route_id": r.RouteID, "destination": r.Destination, "next_hop": next, "description": r.Description, "state": r.State, "failure_reason": r.FailureReason, "created_on": r.Timestamps.CreatedOn, "first_applied_on": r.Timestamps.FirstAppliedOn} {
		setValue(key, value, d, &diags)
	}
	return diags
}

func resourceVPCGatewayRouteUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	v, id, err := drop2AttachmentIDs(d)
	if err != nil {
		return drop2Error(err)
	}
	c := m.(*ProviderClients).V3
	var description *string
	if s := d.Get("description").(string); s != "" {
		description = &s
	}
	if err := c.UpdateVPCGatewayRoute(v, id, &gona.UpdateVPCGatewayRouteRequest{NextHop: d.Get("next_hop").(string), Description: description}); err != nil {
		return drop2Error(err)
	}
	if err := gatewayRouteWait(ctx, d.Timeout(schema.TimeoutUpdate), c, v, id, false); err != nil {
		return drop2Error(err)
	}
	return resourceVPCGatewayRouteRead(ctx, d, m)
}

func resourceVPCGatewayRouteDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	v, id, err := drop2AttachmentIDs(d)
	if err != nil {
		return drop2Error(err)
	}
	c := m.(*ProviderClients).V3
	err = c.DeleteVPCGatewayRoute(v, id)
	if gona.IsV3NotFound(err) {
		d.SetId("")
		return nil
	}
	if err != nil {
		return drop2Error(err)
	}
	if err := gatewayRouteWait(ctx, d.Timeout(schema.TimeoutDelete), c, v, id, true); err != nil {
		return drop2Error(err)
	}
	d.SetId("")
	return nil
}

func gatewayRouteImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	if _, err := drop2Import("vpc_id", true, false)(ctx, d, m); err != nil {
		return nil, err
	}
	v, id, err := drop2AttachmentIDs(d)
	if err != nil {
		return nil, err
	}
	r, err := m.(*ProviderClients).V3.GetVPCGatewayRoute(v, id)
	if err == nil && r.State == "deleting" {
		err = fmt.Errorf("route is deleting")
	}
	if err == nil {
		err = gatewayRouteStatic(r)
	}
	if err != nil {
		return nil, fmt.Errorf("%s", drop2Error(err)[0].Summary)
	}
	d.SetId(strconv.Itoa(v) + "/" + strconv.Itoa(id))
	return []*schema.ResourceData{d}, nil
}
