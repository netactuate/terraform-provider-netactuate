package netactuate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

// routerImportedState is router state after import: package_id and plan are unset.
func routerImportedState() map[string]string {
	return map[string]string{
		"id":                  "1001",
		"router_id":           "1001",
		"name":                "asn-test",
		"location":            "LAX - Los Angeles, CA",
		"location_id":         "1",
		"ipv4_address":        "192.0.2.10",
		"has_default_vrf":     "true",
		"default_vrf_id":      "5",
		"status":              "active",
		"version":             "3",
		"can_join_magic_mesh": "true",
	}
}

// routerCreatedState is state for a router the provider created.
func routerCreatedState() map[string]string {
	s := routerImportedState()
	s["package_id"] = "857"
	s["plan"] = "VR2x2x25"
	return s
}

func routerConfig(extra map[string]interface{}) map[string]interface{} {
	raw := map[string]interface{}{
		"name":        "asn-test",
		"location_id": 1,
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func TestRouterImportedStatePackageIDNoReplace(t *testing.T) {
	diff, _ := rawDiffAndData(t, resourceRouter(), routerImportedState(), routerConfig(map[string]interface{}{"package_id": 857}))
	if diff != nil && (diff.RequiresNew() || len(diff.Attributes) > 0) {
		t.Fatalf("expected an empty diff for an imported router, got RequiresNew=%v attrs=%v", diff.RequiresNew(), diff.Attributes)
	}
}

func TestRouterImportedStatePlanNoReplace(t *testing.T) {
	diff, _ := rawDiffAndData(t, resourceRouter(), routerImportedState(), routerConfig(map[string]interface{}{"plan": "VR2x2x25"}))
	if diff != nil && (diff.RequiresNew() || len(diff.Attributes) > 0) {
		t.Fatalf("expected an empty diff for an imported router, got RequiresNew=%v attrs=%v", diff.RequiresNew(), diff.Attributes)
	}
}

func TestRouterCreatedStateUnchanged(t *testing.T) {
	diff, _ := rawDiffAndData(t, resourceRouter(), routerCreatedState(), routerConfig(map[string]interface{}{"package_id": 857}))
	if diff != nil && (diff.RequiresNew() || len(diff.Attributes) > 0) {
		t.Fatalf("expected an empty diff, got RequiresNew=%v attrs=%v", diff.RequiresNew(), diff.Attributes)
	}
}

func TestRouterPackageChangeStillReplaces(t *testing.T) {
	cases := map[string]struct {
		state  map[string]string
		config map[string]interface{}
		attr   string
	}{
		"created, package_id 857 -> 858": {
			state:  routerCreatedState(),
			config: map[string]interface{}{"package_id": 858},
			attr:   "package_id",
		},
		"created, plan VR2x2x25 -> VR4x4x50": {
			state:  routerCreatedState(),
			config: map[string]interface{}{"plan": "VR4x4x50"},
			attr:   "plan",
		},
		"package_id only in state": {
			state: func() map[string]string {
				s := routerImportedState()
				s["package_id"] = "857"
				return s
			}(),
			config: map[string]interface{}{"package_id": 858},
			attr:   "package_id",
		},
		"plan only in state": {
			state: func() map[string]string {
				s := routerImportedState()
				s["plan"] = "VR2x2x25"
				return s
			}(),
			config: map[string]interface{}{"plan": "VR4x4x50"},
			attr:   "plan",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			diff, _ := rawDiffAndData(t, resourceRouter(), tc.state, routerConfig(tc.config))
			if diff == nil || !diff.RequiresNew() {
				t.Fatalf("expected RequiresNew, got %v", diff)
			}
			if ad := diff.Attributes[tc.attr]; ad == nil || !ad.RequiresNew {
				t.Fatalf("expected %s to require replacement, got %v", tc.attr, ad)
			}
		})
	}
}

func TestRouterCreatePlansPackage(t *testing.T) {
	cases := map[string]struct {
		config map[string]interface{}
		attr   string
		want   string
	}{
		"package_id": {config: map[string]interface{}{"package_id": 857}, attr: "package_id", want: "857"},
		"plan":       {config: map[string]interface{}{"plan": "VR2x2x25"}, attr: "plan", want: "VR2x2x25"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := resourceRouter()
			diff, err := r.Diff(context.Background(), &terraform.InstanceState{}, terraform.NewResourceConfigRaw(routerConfig(tc.config)), &ProviderClients{})
			if err != nil {
				t.Fatalf("Diff: %v", err)
			}
			if diff == nil {
				t.Fatal("expected a create diff, got nil")
			}
			ad := diff.Attributes[tc.attr]
			if ad == nil || ad.New != tc.want {
				t.Fatalf("expected %s planned as %q, got %v", tc.attr, tc.want, ad)
			}
		})
	}
}

// fakeRouterServer serves a router and its config, and records the paths requested.
func fakeRouterServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var paths []string
	mux := http.NewServeMux()
	mux.HandleFunc("/cloud-routing/routers/7", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		mu.Unlock()
		json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "data": map[string]interface{}{
			"name":             "asn-test",
			"description":      "imported",
			"readyOn":          "2026-10-01T12:00:00Z",
			"hasDefaultVrf":    true,
			"canJoinMagicMesh": true,
			"meshId":           22,
		}})
	})
	mux.HandleFunc("/cloud-routing/routers/7/config", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		mu.Unlock()
		json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "data": map[string]interface{}{
			"defaultVrfId": 5,
			"metadata": map[string]interface{}{
				"status":           "active",
				"name":             "asn-test",
				"updatedOn":        "2026-10-02T12:00:00Z",
				"version":          3,
				"ipv4Address":      "192.0.2.10",
				"location":         map[string]interface{}{"id": 1, "name": "LAX - Los Angeles, CA"},
				"hasDefaultVrf":    true,
				"meshId":           22,
				"canJoinMagicMesh": true,
			},
		}})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		mu.Unlock()
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), paths...)
	}
}

func TestRouterImportReadLeavesPackageUnset(t *testing.T) {
	srv, requested := fakeRouterServer(t)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}
	r := resourceRouter()

	d := r.Data(&terraform.InstanceState{ID: "7"})
	imported, err := resourceRouterImport(context.Background(), d, clients)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if len(imported) != 1 {
		t.Fatalf("expected 1 imported resource, got %d", len(imported))
	}
	d = imported[0]
	if diags := resourceRouterRead(context.Background(), d, clients); diags.HasError() {
		t.Fatalf("read: %v", diags)
	}

	want := []string{"GET /cloud-routing/routers/7/config", "GET /cloud-routing/routers/7"}
	got := requested()
	if len(got) != len(want) {
		t.Fatalf("expected requests %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expected requests %v, got %v", want, got)
		}
	}

	if d.Id() != "7" {
		t.Fatalf("expected id 7, got %q", d.Id())
	}
	for k, want := range map[string]interface{}{
		"router_id":   7,
		"name":        "asn-test",
		"description": "imported",
		"location":    "LAX - Los Angeles, CA",
		"location_id": 1,
		"mesh_id":     22,
		"status":      "active",
	} {
		if got := d.Get(k); got != want {
			t.Fatalf("%s: expected %v, got %v", k, want, got)
		}
	}

	state := d.State()
	for _, k := range []string{"package_id", "plan"} {
		if v, ok := state.Attributes[k]; ok && v != "" && v != "0" {
			t.Fatalf("expected %s unset after import, got %q", k, v)
		}
	}

	diff, err := r.Diff(context.Background(), state, terraform.NewResourceConfigRaw(routerConfig(map[string]interface{}{"package_id": 857, "description": "imported"})), clients)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if diff != nil && (diff.RequiresNew() || len(diff.Attributes) > 0) {
		t.Fatalf("expected an empty plan after import, got RequiresNew=%v attrs=%v", diff.RequiresNew(), diff.Attributes)
	}
}

// An imported router replaced for another reason plans its package from config.
func TestRouterImportedReplacedForOtherReasonPlansPackage(t *testing.T) {
	cfg := map[string]interface{}{"name": "asn-test", "location_id": 2, "package_id": 857}
	diff, _ := rawDiffAndData(t, resourceRouter(), routerImportedState(), cfg)
	if diff == nil || !diff.RequiresNew() {
		t.Fatalf("expected a replacement, got %#v", diff)
	}
	if a := diff.Attributes["package_id"]; a == nil || a.New != "857" {
		t.Fatalf("package_id not planned on the replacement: %#v", a)
	}
}
