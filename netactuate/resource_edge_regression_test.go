package netactuate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

func edgeData(t *testing.T, r *schema.Resource, state map[string]string, config map[string]interface{}) *schema.ResourceData {
	t.Helper()
	diff, err := edgePlan(r, state, config)
	if err != nil {
		t.Fatal(err)
	}
	diff.RawConfig = edgeConfigValue(config)
	d, err := schema.InternalMap(r.Schema).Data(&terraform.InstanceState{ID: "1/2", Attributes: state}, diff)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestEdgeStorageCapacityPlan(t *testing.T) {
	for name, makeResource := range map[string]func() *schema.Resource{"volume": resourceStorageBlockVolume, "bucket": resourceStorageBucket, "object": resourceStorageObjectStore, "namespace": resourceStorageBlockNamespace} {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				name      string
				capacity  interface{}
				location  int
				scaling   bool
				wantError bool
			}{
				{"shrink", 5, 1, false, true}, {"grow", 20, 1, false, false}, {"unknown", "74D93920-ED26-11E3-AC10-0800200C9A66", 1, false, false}, {"location replacement", 5, 2, false, false}, {"autoscale", 5, 1, true, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					r := makeResource()
					if tc.scaling && name == "volume" {
						return
					}
					state := map[string]string{"label": "example", "location_id": "1", "capacity": "10", "total_capacity_gb": "10"}
					config := map[string]interface{}{"label": "example", "location_id": tc.location, "capacity": tc.capacity}
					if tc.scaling {
						config["enable_auto_scaling"] = true
					}
					diff, err := edgePlan(r, state, config)
					if tc.wantError {
						if err == nil || !strings.Contains(err.Error(), "10 GB to 5 GB") || !strings.Contains(err.Error(), "can't be reduced") {
							t.Fatalf("expected shrink error, got %v", err)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if tc.name == "grow" || tc.name == "unknown" {
						if v := diff.Attributes["total_capacity_gb"]; v == nil || !v.NewComputed {
							t.Fatalf("total capacity must be unknown: %#v", diff.Attributes)
						}
					}
					if tc.location == 1 && diff.RequiresNew() {
						t.Fatal("capacity must not force replacement")
					}
				})
			}
			r := makeResource()
			if _, err := r.SimpleDiff(context.Background(), nil, terraform.NewResourceConfigRaw(map[string]interface{}{"label": "example", "location_id": 1, "capacity": 5}), nil); err != nil {
				t.Fatalf("create: %v", err)
			}
		})
	}
}

func TestEdgeStorageCapacityRead(t *testing.T) {
	for _, makeResource := range []func() *schema.Resource{resourceStorageBlockVolume, resourceStorageBucket, resourceStorageObjectStore, resourceStorageBlockNamespace} {
		for _, tc := range []struct {
			requested *int
			total     int
			auto      bool
			want      int
		}{{nil, 20, false, 20}, {nil, 20, true, 10}, {edgeInt(15), 20, true, 15}} {
			d := schema.TestResourceDataRaw(t, makeResource().Schema, map[string]interface{}{"capacity": 10})
			var diags diag.Diagnostics
			setStorageCapacity(gona.V3Capacity{RequestedGB: tc.requested, TotalGB: tc.total, AutoScaling: tc.auto}, d, &diags)
			if diags.HasError() || d.Get("capacity") != tc.want {
				t.Fatalf("capacity = %v, want %d: %v", d.Get("capacity"), tc.want, diags)
			}
		}
	}
}
func edgeInt(v int) *int { return &v }

func TestEdgeRouterPlanRules(t *testing.T) {
	if !resourceRouterIPSec().Validate(terraform.NewResourceConfigRaw(map[string]interface{}{"router_id": 1, "ike_dead_peer_detection_action": "hold"})).HasError() {
		t.Fatal("hold must be rejected")
	}
	diff, err := edgePlan(resourceRouterVRFInterface(), map[string]string{"router_id": "1", "vrf_id": "2", "type": "dummy", "name": "example"}, map[string]interface{}{"router_id": 1, "vrf_id": 2, "type": "loopback", "name": "example"})
	if err != nil || !diff.RequiresNew() {
		t.Fatalf("type change must replace: %v %v", diff, err)
	}
	cfg := map[string]interface{}{"router_id": 1, "vrf_id": 2, "ip_version": 4, "protocol": "TCP", "match_public_interface": true, "match_network": "10.0.0.0/24", "translation_network": "192.0.2.1/32", "match_port_start": 80, "match_port_end": 80}
	if _, err := edgePlan(resourceRouterVRFSNATRule(), nil, cfg); err != nil {
		t.Fatalf("TCP match without translation ports: %v", err)
	}
	for _, remote := range []string{"", "203.0.113.5:51820"} {
		state := wireguardPeerState()
		state["remote"] = remote
		cfg := wireguardPeerConfig(map[string]interface{}{"remote": remote, "allowed_ips": []interface{}{map[string]interface{}{"network": "10.9.0.3/32"}}})
		diff, err := edgePlan(resourceRouterVRFInterfaceWireguardPeer(), state, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if diff.RequiresNew() != (remote != "") {
			t.Fatalf("remote %q replacement = %t", remote, diff.RequiresNew())
		}
		if remote != "" && !diff.Attributes["allowed_ips.0.network"].RequiresNew {
			t.Fatal("changed network must carry ForceNew")
		}
		cfg["allowed_ips"] = []interface{}{map[string]interface{}{"network": "74D93920-ED26-11E3-AC10-0800200C9A66"}}
		if _, err := edgePlan(resourceRouterVRFInterfaceWireguardPeer(), state, cfg); err != nil {
			t.Fatalf("unknown network: %v", err)
		}
	}
}

func TestEdgeBindingLifecycle(t *testing.T) {
	for _, mode := range []string{"attached", "already attached", "missing", "missing set", "detach failed gone", "detach failed present"} {
		t.Run(mode, func(t *testing.T) {
			writes := []string{}
			entry := map[string]interface{}{"id": 9, "mbpkgid": 1, "firewall_set_id": 2, "interface_id": 3, "set_priority": 4, "hostname": "example.com"}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					writes = append(writes, r.URL.Path)
				}
				if strings.Contains(r.URL.Path, "/attach") {
					if mode == "already attached" {
						w.WriteHeader(400)
						io.WriteString(w, `{"message":"already attached to the firewall set"}`)
						return
					}
					json.NewEncoder(w).Encode(envelope([]interface{}{entry}))
					return
				}
				if strings.Contains(r.URL.Path, "/detach/") {
					if strings.HasPrefix(mode, "detach failed") {
						w.WriteHeader(500)
						return
					}
					json.NewEncoder(w).Encode(envelope(nil))
					return
				}
				if r.URL.Path != "/firewall/sets/2/vm-list" {
					t.Errorf("unexpected endpoint %s", r.URL.Path)
					w.WriteHeader(404)
					return
				}
				if mode == "missing set" {
					w.WriteHeader(404)
					return
				}
				entries := []interface{}{entry}
				if mode == "missing" || mode == "detach failed gone" {
					entries = nil
				}
				json.NewEncoder(w).Encode(envelope(entries))
			}))
			defer srv.Close()
			clients := &ProviderClients{V2: gona.NewClientCustom("test-key", srv.URL+"/")}
			r := resourceCloudFirewallSetBinding()
			d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{"mbpkgid": 1, "firewall_set_id": 2, "interface_id": 7, "set_priority": 8, "raw_json": "saved"})
			d.SetId("1/2")
			if mode == "attached" || mode == "already attached" {
				if diags := resourceCloudFirewallSetBindingCreate(context.Background(), d, clients); diags.HasError() {
					t.Fatal(diags)
				}
				var raw map[string]interface{}
				if err := json.Unmarshal([]byte(d.Get("raw_json").(string)), &raw); err != nil || raw["mbpkgid"] != float64(1) || raw["interface_id"] != float64(3) {
					t.Fatalf("raw JSON %v: %v", raw, err)
				}
				saved := d.Get("raw_json")
				if diags := resourceCloudFirewallSetBindingRead(context.Background(), d, clients); diags.HasError() {
					t.Fatal(diags)
				}
				if d.Id() != "1/2" || d.Get("interface_id") != 7 || d.Get("set_priority") != 8 || d.Get("raw_json") != saved {
					t.Fatalf("read changed existing state: %v", d.State())
				}
			} else if strings.HasPrefix(mode, "detach failed") {
				diags := resourceCloudFirewallSetBindingDelete(context.Background(), d, clients)
				if diags.HasError() != (mode == "detach failed present") {
					t.Fatalf("detach: %v", diags)
				}
			} else {
				if diags := resourceCloudFirewallSetBindingRead(context.Background(), d, clients); diags.HasError() || d.Id() != "" {
					t.Fatalf("missing read: %s %v", d.Id(), diags)
				}
			}
			imported := schema.TestResourceDataRaw(t, r.Schema, nil)
			imported.SetId("1/2")
			_, err := resourceCloudFirewallSetBindingImport(context.Background(), imported, clients)
			absent := mode == "missing" || mode == "missing set" || mode == "detach failed gone"
			if (err != nil) != absent {
				t.Fatalf("import error %v, absent %t", err, absent)
			}
			if !absent && imported.Get("interface_id") != 3 {
				t.Fatalf("import interface = %v", imported.Get("interface_id"))
			}
			if mode == "attached" {
				if diags := resourceCloudFirewallSetBindingDelete(context.Background(), d, clients); diags.HasError() {
					t.Fatal(diags)
				}
				if len(writes) != 2 {
					t.Fatalf("writes %v", writes)
				}
			}
		})
	}
}

func TestEdgeSNATImport(t *testing.T) {
	for _, tc := range []struct {
		id      string
		found   int
		wantErr bool
	}{{"1/2", 4, false}, {"1/2", 6, false}, {"1/2", 0, true}, {"1/2/6", 6, false}, {"1/2/5", 0, true}, {"1/2/4/6", 0, true}} {
		t.Run(fmt.Sprintf("%s found %d", tc.id, tc.found), func(t *testing.T) {
			calls := []string{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.URL.Path)
				data := "[]"
				if strings.HasSuffix(r.URL.Path, fmt.Sprintf("ipv%d", tc.found)) {
					data = fmt.Sprintf(`[{"snatRuleId":2,"ipVersion":%d}]`, tc.found)
				}
				io.WriteString(w, `{"code":200,"data":`+data+`}`)
			}))
			defer srv.Close()
			d := schema.TestResourceDataRaw(t, resourceVPCGatewaySNATRule().Schema, nil)
			d.SetId(tc.id)
			_, err := resourceVPCGatewaySNATRuleImport(context.Background(), d, &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)})
			if (err != nil) != tc.wantErr {
				t.Fatalf("import: %v", err)
			}
			if err == nil && (d.Id() != "1/2" || d.Get("ip_version") != tc.found) {
				t.Fatalf("state %s version %v", d.Id(), d.Get("ip_version"))
			}
			if tc.id == "1/2" && (len(calls) == 0 || !strings.HasSuffix(calls[0], "ipv4")) {
				t.Fatalf("lookup order %v", calls)
			}
		})
	}
}

func TestEdgeGatewayNetworkPlanAndUpdate(t *testing.T) {
	r := resourceVPCGatewayFirewallRule()
	for _, old := range []string{"", "0.0.0.0/0", "::/0", "10.0.0.0/24"} {
		for _, next := range []string{"", "0.0.0.0/0", "::/0"} {
			state := map[string]string{"vpc_id": "1", "ip_version": "4", "direction": "inbound", "network": old}
			cfg := map[string]interface{}{"vpc_id": 1, "ip_version": 4, "direction": "inbound"}
			if next != "" {
				cfg["network"] = next
			}
			diff, err := edgePlan(r, state, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if diff.Empty() != (old != "10.0.0.0/24") {
				t.Fatalf("%s to %s: %#v", old, next, diff.Attributes)
			}
		}
	}
	for _, version := range []int{4, 6} {
		for _, reset := range []bool{true, false} {
			t.Run(fmt.Sprintf("v%d reset %t", version, reset), func(t *testing.T) {
				want := "0.0.0.0/0"
				if version == 6 {
					want = "::/0"
				}
				var body map[string]interface{}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if req.Method == http.MethodPatch {
						json.NewDecoder(req.Body).Decode(&body)
					}
					if req.Method == http.MethodGet {
						fmt.Fprintf(w, `{"code":200,"data":[{"firewallRuleId":2,"ipVersion":%d,"direction":"inbound","network":%q,"description":"example"}]}`, version, want)
						return
					}
					io.WriteString(w, `{"code":200,"data":{}}`)
				}))
				defer srv.Close()
				old := want
				if reset {
					old = "10.0.0.0/24"
				}
				d := edgeData(t, r, map[string]string{"vpc_id": "1", "ip_version": fmt.Sprint(version), "direction": "inbound", "network": old}, map[string]interface{}{"vpc_id": 1, "ip_version": version, "direction": "inbound", "description": "example"})
				if diags := resourceVPCGatewayFirewallRuleUpdate(context.Background(), d, &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}); diags.HasError() {
					t.Fatal(diags)
				}
				if reset {
					if body["network"] != want {
						t.Fatalf("network reset %v", body)
					}
				} else if _, ok := body["network"]; ok {
					t.Fatalf("unrelated edit changed network: %v", body)
				}
			})
		}
	}
}

func TestEdgeFirewallSyncOnlyUpdate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected API call %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
	}))
	defer srv.Close()
	r := resourceFirewallRule()
	cfg := map[string]interface{}{"firewall_set_id": 1, "ip_version": "IPv4", "action": "ACCEPT", "enabled": true, "sync_after_publish": true}
	state := map[string]string{"firewall_set_id": "1", "ip_version": "IPv4", "direction": "IN", "action": "ACCEPT", "enabled": "true", "sync_after_publish": "false"}
	d := edgeData(t, r, state, cfg)
	if diags := resourceFirewallRuleUpdate(context.Background(), d, &ProviderClients{V2: gona.NewClientCustom("test-key", srv.URL+"/")}); diags.HasError() {
		t.Fatal(diags)
	}
}

func TestEdgeFirewallSyncActions(t *testing.T) {
	for _, operation := range []string{"create", "update", "delete"} {
		for _, mode := range []string{"omitted", "true", "false"} {
			t.Run(operation+"/"+mode, func(t *testing.T) {
				syncs := 0
				rule := map[string]interface{}{"id": 2, "ip_version": "IPv4", "direction": "IN", "action": "ACCEPT", "enabled": true, "rule_priority": 1, "admin_comment": "example", "match_criteria": map[string]interface{}{}}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var result interface{}
					switch r.URL.Path {
					case "/firewall/sets/1":
						result = map[string]interface{}{"id": 1, "draft_firewall_set_id": 3}
					case "/firewall/sets/3/rules":
						if r.Method == http.MethodPost {
							json.NewDecoder(r.Body).Decode(&rule)
							rule["id"] = 2
							rule["rule_priority"] = 1
							result = rule
						} else {
							result = []interface{}{rule}
						}
					case "/firewall/3/2":
						json.NewDecoder(r.Body).Decode(&rule)
						rule["id"] = 2
						rule["rule_priority"] = 1
						result = rule
					case "/firewall/3/rules/2", "/firewall/sets/publish-draft/3":
						result = map[string]interface{}{"id": 1}
					case "/firewall/sets/1/rules":
						result = []interface{}{rule}
					case "/firewall/sets/1/rules/2":
						result = rule
					case "/firewall/sets/1/vm/sync-all":
						syncs++
						result = map[string]interface{}{}
					default:
						t.Errorf("unexpected endpoint %s", r.URL.Path)
						w.WriteHeader(404)
						return
					}
					json.NewEncoder(w).Encode(envelope(result))
				}))
				defer srv.Close()
				cfg := map[string]interface{}{"firewall_set_id": 1, "ip_version": "IPv4", "action": "ACCEPT", "enabled": true, "admin_comment": "example"}
				if mode != "omitted" {
					cfg["sync_after_publish"] = mode == "true"
				}
				state := map[string]string{"firewall_set_id": "1", "rule_id": "2", "ip_version": "IPv4", "direction": "IN", "action": "ACCEPT", "enabled": "true", "admin_comment": "old", "rule_priority": "1", "sync_after_publish": "true"}
				d := edgeData(t, resourceFirewallRule(), state, cfg)
				clients := &ProviderClients{V2: gona.NewClientCustom("test-key", srv.URL+"/")}
				var diags diag.Diagnostics
				switch operation {
				case "create":
					diags = resourceFirewallRuleCreate(context.Background(), d, clients)
				case "update":
					diags = resourceFirewallRuleUpdate(context.Background(), d, clients)
				case "delete":
					diags = resourceFirewallRuleDelete(context.Background(), d, clients)
				}
				if diags.HasError() {
					t.Fatal(diags)
				}
				want := 0
				if operation != "delete" && mode == "true" {
					want = 1
				}
				if syncs != want {
					t.Fatalf("sync calls %d, want %d", syncs, want)
				}
			})
		}
	}
}

func TestEdgeBindingReadPreservesZeroState(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(envelope([]interface{}{map[string]interface{}{"mbpkgid": 1, "interface_id": 3, "set_priority": 4}}))
	}))
	defer srv.Close()
	d := resourceCloudFirewallSetBinding().Data(&terraform.InstanceState{ID: "1/2", Attributes: map[string]string{"mbpkgid": "1", "firewall_set_id": "2", "interface_id": "0", "set_priority": "0", "raw_json": "saved"}})
	if diags := resourceCloudFirewallSetBindingRead(context.Background(), d, &ProviderClients{V2: gona.NewClientCustom("test-key", srv.URL+"/")}); diags.HasError() {
		t.Fatal(diags)
	}
	if d.Get("interface_id") != 0 || d.Get("set_priority") != 0 || d.Get("raw_json") != "saved" {
		t.Fatalf("existing state changed: %v", d.State())
	}
}

func TestEdgeWireguardKnownChangeBesideUnknown(t *testing.T) {
	state := wireguardPeerState()
	state["remote"] = "203.0.113.5:51820"
	state["allowed_ips.#"] = "2"
	state["allowed_ips.1.network"] = "10.9.0.4/32"
	cfg := wireguardPeerConfig(map[string]interface{}{"remote": "203.0.113.5:51820", "allowed_ips": []interface{}{map[string]interface{}{"network": "10.9.0.3/32"}, map[string]interface{}{"network": "74D93920-ED26-11E3-AC10-0800200C9A66"}}})
	diff, err := edgePlan(resourceRouterVRFInterfaceWireguardPeer(), state, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if attr := diff.Attributes["allowed_ips.0.network"]; attr == nil || !attr.RequiresNew {
		t.Fatalf("known network change must replace: %#v", diff.Attributes)
	}
	if attr := diff.Attributes["allowed_ips.1.network"]; attr == nil || !attr.RequiresNew {
		t.Fatalf("a network not known until apply must replace: %#v", diff.Attributes)
	}
}
