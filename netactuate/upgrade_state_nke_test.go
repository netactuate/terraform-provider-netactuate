package netactuate

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestUpgradeStateNKEV0413NoChanges(t *testing.T) {
	storageState := map[string]interface{}{
		"cluster_id": 42, "block_namespace_id": 7, "storage_integration_id": 8,
		"storage_class_name": "example", "make_default": true, "reclaim_policy": "Delete", "capacity": 100,
		"pool_label": "", "enable_auto_scaling": false, "version": "1.0", "channel": "stable",
		"state": "ready", "display_name": "Storage", "update_available": false, "installed_on": "2026-01-01", "volume_snapshot_class_name": "example-snapshot",
	}
	storageAll := map[string]interface{}{}
	for _, key := range []string{"cluster_id", "block_namespace_id", "storage_class_name", "make_default", "reclaim_policy", "capacity", "pool_label", "enable_auto_scaling", "version", "channel"} {
		storageAll[key] = storageState[key]
	}
	dnsConfig := map[string]interface{}{"cluster_id": 42, "zone": "example.com", "mode": "full-zone", "version": "1.0", "channel": "stable"}
	clusterConfig := map[string]interface{}{"name": "example", "version": "1.30.1", "minimum_nodes": 1, "maximum_nodes": 3, "plan": "example", "contract_id": 1, "location_id": 1}
	workerConfig := map[string]interface{}{"cluster_id": 42, "worker_node_id": 7, "label": "example", "tag_ids": []interface{}{1, 2}}
	cases := []struct {
		name                    string
		r                       *schema.Resource
		id                      string
		state, config, computed map[string]interface{}
	}{
		{name: "storage omitted", r: resourceNKEStorageAddon(), id: "42/storage", state: storageState, config: map[string]interface{}{"cluster_id": 42}},
		{name: "storage all", r: resourceNKEStorageAddon(), id: "42/storage", state: storageState, config: storageAll},
		{name: "DNS", r: resourceNKEDNSAddon(), id: "42/netactuate-dns", state: dnsConfig, config: dnsConfig, computed: map[string]interface{}{"dns_zone_id": 7, "state": "ready", "display_name": "DNS", "installed_on": "2026-01-01", "update_available": false}},
		{name: "cluster", r: resourceNKECluster(), id: "42", state: clusterConfig, config: clusterConfig, computed: map[string]interface{}{"cluster_id": 42, "network_mode": "edge", "pod_egress_mode": "snat", "pod_cidr": "10.0.0.0/16", "service_cidr": "10.1.0.0/16", "pod_network": "10.0.0.0/16", "service_network": "10.1.0.0/16", "node_limit": 100, "pod_network_prefix": 16, "service_network_prefix": 16, "status": "Healthy", "api_url": "https://example.com", "package_id": 1, "location": "example", "high_availability": false}},
		{name: "worker", r: resourceNKEWorkerNode(), id: "42/7", state: workerConfig, config: workerConfig, computed: map[string]interface{}{"name": "example", "status_ready": true, "public_ip_address": "192.0.2.7", "private_ip_address": "10.0.0.7", "private_nic_state": "applied", "package_id": 1, "package_name": "example", "location_id": 1, "location_name": "example"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]interface{}{}
			for k, v := range tc.state {
				values[k] = v
			}
			for k, v := range tc.computed {
				values[k] = v
			}
			prior := schema.TestResourceDataRaw(t, tc.r.Schema, values)
			prior.SetId(tc.id)
			state := prior.State()
			config := terraform.NewResourceConfigRaw(tc.config)
			state.RawConfig = nkeRawConfig(t, config.Raw)
			diff, err := tc.r.SimpleDiff(context.Background(), state, config, nil)
			if err != nil {
				t.Fatal(err)
			}
			if diff != nil && !diff.Empty() {
				t.Fatalf("v0.4.13 state plans changes: %#v", diff)
			}
		})
	}
}

func TestStorageExplicitFalsePlansChange(t *testing.T) {
	r := resourceNKEStorageAddon()
	prior := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{"cluster_id": 42, "make_default": true, "storage_class_name": "example"})
	prior.SetId("42/storage")
	state := prior.State()
	config := terraform.NewResourceConfigRaw(map[string]interface{}{"cluster_id": 42, "make_default": false})
	state.RawConfig = nkeRawConfig(t, config.Raw)
	diff, err := r.SimpleDiff(context.Background(), state, config, nil)
	if err != nil {
		t.Fatal(err)
	}
	if diff == nil || diff.Attributes["make_default"] == nil || diff.Attributes["make_default"].New != "false" {
		t.Fatalf("explicit false missing from plan: %#v", diff)
	}
	if diff.RequiresNew() {
		t.Fatal("default change replaces addon")
	}
}

func TestStorageClassChangeReplacesAddon(t *testing.T) {
	r := resourceNKEStorageAddon()
	prior := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{"cluster_id": 42, "storage_class_name": "example"})
	prior.SetId("42/storage")
	state := prior.State()
	config := terraform.NewResourceConfigRaw(map[string]interface{}{"cluster_id": 42, "storage_class_name": "new"})
	state.RawConfig = nkeRawConfig(t, config.Raw)
	diff, err := r.SimpleDiff(context.Background(), state, config, nil)
	if err != nil {
		t.Fatal(err)
	}
	if diff == nil || !diff.RequiresNew() {
		t.Fatalf("class change must replace addon: %#v", diff)
	}
}

func TestDNSAddonZoneAndModeUpdatesRemainInPlace(t *testing.T) {
	r := resourceNKEDNSAddon()
	for _, key := range []string{"zone", "mode"} {
		old := map[string]interface{}{"cluster_id": 42, "zone": "example.com", "mode": "full-zone"}
		prior := schema.TestResourceDataRaw(t, r.Schema, old)
		prior.SetId("42/netactuate-dns")
		state := prior.State()
		old[key] = map[string]string{"zone": "new.example.com", "mode": "subzone"}[key]
		config := terraform.NewResourceConfigRaw(old)
		state.RawConfig = nkeRawConfig(t, old)
		diff, err := r.SimpleDiff(context.Background(), state, config, nil)
		if err != nil {
			t.Fatal(err)
		}
		if diff == nil || diff.Empty() || diff.RequiresNew() {
			t.Fatalf("%s change must update in place: %#v", key, diff)
		}
	}
}

func TestNKEPoolStablePrivateIPPlans(t *testing.T) {
	for _, tc := range []struct {
		name              string
		prior, configured interface{}
		replace           bool
	}{
		{"legacy omitted", nil, nil, false}, {"refreshed false omitted", false, nil, false}, {"refreshed true omitted", true, nil, false},
		{"true to false", true, false, true}, {"false to true", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := resourceNKENodePool()
			config := map[string]interface{}{"cluster_id": 1, "name": "example", "type": "managed", "package_id": 2}
			prior := schema.TestResourceDataRaw(t, r.Schema, config)
			prior.SetId("1/2")
			for key, value := range map[string]interface{}{"labels": map[string]interface{}{}, "taints": []interface{}{}, "autoscaling": []interface{}{map[string]interface{}{"enabled": false, "minimum_nodes": 0, "maximum_nodes": 0}}, "desired_nodes": 0, "total_worker_nodes": 0, "ready_worker_nodes": 0} {
				if err := prior.Set(key, value); err != nil {
					t.Fatal(err)
				}
			}
			if tc.prior != nil {
				if err := prior.Set("stable_private_ip", tc.prior); err != nil {
					t.Fatal(err)
				}
			}
			state := prior.State()
			if tc.prior == nil {
				delete(state.Attributes, "stable_private_ip")
			}
			if tc.configured != nil {
				config["stable_private_ip"] = tc.configured
			}
			state.RawConfig = nkeRawConfig(t, config)
			diff, err := r.SimpleDiff(context.Background(), state, terraform.NewResourceConfigRaw(config), nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.replace {
				if diff == nil || !diff.RequiresNew() {
					t.Fatalf("expected replacement: %#v", diff)
				}
			} else if diff != nil && (!diff.Empty() || diff.RequiresNew()) {
				t.Fatalf("unexpected diff: %#v", diff)
			}
		})
	}
}
