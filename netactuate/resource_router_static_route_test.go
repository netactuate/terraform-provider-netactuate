package netactuate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

const staticRoutesListBody = `{"code":200,"data":[
{"network":"10.10.0.0/16","via":{"interface":{"ipSecPeerId":5,"description":null,"name":"aws"}},"distance":null,"staticRouteId":11,"name":null,"description":null},
{"network":"10.20.0.0/16","via":{"tunnel":{"tunnelId":8,"description":null,"name":"gre1"}},"distance":20,"staticRouteId":12,"name":null,"description":"gre"},
{"network":"10.30.0.0/16","via":{"interface":{"interfaceId":4,"description":null,"name":"wg-a"}},"distance":null,"staticRouteId":13,"name":null,"description":null},
{"network":"10.40.0.0/16","via":{"nextHop":"10.0.0.1"},"distance":null,"staticRouteId":14,"name":null,"description":null},
{"network":"10.50.0.0/16","via":{},"distance":null,"staticRouteId":15,"name":null,"description":null}
]}`

func fakeStaticRouteServer(t *testing.T) *ProviderClients {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/cloud-routing/routers/110/config/vrfs/3/static-routes" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(staticRoutesListBody))
	}))
	t.Cleanup(srv.Close)
	return &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}
}

type staticRouteReadCase struct {
	name      string
	id        string
	config    map[string]interface{}
	stateV049 map[string]string
	want      map[string]string
}

func staticRouteReadCases() []staticRouteReadCase {
	base := func(id, routeID, network string, extra map[string]string) map[string]string {
		s := map[string]string{"id": id, "router_id": "110", "vrf_id": "3", "route_id": routeID, "network": network, "description": ""}
		for k, v := range extra {
			s[k] = v
		}
		return s
	}
	cfg := func(network string, extra map[string]interface{}) map[string]interface{} {
		c := map[string]interface{}{"router_id": 110, "vrf_id": 3, "network": network}
		for k, v := range extra {
			c[k] = v
		}
		return c
	}
	return []staticRouteReadCase{
		{
			name: "via IPsec peer", id: "110/3/11",
			config:    cfg("10.10.0.0/16", map[string]interface{}{"ipsec_peer_id": 5}),
			stateV049: base("110/3/11", "11", "10.10.0.0/16", map[string]string{"ipsec_peer_id": "5"}),
			want:      map[string]string{"ipsec_peer_id": "5"},
		},
		{
			name: "via tunnel", id: "110/3/12",
			config:    cfg("10.20.0.0/16", map[string]interface{}{"tunnel_id": 8, "distance": 20, "description": "gre"}),
			stateV049: base("110/3/12", "12", "10.20.0.0/16", map[string]string{"tunnel_id": "8", "distance": "20", "description": "gre"}),
			want:      map[string]string{"tunnel_id": "8"},
		},
		{
			name: "via WireGuard interface", id: "110/3/13",
			config:    cfg("10.30.0.0/16", map[string]interface{}{"interface_id": 4}),
			stateV049: base("110/3/13", "13", "10.30.0.0/16", map[string]string{"interface_id": "4"}),
			want:      map[string]string{"interface_id": "4"},
		},
		{
			name: "next hop only", id: "110/3/14",
			config:    cfg("10.40.0.0/16", map[string]interface{}{"next_hop": "10.0.0.1"}),
			stateV049: base("110/3/14", "14", "10.40.0.0/16", map[string]string{"next_hop": "10.0.0.1"}),
			want:      map[string]string{"next_hop": "10.0.0.1"},
		},
	}
}

var staticRouteIDAttrs = []string{"interface_id", "tunnel_id", "ipsec_peer_id", "next_hop"}

func checkStaticRouteIDs(t *testing.T, label string, attrs, want map[string]string) {
	t.Helper()
	for _, k := range staticRouteIDAttrs {
		got, ok := attrs[k]
		w, wantSet := want[k]
		if wantSet && got != w {
			t.Errorf("%s: %s = %q, want %q", label, k, got, w)
		}
		if !wantSet && ok {
			t.Errorf("%s: %s = %q, want it unset", label, k, got)
		}
	}
}

func TestRouterStaticRouteReadFillsVia(t *testing.T) {
	r := resourceRouterStaticRoute()
	for _, tc := range staticRouteReadCases() {
		t.Run(tc.name, func(t *testing.T) {
			d := r.Data(&terraform.InstanceState{ID: tc.id, Attributes: tc.stateV049})
			if diags := resourceRouterStaticRouteRead(context.Background(), d, fakeStaticRouteServer(t)); diags.HasError() {
				t.Fatalf("Read: %v", diags)
			}
			refreshed := d.State().Attributes
			checkStaticRouteIDs(t, "refreshed", refreshed, tc.want)
			for _, k := range staticRouteIDAttrs {
				if refreshed[k] != tc.stateV049[k] {
					t.Errorf("%s = %q after refresh, v0.4.9 state had %q", k, refreshed[k], tc.stateV049[k])
				}
			}
			assertNoDiff(t)(routerAttrPlan(t, r, tc.id, refreshed, tc.config))
		})
	}
}

func TestRouterStaticRouteImportThenReadPlansEmpty(t *testing.T) {
	r := resourceRouterStaticRoute()
	for _, tc := range staticRouteReadCases() {
		t.Run(tc.name, func(t *testing.T) {
			d := r.Data(&terraform.InstanceState{ID: tc.id})
			imported, err := resourceRouterStaticRouteImport(context.Background(), d, nil)
			if err != nil || len(imported) != 1 {
				t.Fatalf("import: %v %v", imported, err)
			}
			d = imported[0]
			if diags := resourceRouterStaticRouteRead(context.Background(), d, fakeStaticRouteServer(t)); diags.HasError() {
				t.Fatalf("Read: %v", diags)
			}
			attrs := d.State().Attributes
			checkStaticRouteIDs(t, "imported", attrs, tc.want)
			assertNoDiff(t)(routerAttrPlan(t, r, tc.id, attrs, tc.config))
		})
	}
}

func TestRouterStaticRouteReadEmptyViaKeepsState(t *testing.T) {
	r := resourceRouterStaticRoute()
	for name, prior := range map[string]map[string]string{
		"from config": {"id": "110/3/15", "router_id": "110", "vrf_id": "3", "route_id": "15", "network": "10.50.0.0/16", "description": "", "interface_id": "6"},
		"imported":    {"id": "110/3/15", "router_id": "110", "vrf_id": "3", "route_id": "15"},
	} {
		t.Run(name, func(t *testing.T) {
			d := r.Data(&terraform.InstanceState{ID: "110/3/15", Attributes: prior})
			if diags := resourceRouterStaticRouteRead(context.Background(), d, fakeStaticRouteServer(t)); diags.HasError() {
				t.Fatalf("Read: %v", diags)
			}
			want := map[string]string{}
			if v, ok := prior["interface_id"]; ok {
				want["interface_id"] = v
			}
			checkStaticRouteIDs(t, name, d.State().Attributes, want)
		})
	}
}
