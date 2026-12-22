package netactuate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/go-cty/cty"
	ctyjson "github.com/hashicorp/go-cty/cty/json"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

func fastNKEPoll(t *testing.T) {
	t.Helper()
	old := drop2PollInterval
	drop2PollInterval = time.Millisecond
	t.Cleanup(func() { drop2PollInterval = old })
}
func nkeTestClient(t *testing.T, handler http.HandlerFunc) *ProviderClients {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &ProviderClients{V3: gona.NewV3Client("example", server.URL)}
}
func nkeReply(w http.ResponseWriter, data interface{}) {
	json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "data": data})
}
func nkeNotFound(w http.ResponseWriter) {
	w.WriteHeader(404)
	fmt.Fprint(w, `{"code":404,"data":{"message":"not found"}}`)
}
func nkeDiffData(t *testing.T, r *schema.Resource, old, config map[string]interface{}, id string) *schema.ResourceData {
	t.Helper()
	prior := schema.TestResourceDataRaw(t, r.Schema, old)
	prior.SetId("prior")
	state := prior.State()
	state.ID = id
	raw := terraform.NewResourceConfigRaw(config)
	state.RawConfig = nkeRawConfig(t, config)
	diff, err := r.SimpleDiff(context.Background(), state, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	d, err := schema.InternalMap(r.Schema).Data(state, diff)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
func TestDrop2WaitContextDetails(t *testing.T) {
	fastNKEPoll(t)
	for _, cancel := range []bool{false, true} {
		ctx, stop := context.WithCancel(context.Background())
		count := 0
		err := drop2Wait(ctx, 5*time.Millisecond, "subnet", "42", func() (bool, string, string, error) {
			count++
			if cancel {
				stop()
			}
			return false, "pending", "allocating", nil
		})
		stop()
		want := context.DeadlineExceeded
		if cancel {
			want = context.Canceled
		}
		if !errors.Is(err, want) {
			t.Fatalf("want %v: %v", want, err)
		}
		for _, text := range []string{"subnet", "42", "pending", "allocating"} {
			if !strings.Contains(err.Error(), text) {
				t.Fatalf("missing %q: %v", text, err)
			}
		}
		if count == 0 {
			t.Fatal("no observation")
		}
	}
}
func TestDNSAddonReadZones(t *testing.T) {
	for _, tc := range []struct {
		name, desired, want, mode string
		zones                     []gona.NKEDNSAddonZone
		id                        int
	}{
		{name: "missing", desired: "missing.example.com", want: "example.com", mode: "full-zone", zones: []gona.NKEDNSAddonZone{{DNSZoneID: 7, Zone: "example.com", Mode: "full-zone"}}, id: 7},
		{name: "equivalent", desired: "EXAMPLE.com.", want: "EXAMPLE.com.", mode: "subzone", zones: []gona.NKEDNSAddonZone{{DNSZoneID: 7, Zone: "example.com", Mode: "subzone"}}, id: 7},
		{name: "empty", desired: "example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := nkeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				nkeReply(w, gona.NKEAddon{Config: gona.NKEAddonReadConfig{Zones: tc.zones}})
			})
			d := schema.TestResourceDataRaw(t, resourceNKEDNSAddon().Schema, map[string]interface{}{"cluster_id": 42, "zone": tc.desired})
			d.SetId("42/netactuate-dns")
			if diags := resourceNKEDNSAddonRead(context.Background(), d, c); diags.HasError() {
				t.Fatal(diags)
			}
			if d.Get("zone") != tc.want || d.Get("mode") != tc.mode || d.Get("dns_zone_id") != tc.id {
				t.Fatalf("zone=%v mode=%v id=%v", d.Get("zone"), d.Get("mode"), d.Get("dns_zone_id"))
			}
		})
	}
}
func TestDNSAddonWaitAndUpdateBody(t *testing.T) {
	fastNKEPoll(t)
	for _, key := range []string{"zone", "mode", "version", "channel"} {
		t.Run(key, func(t *testing.T) {
			old := map[string]interface{}{"cluster_id": 42, "zone": "example.com", "mode": "full-zone", "version": "1", "channel": "stable"}
			config := map[string]interface{}{}
			for k, v := range old {
				config[k] = v
			}
			config[key] = map[string]string{"zone": "new.example.com", "mode": "subzone", "version": "2", "channel": "testing"}[key]
			gets := 0
			var body map[string]interface{}
			c := nkeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPatch {
					json.NewDecoder(r.Body).Decode(&body)
					nkeReply(w, gona.NKEAddon{})
					return
				}
				gets++
				zone, mode := old["zone"].(string), old["mode"].(string)
				if gets > 1 {
					zone, mode = config["zone"].(string), config["mode"].(string)
				}
				nkeReply(w, gona.NKEAddon{Config: gona.NKEAddonReadConfig{Zones: []gona.NKEDNSAddonZone{{Zone: zone, Mode: mode}}}})
			})
			d := nkeDiffData(t, resourceNKEDNSAddon(), old, config, "42/netactuate-dns")
			if diags := resourceNKEDNSAddonUpdate(context.Background(), d, c); diags.HasError() {
				t.Fatal(diags)
			}
			want := map[string]interface{}{}
			if key == "zone" || key == "mode" {
				want["config"] = map[string]interface{}{"zone": config["zone"], "mode": config["mode"]}
			} else {
				want[key] = config[key]
			}
			if !reflect.DeepEqual(body, want) {
				t.Fatalf("body=%v want=%v", body, want)
			}
			if (key == "zone" || key == "mode") && gets < 3 {
				t.Fatalf("did not wait: gets=%d", gets)
			}
		})
	}
}
func TestAddonCreateRetriesAndDeleteWaits(t *testing.T) {
	fastNKEPoll(t)
	for _, storage := range []bool{false, true} {
		t.Run(fmt.Sprint(storage), func(t *testing.T) {
			r := resourceNKEDNSAddon()
			addonType := nkeDNSAddonType
			if storage {
				r = resourceNKEStorageAddon()
				addonType = nkeStorageAddonType
			}
			posts, gets, deletes := 0, 0, 0
			c := nkeTestClient(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.Method {
				case http.MethodPost:
					posts++
					if posts == 1 {
						w.WriteHeader(400)
						fmt.Fprint(w, `{"code":400,"data":{"message":"still being removed"}}`)
						return
					}
				case http.MethodDelete:
					deletes++
				case http.MethodGet:
					gets++
					if deletes > 0 && gets > 4 {
						nkeNotFound(w)
						return
					}
				}
				nkeReply(w, gona.NKEAddon{Config: gona.NKEAddonReadConfig{Zones: []gona.NKEDNSAddonZone{{Zone: "example.com"}}, Integrations: []gona.NKEStorageAddonIntegration{{StorageClassName: "example"}}}})
			})
			raw := map[string]interface{}{"cluster_id": 42}
			if !storage {
				raw["zone"] = "example.com"
			}
			d := schema.TestResourceDataRaw(t, r.Schema, raw)
			if diags := r.CreateContext(context.Background(), d, c); diags.HasError() {
				t.Fatal(diags)
			}
			if posts != 2 {
				t.Fatalf("posts=%d", posts)
			}
			if d.Id() != nkeAddonStateID(42, addonType) {
				t.Fatal(d.Id())
			}
			if diags := r.DeleteContext(context.Background(), d, c); diags.HasError() {
				t.Fatal(diags)
			}
			if gets < 5 || deletes != 1 || d.Id() != "" {
				t.Fatalf("gets=%d deletes=%d id=%q", gets, deletes, d.Id())
			}
		})
	}
}
func TestAddonCreateOtherErrorReturnsImmediately(t *testing.T) {
	fastNKEPoll(t)
	for _, r := range []*schema.Resource{resourceNKEDNSAddon(), resourceNKEStorageAddon()} {
		posts := 0
		c := nkeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			posts++
			w.WriteHeader(400)
			fmt.Fprint(w, `{"code":400,"data":{"message":"invalid configuration"}}`)
		})
		d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{"cluster_id": 42, "zone": "example.com"})
		if diags := r.CreateContext(context.Background(), d, c); !diags.HasError() {
			t.Fatal("expected refusal")
		}
		if posts != 1 {
			t.Fatalf("posts=%d", posts)
		}
	}
}
func TestStorageCreateExplicitFalse(t *testing.T) {
	r := resourceNKEStorageAddon()
	d := nkeDiffData(t, r, map[string]interface{}{}, map[string]interface{}{"cluster_id": 42, "make_default": false, "enable_auto_scaling": false}, "")
	config := nkeStorageAddonWriteConfig(d)
	if config.MakeDefault == nil || *config.MakeDefault || config.EnableAutoScaling == nil || *config.EnableAutoScaling {
		t.Fatalf("false omitted: %+v", config)
	}
}
func TestStorageUpdateOnlyChangedFields(t *testing.T) {
	for _, key := range []string{"capacity", "make_default", "reclaim_policy", "pool_label", "enable_auto_scaling", "version", "channel"} {
		t.Run(key, func(t *testing.T) {
			old := map[string]interface{}{"cluster_id": 42, "storage_class_name": "example", "capacity": 50, "make_default": true, "reclaim_policy": "Delete", "pool_label": "example", "enable_auto_scaling": true, "version": "1", "channel": "stable", "block_namespace_id": 7}
			config := map[string]interface{}{}
			for k, v := range old {
				config[k] = v
			}
			config[key] = map[string]interface{}{"capacity": 100, "make_default": false, "reclaim_policy": "Retain", "pool_label": "new", "enable_auto_scaling": false, "version": "2", "channel": "testing"}[key]
			var body map[string]interface{}
			c := nkeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPatch {
					json.NewDecoder(r.Body).Decode(&body)
				}
				nkeReply(w, gona.NKEAddon{})
			})
			d := nkeDiffData(t, resourceNKEStorageAddon(), old, config, "42/storage")
			if diags := resourceNKEStorageAddonUpdate(context.Background(), d, c); diags.HasError() {
				t.Fatal(diags)
			}
			want := map[string]interface{}{}
			apiKey := map[string]string{"capacity": "capacity", "make_default": "makeDefault", "reclaim_policy": "reclaimPolicy", "pool_label": "poolLabel", "enable_auto_scaling": "enableAutoScaling"}[key]
			if apiKey != "" {
				value := config[key]
				if key == "capacity" {
					value = float64(100)
				}
				want["config"] = map[string]interface{}{"storageClassName": "example", apiKey: value}
			} else {
				want[key] = config[key]
			}
			if !reflect.DeepEqual(body, want) {
				t.Fatalf("body=%v want=%v", body, want)
			}
		})
	}
}
func TestStorageReadCapacity(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		id                    int
		requested             *int
		auto, stateAuto, fail bool
		want                  int
	}{
		{name: "requested", id: 7, requested: func() *int { v := 80; return &v }(), want: 80},
		{name: "total", id: 7, want: 100},
		{name: "missing", want: 50}, {name: "failure", id: 7, fail: true, want: 50},
		{name: "auto", id: 7, auto: true, want: 50}, {name: "configured auto", id: 7, stateAuto: true, want: 50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := nkeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "block-namespaces") {
					if tc.fail {
						nkeNotFound(w)
						return
					}
					ns := gona.StorageBlockNamespace{}
					ns.Metadata.Capacity = gona.V3Capacity{RequestedGB: tc.requested, TotalGB: 100, AutoScaling: tc.auto}
					nkeReply(w, ns)
					return
				}
				nkeReply(w, gona.NKEAddon{Config: gona.NKEAddonReadConfig{Integrations: []gona.NKEStorageAddonIntegration{{BlockNamespaceID: tc.id}}}})
			})
			d := schema.TestResourceDataRaw(t, resourceNKEStorageAddon().Schema, map[string]interface{}{"cluster_id": 42, "capacity": 50, "enable_auto_scaling": tc.stateAuto})
			d.SetId("42/storage")
			if diags := resourceNKEStorageAddonRead(context.Background(), d, c); diags.HasError() {
				t.Fatal(diags)
			}
			if d.Get("capacity") != tc.want {
				t.Fatalf("capacity=%v want %d", d.Get("capacity"), tc.want)
			}
		})
	}
}
func TestWorkerScheduledDeletion(t *testing.T) {
	fastNKEPoll(t)
	for _, action := range []string{"read", "create", "update", "delete"} {
		t.Run(action, func(t *testing.T) {
			gets, deletes := 0, 0
			c := nkeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					deletes++
				}
				if r.Method == http.MethodGet {
					gets++
					if action == "delete" && gets > 2 {
						nkeNotFound(w)
						return
					}
				}
				nkeReply(w, gona.NKEWorkerNode{ClusterID: 42, WorkerNodeID: 7, DeleteScheduled: true})
			})
			d := schema.TestResourceDataRaw(t, resourceNKEWorkerNode().Schema, map[string]interface{}{"cluster_id": 42, "worker_node_id": 7})
			d.SetId("42/7")
			fn := resourceNKEWorkerNodeRead
			switch action {
			case "create", "update":
				fn = resourceNKEWorkerNodeUpdate
			case "delete":
				fn = resourceNKEWorkerNodeDelete
			}
			diags := fn(context.Background(), d, c)
			if action == "create" || action == "update" {
				if !diags.HasError() {
					t.Fatal("scheduled node accepted")
				}
			} else if diags.HasError() || d.Id() != "" {
				t.Fatalf("id=%q: %v", d.Id(), diags)
			}
			if deletes != 0 {
				t.Fatalf("sent DELETE on scheduled node: %d", deletes)
			}
			if action == "delete" && gets < 3 {
				t.Fatal("did not wait for 404")
			}
		})
	}
}
func TestClusterVersionUpdateWait(t *testing.T) {
	fastNKEPoll(t)
	for _, outcome := range []string{"success", "timeout", "not found", "name only"} {
		t.Run(outcome, func(t *testing.T) {
			old := map[string]interface{}{"name": "example", "version": "1.30.1", "minimum_nodes": 1, "maximum_nodes": 2, "plan": "example", "contract_id": 1, "location_id": 1}
			config := map[string]interface{}{}
			for k, v := range old {
				config[k] = v
			}
			config["version"] = "1.31.1"
			if outcome == "name only" {
				config["version"] = old["version"]
				config["name"] = "new"
			}
			gets := 0
			c := nkeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "versions") {
					nkeReply(w, []string{"1.31.1"})
					return
				}
				if r.Method == http.MethodPatch {
					nkeReply(w, map[string]interface{}{})
					return
				}
				gets++
				if outcome == "not found" {
					nkeNotFound(w)
					return
				}
				if gets == 1 && outcome == "success" {
					w.WriteHeader(500)
					fmt.Fprint(w, `{"code":500,"data":{"message":"temporary"}}`)
					return
				}
				active := "1.30.1"
				if outcome == "success" && gets > 2 {
					active = "v1.31.1"
				}
				nkeReply(w, map[string]interface{}{"clusterId": 42, "version": map[string]interface{}{"active": active}})
			})
			d := nkeDiffData(t, resourceNKECluster(), old, config, "42")
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
			defer cancel()
			diags := resourceNKEClusterUpdate(ctx, d, c)
			if outcome == "timeout" || outcome == "not found" {
				if !diags.HasError() {
					t.Fatal("expected error")
				}
				if outcome == "timeout" {
					for _, v := range []string{"42", "1.30.1", "1.31.1"} {
						if !strings.Contains(diags[0].Summary, v) {
							t.Fatalf("missing %s: %v", v, diags)
						}
					}
				}
			} else if diags.HasError() {
				t.Fatal(diags)
			}
			if outcome == "success" && gets < 4 {
				t.Fatalf("gets=%d", gets)
			}
			if outcome == "name only" && gets != 1 {
				t.Fatalf("non-version update polled: %d", gets)
			}
		})
	}
}

func nkeRawConfig(t *testing.T, values map[string]interface{}) cty.Value {
	t.Helper()
	data, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	var value ctyjson.SimpleJSONValue
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value.Value
}

func TestDNSAddonCreateWaitsForZoneAndConfiguredMode(t *testing.T) {
	fastNKEPoll(t)
	gets := 0
	c := nkeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			nkeReply(w, gona.NKEAddon{})
			return
		}
		gets++
		zone, mode := "old.example.com", "subzone"
		if gets >= 2 {
			zone = "EXAMPLE.com."
		}
		if gets >= 3 {
			mode = "full-zone"
		}
		nkeReply(w, gona.NKEAddon{Config: gona.NKEAddonReadConfig{Zones: []gona.NKEDNSAddonZone{{Zone: zone, Mode: mode}}}})
	})
	d := nkeDiffData(t, resourceNKEDNSAddon(), map[string]interface{}{}, map[string]interface{}{"cluster_id": 42, "zone": "example.com", "mode": "full-zone"}, "")
	if diags := resourceNKEDNSAddonCreate(context.Background(), d, c); diags.HasError() {
		t.Fatal(diags)
	}
	if gets != 4 || d.Get("zone") != "example.com" || d.Get("mode") != "full-zone" {
		t.Fatalf("gets=%d zone=%v mode=%v", gets, d.Get("zone"), d.Get("mode"))
	}
}

func TestAddonDeleteNotFoundAtEveryStage(t *testing.T) {
	fastNKEPoll(t)
	for name, r := range map[string]*schema.Resource{"dns": resourceNKEDNSAddon(), "storage": resourceNKEStorageAddon()} {
		for _, stage := range []string{"initial", "delete", "poll"} {
			t.Run(name+"/"+stage, func(t *testing.T) {
				gets, deletes := 0, 0
				c := nkeTestClient(t, func(w http.ResponseWriter, req *http.Request) {
					if req.Method == http.MethodDelete {
						deletes++
						if stage == "delete" {
							nkeNotFound(w)
							return
						}
					}
					if req.Method == http.MethodGet {
						gets++
						if stage == "initial" || gets > 1 {
							nkeNotFound(w)
							return
						}
					}
					nkeReply(w, gona.NKEAddon{})
				})
				d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{"cluster_id": 42, "zone": "example.com"})
				d.SetId("42/storage")
				if diags := r.DeleteContext(context.Background(), d, c); diags.HasError() || d.Id() != "" {
					t.Fatalf("id=%q %v", d.Id(), diags)
				}
				if stage == "initial" && deletes != 0 {
					t.Fatalf("delete after 404: %d", deletes)
				}
			})
		}
	}
}

func TestAddonCreateRetryDeadline(t *testing.T) {
	fastNKEPoll(t)
	for _, r := range []*schema.Resource{resourceNKEDNSAddon(), resourceNKEStorageAddon()} {
		posts := 0
		c := nkeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			posts++
			w.WriteHeader(400)
			fmt.Fprint(w, `{"code":400,"data":{"message":"still being removed"}}`)
		})
		d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{"cluster_id": 42, "zone": "example.com"})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		diags := r.CreateContext(ctx, d, c)
		cancel()
		if !diags.HasError() || d.Id() != "" || posts == 0 {
			t.Fatalf("posts=%d id=%q %v", posts, d.Id(), diags)
		}
		for _, v := range []string{"42", "still being removed", "deadline exceeded"} {
			if !strings.Contains(diags[0].Summary, v) {
				t.Fatalf("missing %q: %v", v, diags)
			}
		}
	}
}

func TestWorkerDeleteWaitsForDisappearance(t *testing.T) {
	fastNKEPoll(t)
	for _, stage := range []string{"normal", "initial 404", "delete 404"} {
		t.Run(stage, func(t *testing.T) {
			gets, deletes := 0, 0
			c := nkeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					gets++
					if stage == "initial 404" || gets > 3 {
						nkeNotFound(w)
						return
					}
				}
				if r.Method == http.MethodDelete {
					deletes++
					if stage == "delete 404" {
						nkeNotFound(w)
						return
					}
				}
				nkeReply(w, gona.NKEWorkerNode{ClusterID: 42, WorkerNodeID: 7})
			})
			d := schema.TestResourceDataRaw(t, resourceNKEWorkerNode().Schema, map[string]interface{}{"cluster_id": 42, "worker_node_id": 7})
			d.SetId("42/7")
			if diags := resourceNKEWorkerNodeDelete(context.Background(), d, c); diags.HasError() || d.Id() != "" {
				t.Fatalf("id=%q %v", d.Id(), diags)
			}
			if stage == "normal" && (gets != 4 || deletes != 1) {
				t.Fatalf("gets=%d deletes=%d", gets, deletes)
			}
			if stage == "initial 404" && deletes != 0 {
				t.Fatalf("deletes=%d", deletes)
			}
		})
	}
}

func TestSubnetTimeoutReportsObservation(t *testing.T) {
	fastNKEPoll(t)
	c := nkeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		nkeReply(w, map[string]interface{}{"subnetId": 7, "state": "pending", "stateMessage": "allocating addresses"})
	})
	d := schema.TestResourceDataRaw(t, resourceVPCSubnet().Schema, map[string]interface{}{"vpc_id": 42, "network": "10.0.0.0/24"})
	d.SetId("42/7")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	err := drop3WaitSubnet(ctx, d, c.V3, 42, 7, false)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline: %v", err)
	}
	for _, v := range []string{"subnet", "7", "pending", "allocating addresses"} {
		if !strings.Contains(err.Error(), v) {
			t.Fatalf("missing %q: %v", v, err)
		}
	}
}

func TestFailedNKEUpdatesPreservePriorState(t *testing.T) {
	fastNKEPoll(t)
	for _, kind := range []string{"dns", "storage", "cluster"} {
		for _, failure := range []string{"patch", "read"} {
			t.Run(kind+"/"+failure, func(t *testing.T) {
				r := resourceNKEDNSAddon()
				id := "42/netactuate-dns"
				old := map[string]interface{}{"cluster_id": 42, "zone": "example.com", "version": "1"}
				if kind == "storage" {
					r = resourceNKEStorageAddon()
					id = "42/storage"
					old = map[string]interface{}{"cluster_id": 42, "version": "1"}
				}
				if kind == "cluster" {
					r = resourceNKECluster()
					id = "42"
					old = map[string]interface{}{"name": "example", "version": "1", "minimum_nodes": 1, "maximum_nodes": 2, "plan": "example", "contract_id": 1, "location_id": 1}
				}
				config := map[string]interface{}{}
				for k, v := range old {
					config[k] = v
				}
				config["version"] = "2"
				c := nkeTestClient(t, func(w http.ResponseWriter, req *http.Request) {
					if strings.HasSuffix(req.URL.Path, "versions") {
						nkeReply(w, []string{"2"})
						return
					}
					if failure == "patch" || req.Method == http.MethodGet {
						w.WriteHeader(400)
						fmt.Fprint(w, `{"code":400,"data":{"message":"example error"}}`)
						return
					}
					nkeReply(w, gona.NKEAddon{})
				})
				d := nkeDiffData(t, r, old, config, id)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
				defer cancel()
				if diags := r.UpdateContext(ctx, d, c); !diags.HasError() {
					t.Fatal("update failure accepted")
				}
				if state := d.State(); state == nil || state.Attributes["version"] != "1" {
					t.Fatalf("failed update saved new version: %#v", state)
				}
			})
		}
	}
}

func TestDrop2WaitCompletedCheckAfterDeadline(t *testing.T) {
	for _, result := range []error{nil, errors.New("check failed")} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
		err := drop2Wait(ctx, time.Minute, "addon", "42", func() (bool, string, string, error) {
			<-ctx.Done()
			return true, "ready", "", result
		})
		cancel()
		if err != result {
			t.Fatalf("got %v, want %v", err, result)
		}
	}
}

func TestNKEWaitsRetryReadErrors(t *testing.T) {
	fastNKEPoll(t)
	for _, kind := range []string{"storage", "dns", "addon delete", "worker delete"} {
		for _, status := range []int{500, 404} {
			t.Run(fmt.Sprintf("%s/%d", kind, status), func(t *testing.T) {
				gets, deletes := 0, 0
				c := nkeTestClient(t, func(w http.ResponseWriter, req *http.Request) {
					if req.Method == http.MethodDelete {
						deletes++
					}
					if req.Method == http.MethodGet {
						gets++
						if gets == 1 && !strings.Contains(kind, "delete") || gets == 2 && deletes > 0 {
							w.WriteHeader(status)
							fmt.Fprintf(w, `{"code":%d,"data":{"message":"temporary read error"}}`, status)
							return
						}
						if deletes > 0 {
							nkeNotFound(w)
							return
						}
					}
					if kind == "worker delete" {
						nkeReply(w, gona.NKEWorkerNode{ClusterID: 42, WorkerNodeID: 7})
						return
					}
					nkeReply(w, gona.NKEAddon{Config: gona.NKEAddonReadConfig{
						Zones:        []gona.NKEDNSAddonZone{{Zone: "example.com"}},
						Integrations: []gona.NKEStorageAddonIntegration{{StorageClassName: "example"}},
					}})
				})
				r := resourceNKEDNSAddon()
				if kind == "storage" {
					r = resourceNKEStorageAddon()
				} else if kind == "worker delete" {
					r = resourceNKEWorkerNode()
				}
				d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{"cluster_id": 42, "zone": "example.com", "worker_node_id": 7})
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				if strings.Contains(kind, "delete") {
					d.SetId("42/7")
					if diags := r.DeleteContext(ctx, d, c); diags.HasError() || d.Id() != "" {
						t.Fatalf("id=%q: %v", d.Id(), diags)
					}
				} else if diags := r.CreateContext(ctx, d, c); diags.HasError() || d.Id() == "" {
					t.Fatalf("id=%q: %v", d.Id(), diags)
				}
				want := 3
				if strings.Contains(kind, "delete") && status == 404 {
					want = 2
				}
				if gets != want {
					t.Fatalf("gets=%d want=%d", gets, want)
				}
			})
		}
	}
}

func TestStorageUpdateOmitsMissingClassName(t *testing.T) {
	old := map[string]interface{}{"cluster_id": 42, "capacity": 50}
	config := map[string]interface{}{"cluster_id": 42, "capacity": 100}
	var body map[string]interface{}
	c := nkeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			json.NewDecoder(r.Body).Decode(&body)
		}
		nkeReply(w, gona.NKEAddon{})
	})
	d := nkeDiffData(t, resourceNKEStorageAddon(), old, config, "42/storage")
	if diags := resourceNKEStorageAddonUpdate(context.Background(), d, c); diags.HasError() {
		t.Fatal(diags)
	}
	want := map[string]interface{}{"config": map[string]interface{}{"capacity": float64(100)}}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("body=%v want=%v", body, want)
	}
}
