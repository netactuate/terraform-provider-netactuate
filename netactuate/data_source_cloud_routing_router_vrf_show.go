package netactuate

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

// routerShowCommands are the show commands the API allows.
var routerShowCommands = []string{
	"bgp-summary",
	"bgp-neighbor",
	"route",
	"route-summary",
	"interface-brief",
	"ospf-neighbor",
	"ospf-interface",
}

func dataSourceCloudRoutingRouterVRFShow() *schema.Resource {
	s := routerVRFDataSourceArgs()
	s["command"] = &schema.Schema{
		Type:             schema.TypeString,
		Required:         true,
		ValidateDiagFunc: validation.ToDiagFunc(validation.StringInSlice(routerShowCommands, false)),
		Description: "The read-only command to run: `bgp-summary`, `bgp-neighbor` (set `neighbor`), `route` (optionally set `address`), " +
			"`route-summary`, `interface-brief`, `ospf-neighbor` or `ospf-interface`.",
	}
	s["neighbor"] = &schema.Schema{
		Type:             schema.TypeString,
		Optional:         true,
		ValidateDiagFunc: validation.ToDiagFunc(validation.IsIPv4Address),
		Description:      "BGP neighbor IPv4 address. Required for `bgp-neighbor`, and not allowed with any other command.",
	}
	s["address"] = &schema.Schema{
		Type:             schema.TypeString,
		Optional:         true,
		ValidateDiagFunc: validation.ToDiagFunc(validation.IsIPAddress),
		Description:      "IPv4 or IPv6 destination to look up with `route`. Not allowed with any other command.",
	}
	s["output"] = &schema.Schema{
		Type:        schema.TypeString,
		Computed:    true,
		Description: "The command's output, as pretty-printed FRR JSON.",
	}
	s["output_json"] = rawJSONDataSourceSchema("`output` as compact JSON, for `jsondecode`, or empty when `output` is not valid JSON.")
	s["read_at"] = &schema.Schema{
		Type:        schema.TypeString,
		Computed:    true,
		Description: "When the API ran the command (RFC 3339).",
	}
	return &schema.Resource{
		Description: cloudRoutingBeta + "Runs one allow-listed, read-only FRR show command in a cloud router VRF and returns its output. " +
			"It runs the command on the router every time Terraform reads it, which is on every plan and refresh, " +
			"so its output reflects the router's state at that moment and changes between runs. " +
			"It is for outputs and diagnostics, not for managing configuration.",
		ReadContext: dataSourceCloudRoutingRouterVRFShowRead,
		Schema:      s,
	}
}

func dataSourceCloudRoutingRouterVRFShowRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	req := gona.RouterShowRequest{
		Command:  d.Get("command").(string),
		Neighbor: d.Get("neighbor").(string),
		Address:  d.Get("address").(string),
	}
	if req.Command == "bgp-neighbor" && req.Neighbor == "" {
		return diag.Errorf("neighbor is required when command is bgp-neighbor")
	}
	if req.Command != "bgp-neighbor" && req.Neighbor != "" {
		return diag.Errorf("neighbor is only used with command bgp-neighbor")
	}
	if req.Command != "route" && req.Address != "" {
		return diag.Errorf("address is only used with command route")
	}

	show, err := m.(*ProviderClients).V3.ShowRouterVRF(routerID, vrfID, req)
	if err != nil {
		return diag.FromErr(err)
	}

	output := string(show.Output)
	var text string
	if err := json.Unmarshal(show.Output, &text); err == nil {
		output = text
	}
	outputJSON := ""
	if json.Valid([]byte(output)) {
		if outputJSON, err = compactSurfaceJSON(json.RawMessage(output)); err != nil {
			return diag.FromErr(err)
		}
	}

	var diags diag.Diagnostics
	setValue("output", output, d, &diags)
	setValue("output_json", outputJSON, d, &diags)
	setValue("read_at", show.ReadAt, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-vrf-%d-show-%s", routerID, vrfID, req.Command))
	return diags
}
