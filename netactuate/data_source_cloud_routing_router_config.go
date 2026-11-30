package netactuate

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func dataSourceCloudRoutingRouterIPSec() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Reads a cloud router's IPsec IKE and ESP group settings, shared by every IPsec peer on the router. Peers (without their pre-shared keys) are in `netactuate_cloud_routing_router_vrf_ipsec_peers`. A router with no IPsec configuration reads as `configured = false`, and every other attribute is then a zero value (0, false or empty), not a setting. When dead peer detection is not set, the defaults `clear`, 30 and 120 are reported.",
		ReadContext: dataSourceCloudRoutingRouterIPSecRead,
		Schema: map[string]*schema.Schema{
			"router_id":                        {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"configured":                       {Type: schema.TypeBool, Computed: true, Description: "Whether the router has IPsec configuration. When false, the other attributes are zero values rather than settings."},
			"ike_do_auto_renegotiation":        {Type: schema.TypeBool, Computed: true, Description: "Whether IKE renegotiates automatically before the lifetime expires. False when `configured` is false."},
			"ike_dead_peer_detection_action":   {Type: schema.TypeString, Computed: true, Description: "Dead peer detection action. `clear` when not set. Empty when `configured` is false."},
			"ike_dead_peer_detection_interval": {Type: schema.TypeInt, Computed: true, Description: "Dead peer detection interval in seconds. 30 when not set. 0 when `configured` is false."},
			"ike_dead_peer_detection_timeout":  {Type: schema.TypeInt, Computed: true, Description: "Dead peer detection timeout in seconds. 120 when not set. 0 when `configured` is false."},
			"ike_key_exchange_version":         {Type: schema.TypeInt, Computed: true, Description: "IKE key exchange version."},
			"ike_lifetime_seconds":             {Type: schema.TypeInt, Computed: true, Description: "IKE SA lifetime in seconds."},
			"ike_dh_group_number":              {Type: schema.TypeInt, Computed: true, Description: "IKE Diffie-Hellman group number."},
			"ike_encryption":                   {Type: schema.TypeString, Computed: true, Description: "IKE encryption algorithm."},
			"ike_hash":                         {Type: schema.TypeString, Computed: true, Description: "IKE hash algorithm."},
			"ike_prf":                          {Type: schema.TypeString, Computed: true, Description: "IKE pseudo-random function."},
			"esp_lifetime_seconds":             {Type: schema.TypeInt, Computed: true, Description: "ESP SA lifetime in seconds."},
			"esp_encryption":                   {Type: schema.TypeString, Computed: true, Description: "ESP encryption algorithm."},
			"esp_hash":                         {Type: schema.TypeString, Computed: true, Description: "ESP hash algorithm."},
		},
	}
}

func dataSourceCloudRoutingRouterIPSecRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	config, err := m.(*ProviderClients).V3.GetRouterIPSecConfig(routerID)
	if err != nil {
		return diag.FromErr(err)
	}
	dpdAction, dpdInterval, dpdTimeout := "", 0, 0
	if dpd := config.IKEGroup.DeadPeerDetection; dpd != nil {
		dpdAction, dpdInterval, dpdTimeout = dpd.Action, dpd.Interval, dpd.Timeout
	}
	var diags diag.Diagnostics
	setValue("configured", config.Configured, d, &diags)
	setValue("ike_do_auto_renegotiation", config.IKEGroup.DoAutoRenegotiation, d, &diags)
	setValue("ike_dead_peer_detection_action", dpdAction, d, &diags)
	setValue("ike_dead_peer_detection_interval", dpdInterval, d, &diags)
	setValue("ike_dead_peer_detection_timeout", dpdTimeout, d, &diags)
	setValue("ike_key_exchange_version", config.IKEGroup.KeyExchangeVersion, d, &diags)
	setValue("ike_lifetime_seconds", config.IKEGroup.LifetimeSeconds, d, &diags)
	setValue("ike_dh_group_number", config.IKEGroup.DHGroupNumber, d, &diags)
	setValue("ike_encryption", config.IKEGroup.Encryption, d, &diags)
	setValue("ike_hash", config.IKEGroup.Hash, d, &diags)
	setValue("ike_prf", config.IKEGroup.PRF, d, &diags)
	setValue("esp_lifetime_seconds", config.ESPGroup.LifetimeSeconds, d, &diags)
	setValue("esp_encryption", config.ESPGroup.Encryption, d, &diags)
	setValue("esp_hash", config.ESPGroup.Hash, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-ipsec", routerID))
	return diags
}

func dataSourceCloudRoutingRouterPrefixLists() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Lists a cloud router's prefix lists with their rules.",
		ReadContext: dataSourceCloudRoutingRouterPrefixListsRead,
		Schema: map[string]*schema.Schema{
			"router_id": {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"prefix_lists": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Prefix lists configured on the router.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"prefix_list_id": {Type: schema.TypeInt, Computed: true, Description: "Prefix list ID."},
					"name":           {Type: schema.TypeString, Computed: true, Description: "Prefix list name."},
					"ip_version":     {Type: schema.TypeInt, Computed: true, Description: "IP version, 4 or 6."},
					"description":    {Type: schema.TypeString, Computed: true, Description: "Prefix list description."},
					"rule": {
						Type:        schema.TypeList,
						Computed:    true,
						Description: "Rules in the prefix list.",
						Elem: &schema.Resource{Schema: map[string]*schema.Schema{
							"action": {Type: schema.TypeString, Computed: true, Description: "Rule action."},
							"prefix": {Type: schema.TypeString, Computed: true, Description: "Prefix matched."},
						}},
					},
				}},
			},
		},
	}
}

func dataSourceCloudRoutingRouterPrefixListsRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	lists, err := m.(*ProviderClients).V3.ListRouterPrefixLists(routerID)
	if err != nil {
		return diag.FromErr(err)
	}
	out := make([]map[string]interface{}, len(lists))
	for i, list := range lists {
		rules := make([]interface{}, len(list.Rules))
		for j, rule := range list.Rules {
			rules[j] = map[string]interface{}{"action": rule.Action, "prefix": rule.Prefix}
		}
		out[i] = map[string]interface{}{
			"prefix_list_id": list.PrefixListID,
			"name":           list.Name,
			"ip_version":     list.IPVersion,
			"description":    list.Description,
			"rule":           rules,
		}
	}
	var diags diag.Diagnostics
	setValue("prefix_lists", out, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-prefix-lists", routerID))
	return diags
}

func dataSourceCloudRoutingRouterNTP() *schema.Resource {
	return &schema.Resource{
		Description: cloudRoutingBeta + "Reads a cloud router's NTP settings.",
		ReadContext: dataSourceCloudRoutingRouterNTPRead,
		Schema: map[string]*schema.Schema{
			"router_id":    {Type: schema.TypeInt, Required: true, Description: "Cloud router ID."},
			"enabled":      {Type: schema.TypeBool, Computed: true, Description: "Whether the NTP service is enabled."},
			"interface_id": {Type: schema.TypeInt, Computed: true, Description: "Interface NTP listens on, or 0 when not set."},
			"upstreams": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "Upstream NTP servers.",
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"domain": {Type: schema.TypeString, Computed: true, Description: "Upstream server name or address."},
				}},
			},
		},
	}
}

func dataSourceCloudRoutingRouterNTPRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	routerID := d.Get("router_id").(int)
	ntp, err := m.(*ProviderClients).V3.GetRouterNTPConfig(routerID)
	if err != nil {
		return diag.FromErr(err)
	}
	upstreams := make([]map[string]interface{}, len(ntp.Upstreams))
	for i, upstream := range ntp.Upstreams {
		upstreams[i] = map[string]interface{}{"domain": upstream.Domain}
	}
	var diags diag.Diagnostics
	setValue("enabled", ntp.Enabled, d, &diags)
	setValue("interface_id", intOrZero(ntp.InterfaceID), d, &diags)
	setValue("upstreams", upstreams, d, &diags)
	d.SetId(fmt.Sprintf("cloud-router-%d-ntp", routerID))
	return diags
}
