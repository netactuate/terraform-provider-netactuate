package netactuate

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func edgeConfigValue(v interface{}) cty.Value {
	switch v := v.(type) {
	case string:
		return cty.StringVal(v)
	case int:
		return cty.NumberIntVal(int64(v))
	case bool:
		return cty.BoolVal(v)
	case map[string]interface{}:
		values := map[string]cty.Value{}
		for k, v := range v {
			values[k] = edgeConfigValue(v)
		}
		return cty.ObjectVal(values)
	case []interface{}:
		values := []cty.Value{}
		for _, v := range v {
			values = append(values, edgeConfigValue(v))
		}
		return cty.TupleVal(values)
	default:
		panic(fmt.Sprintf("unsupported config value %T", v))
	}
}

func edgePlan(r *schema.Resource, state map[string]string, config map[string]interface{}) (*terraform.InstanceDiff, error) {
	prior := &terraform.InstanceState{ID: "1", Attributes: state, RawConfig: edgeConfigValue(config)}
	return r.SimpleDiff(context.Background(), prior, terraform.NewResourceConfigRaw(config), nil)
}

func TestUpgradeStateEdge(t *testing.T) {
	type planCase struct {
		name     string
		resource string
		state    map[string]string
		config   map[string]interface{}
	}
	cases := []planCase{
		{"binding omitted interface", "netactuate_cloud_firewall_set_binding", map[string]string{"mbpkgid": "1", "firewall_set_id": "2", "interface_id": "0", "set_priority": "0", "raw_json": "{}"}, map[string]interface{}{"mbpkgid": 1, "firewall_set_id": 2}},
		{"binding interface", "netactuate_cloud_firewall_set_binding", map[string]string{"mbpkgid": "1", "firewall_set_id": "2", "interface_id": "3", "set_priority": "0", "raw_json": "{}"}, map[string]interface{}{"mbpkgid": 1, "firewall_set_id": 2, "interface_id": 3}},
		{"gateway SNAT", "netactuate_vpc_gateway_snat_rule", map[string]string{"vpc_id": "1", "rule_id": "2", "ip_version": "4", "match_internal_cidr": "0.0.0.0/0", "translation_address_start": "192.0.2.1", "translation_address_end": "192.0.2.1"}, map[string]interface{}{"vpc_id": 1, "ip_version": 4}},
		{"gateway firewall", "netactuate_vpc_gateway_firewall_rule", map[string]string{"vpc_id": "1", "rule_id": "2", "ip_version": "4", "direction": "inbound", "network": "0.0.0.0/0"}, map[string]interface{}{"vpc_id": 1, "ip_version": 4, "direction": "inbound"}},
		{"router IPsec", "netactuate_router_ipsec", routerIPSecStateV049(), routerIPSecConfig(109, nil)},
		{"router interface", "netactuate_router_vrf_interface", map[string]string{"router_id": "1", "vrf_id": "2", "type": "dummy", "name": "example"}, map[string]interface{}{"router_id": 1, "vrf_id": 2, "type": "dummy", "name": "example"}},
		{"wireguard peer", "netactuate_router_vrf_interface_wireguard_peer", wireguardPeerState(), wireguardPeerConfig(nil)},
		{"router SNAT", "netactuate_router_vrf_snat_rule", map[string]string{"router_id": "1", "vrf_id": "2", "ip_version": "4", "ip_version_computed": "4", "protocol": "TCP", "match_public_interface": "true", "match_network": "10.0.0.0/24", "translation_network": "192.0.2.1/32"}, map[string]interface{}{"router_id": 1, "vrf_id": 2, "ip_version": 4, "protocol": "TCP", "match_public_interface": true, "match_network": "10.0.0.0/24", "translation_network": "192.0.2.1/32"}},
	}
	for _, mode := range []string{"omitted", "true", "false"} {
		config := map[string]interface{}{"firewall_set_id": 1, "ip_version": "IPv4", "action": "ACCEPT", "enabled": true}
		state := map[string]string{"firewall_set_id": "1", "rule_id": "2", "ip_version": "IPv4", "direction": "IN", "action": "ACCEPT", "enabled": "true", "sync_after_publish": "true"}
		if mode != "omitted" {
			config["sync_after_publish"] = mode == "true"
			state["sync_after_publish"] = mode
		}
		cases = append(cases, planCase{"firewall sync " + mode, "netactuate_firewall_rule", state, config})
	}
	for _, kind := range []string{"block_volume", "bucket", "object_store", "block_namespace"} {
		for _, capacity := range []bool{false, true} {
			state := map[string]string{"label": "example", "location_id": "1", "capacity": "10", "total_capacity_gb": "10", "endpoints.#": "1", "endpoints.0": "https://example.com", "enable_auto_scaling": "false"}
			if kind == "bucket" {
				state["private"] = "false"
			}
			if kind == "block_volume" {
				delete(state, "enable_auto_scaling")
			}
			config := map[string]interface{}{"label": "example", "location_id": 1}
			if capacity {
				config["capacity"] = 10
			}
			cases = append(cases, planCase{fmt.Sprintf("storage %s capacity %t", kind, capacity), "netactuate_storage_" + kind, state, config})
		}
	}
	provider := Provider()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := provider.ResourcesMap[tc.resource]
			if r == nil {
				t.Fatalf("resource %s missing", tc.resource)
			}
			diff, err := edgePlan(r, tc.state, tc.config)
			if err != nil {
				t.Fatal(err)
			}
			if !diff.Empty() {
				t.Fatalf("unexpected upgrade plan: %#v", diff.Attributes)
			}
		})
	}
}
