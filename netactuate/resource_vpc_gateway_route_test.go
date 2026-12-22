package netactuate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/netactuate/gona/gona"
)

type gatewayRouteAPI struct {
	rows                          []gona.VPCGatewayRoute
	gets, posts, patches, deletes int
	body                          map[string]interface{}
	get                           func(*gatewayRouteAPI)
	status                        int
	deleteMissing                 bool
}

func gatewayRouteTestClient(t *testing.T, a *gatewayRouteAPI) *ProviderClients {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case "GET":
			a.gets++
			if a.status != 0 {
				w.WriteHeader(a.status)
				fmt.Fprint(w, `{"message":"server error"}`)
				return
			}
			if a.get != nil {
				a.get(a)
			}
			rows := a.rows
			if rows == nil {
				rows = []gona.VPCGatewayRoute{}
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": rows})
		case "POST":
			a.posts++
			_ = json.NewDecoder(r.Body).Decode(&a.body)
			if len(a.rows) == 0 {
				a.rows = []gona.VPCGatewayRoute{gatewayRouteRow("pending")}
			}
			fmt.Fprint(w, `{"data":{"routeId":7}}`)
		case "PATCH":
			a.patches++
			_ = json.NewDecoder(r.Body).Decode(&a.body)
			a.rows[0].State = "applied"
			a.rows[0].NextHops = []string{a.body["nextHop"].(string)}
			a.rows[0].Description, _ = a.body["description"].(string)
			fmt.Fprint(w, `{"data":{}}`)
		case "DELETE":
			a.deletes++
			if a.deleteMissing {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"code":404,"message":"not found"}`)
				return
			}
			a.rows[0].State = "deleting"
			fmt.Fprint(w, `{"data":{}}`)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	t.Cleanup(server.Close)
	return &ProviderClients{V3: gona.NewV3Client("example-key", server.URL)}
}
func gatewayRouteRow(state string) gona.VPCGatewayRoute {
	return gona.VPCGatewayRoute{RouteID: 7, Kind: "static", Destination: "192.168.60.0/24", NextHops: []string{"10.0.0.2"}, Description: "example", State: state, FailureReason: "next hop unreachable"}
}
func gatewayRouteData(t *testing.T) *schema.ResourceData {
	return schema.TestResourceDataRaw(t, resourceVPCGatewayRoute().Schema, map[string]interface{}{"vpc_id": 1, "destination": "192.168.60.0/24", "next_hop": "10.0.0.2", "description": "example"})
}
func gatewayRouteFastPoll(t *testing.T) {
	old := drop2PollInterval
	drop2PollInterval = time.Millisecond
	t.Cleanup(func() { drop2PollInterval = old })
}
func TestVPCGatewayRouteSchemaValidation(t *testing.T) {
	r := resourceVPCGatewayRoute()
	if err := schema.InternalMap(r.Schema).InternalValidate(nil); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"vpc_id", "destination"} {
		if !r.Schema[key].Required || !r.Schema[key].ForceNew {
			t.Fatal(key)
		}
	}
	if !r.Schema["next_hop"].Required || r.Schema["next_hop"].ForceNew || !r.Schema["description"].Optional || r.Schema["description"].ForceNew {
		t.Fatal("mutable schema flags")
	}
	for _, key := range []string{"route_id", "state", "failure_reason", "created_on", "first_applied_on"} {
		if !r.Schema[key].Computed {
			t.Fatal(key)
		}
	}
	if r.Description == "" || r.Timeouts == nil || r.Importer == nil {
		t.Fatal("resource metadata")
	}
	for _, tc := range []struct {
		key, value, message string
		valid               bool
	}{
		{"destination", "192.168.60.0/24", "", true}, {"destination", "192.168.60.1/24", "192.168.60.0/24", false},
		{"destination", "::/0", "", false}, {"destination", "10.0.0.1", "", false}, {"destination", "0.0.0.0/0", "", true},
		{"next_hop", "10.0.0.2", "", true}, {"next_hop", "10.0.0.2/32", "", false}, {"next_hop", "fe80::1%eth0", "", false}, {"next_hop", "::ffff:10.0.0.2", "", false},
		{"description", "", "", false}, {"description", strings.Repeat("界", 255), "", true}, {"description", strings.Repeat("界", 256), "", false},
	} {
		t.Run(tc.key+tc.value, func(t *testing.T) {
			ds := r.Schema[tc.key].ValidateDiagFunc(tc.value, nil)
			if ds.HasError() == tc.valid {
				t.Fatalf("%v", ds)
			}
			if tc.message != "" && !strings.Contains(fmt.Sprint(ds), tc.message) {
				t.Fatal(ds)
			}
		})
	}
	if ds := gatewayRouteValidate("destination")(nil, nil); ds.HasError() {
		t.Fatal(ds)
	}
}
func TestVPCGatewayRouteCreate(t *testing.T) {
	gatewayRouteFastPoll(t)
	for _, mode := range []string{"applied", "failed", "timeout", "overlap", "nonoverlap", "missing", "deleting"} {
		t.Run(mode, func(t *testing.T) {
			a := &gatewayRouteAPI{}
			if mode == "overlap" || mode == "nonoverlap" {
				row := gatewayRouteRow("deleting")
				if mode == "nonoverlap" {
					row.Destination = "192.168.61.0/24"
				}
				a.rows = []gona.VPCGatewayRoute{row}
			}
			a.get = func(a *gatewayRouteAPI) {
				if a.posts == 0 {
					if mode == "overlap" && a.gets == 3 {
						a.rows = nil
					}
					return
				}
				if mode == "timeout" {
					return
				}
				if mode == "missing" {
					a.rows = nil
					return
				}
				state := mode
				if mode == "overlap" || mode == "nonoverlap" {
					state = "applied"
				}
				if mode == "applied" && a.gets == 2 {
					return
				}
				a.rows = []gona.VPCGatewayRoute{gatewayRouteRow(state)}
			}
			c := gatewayRouteTestClient(t, a)
			d := gatewayRouteData(t)
			timeout := 2 * time.Second
			if mode == "timeout" {
				timeout = 30 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			ds := resourceVPCGatewayRouteCreate(ctx, d, c)
			bad := mode == "failed" || mode == "timeout" || mode == "missing" || mode == "deleting"
			if ds.HasError() != bad || d.Id() != "1/7" || d.Get("route_id") != 7 {
				t.Fatalf("%v id=%s", ds, d.Id())
			}
			if mode == "failed" && (!strings.Contains(fmt.Sprint(ds), "next hop unreachable") || !strings.Contains(fmt.Sprint(ds), "applied again")) {
				t.Fatal(ds)
			}
			if a.posts != 1 || a.body["ipVersion"] != float64(4) || a.body["network"] != "192.168.60.0/24" || a.body["nextHop"] != "10.0.0.2" || a.body["description"] != "example" {
				t.Fatal(a.body)
			}
			if mode == "overlap" && a.gets < 4 {
				t.Fatal("did not wait")
			}
			if mode == "nonoverlap" && a.gets != 3 {
				t.Fatalf("unexpected waiting: %d", a.gets)
			}
		})
	}
}
func TestVPCGatewayRouteCreateWithdrawalTimeout(t *testing.T) {
	gatewayRouteFastPoll(t)
	a := &gatewayRouteAPI{rows: []gona.VPCGatewayRoute{gatewayRouteRow("deleting")}}
	c := gatewayRouteTestClient(t, a)
	d := gatewayRouteData(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	ds := resourceVPCGatewayRouteCreate(ctx, d, c)
	if !ds.HasError() || d.Id() != "" || a.posts != 0 {
		t.Fatalf("%v id=%s posts=%d", ds, d.Id(), a.posts)
	}
}

func TestVPCGatewayRouteCreateCanceledDuringWithdrawalList(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &gatewayRouteAPI{get: func(a *gatewayRouteAPI) {
		cancel()
		a.rows = nil
	}}
	c := gatewayRouteTestClient(t, a)
	d := gatewayRouteData(t)
	ds := resourceVPCGatewayRouteCreate(ctx, d, c)
	if !ds.HasError() || !strings.Contains(fmt.Sprint(ds), "route was not created") || !strings.Contains(fmt.Sprint(ds), context.Canceled.Error()) {
		t.Fatalf("expected cancellation before create: %v", ds)
	}
	if a.gets != 1 || a.posts != 0 || d.Id() != "" {
		t.Fatalf("gets=%d posts=%d id=%s", a.gets, a.posts, d.Id())
	}
}

func TestVPCGatewayRouteMalformedDeletingDestination(t *testing.T) {
	gatewayRouteFastPoll(t)
	row := gatewayRouteRow("deleting")
	row.Destination = "invalid"
	a := &gatewayRouteAPI{rows: []gona.VPCGatewayRoute{row}}
	a.get = func(a *gatewayRouteAPI) {
		if a.posts > 0 {
			a.rows = []gona.VPCGatewayRoute{gatewayRouteRow("applied")}
		}
	}
	c := gatewayRouteTestClient(t, a)
	d := gatewayRouteData(t)
	if ds := resourceVPCGatewayRouteCreate(context.Background(), d, c); ds.HasError() {
		t.Fatal(ds)
	}
	if a.gets != 3 || a.posts != 1 {
		t.Fatalf("gets=%d posts=%d", a.gets, a.posts)
	}
}

func TestVPCGatewayRouteUpdate(t *testing.T) {
	for _, description := range []string{"changed", ""} {
		t.Run(description, func(t *testing.T) {
			a := &gatewayRouteAPI{rows: []gona.VPCGatewayRoute{gatewayRouteRow("failed")}}
			c := gatewayRouteTestClient(t, a)
			d := gatewayRouteData(t)
			d.SetId("1/7")
			_ = d.Set("description", description)
			_ = d.Set("next_hop", "10.0.0.3")
			if ds := resourceVPCGatewayRouteUpdate(context.Background(), d, c); ds.HasError() {
				t.Fatal(ds)
			}
			if a.patches != 1 || len(a.body) != 2 || a.body["nextHop"] != "10.0.0.3" {
				t.Fatal(a.body)
			}
			value, ok := a.body["description"]
			if !ok || (description == "" && value != nil) || (description != "" && value != description) {
				t.Fatal(a.body)
			}
		})
	}
}
func TestVPCGatewayRouteRead(t *testing.T) {
	for _, mode := range []string{"drift", "empty hops", "absent", "deleting", "error", "attachment"} {
		t.Run(mode, func(t *testing.T) {
			row := gatewayRouteRow("applied")
			row.NextHops = []string{"10.0.0.3", "10.0.0.4"}
			row.Description = "changed"
			row.Timestamps.CreatedOn = "created"
			row.Timestamps.FirstAppliedOn = "applied"
			a := &gatewayRouteAPI{rows: []gona.VPCGatewayRoute{row}}
			switch mode {
			case "absent":
				a.rows = nil
			case "deleting":
				a.rows[0].State = "deleting"
			case "error":
				a.status = 500
			case "attachment":
				a.rows[0].Kind = "attachment"
			case "empty hops":
				a.rows[0].NextHops = nil
			}
			c := gatewayRouteTestClient(t, a)
			d := gatewayRouteData(t)
			d.SetId("1/7")
			ds := resourceVPCGatewayRouteRead(context.Background(), d, c)
			if ds.HasError() != (mode == "error" || mode == "attachment") {
				t.Fatal(ds)
			}
			if (d.Id() == "") != (mode == "absent" || mode == "deleting") {
				t.Fatal(d.Id())
			}
			if mode == "attachment" && !strings.Contains(fmt.Sprint(ds), "VPC attachment") {
				t.Fatal(ds)
			}
			if mode == "drift" && (d.Get("next_hop") != "10.0.0.3" || d.Get("description") != "changed" || d.Get("created_on") != "created" || d.Get("first_applied_on") != "applied") {
				t.Fatal(d.State())
			}
			if mode == "empty hops" && d.Get("next_hop") != "" {
				t.Fatal(d.State())
			}
		})
	}
}
func TestVPCGatewayRouteDelete(t *testing.T) {
	gatewayRouteFastPoll(t)
	for _, mode := range []string{"missing", "polled", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			a := &gatewayRouteAPI{rows: []gona.VPCGatewayRoute{gatewayRouteRow("applied")}, deleteMissing: mode == "missing"}
			a.get = func(a *gatewayRouteAPI) {
				if mode == "polled" && a.gets == 2 {
					a.rows = nil
				}
			}
			c := gatewayRouteTestClient(t, a)
			d := gatewayRouteData(t)
			d.SetId("1/7")
			timeout := 2 * time.Second
			if mode == "timeout" {
				timeout = 20 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			ds := resourceVPCGatewayRouteDelete(ctx, d, c)
			if ds.HasError() != (mode == "timeout") || (d.Id() != "") != (mode == "timeout") {
				t.Fatalf("%v id=%s", ds, d.Id())
			}
			if mode == "polled" && a.gets != 2 {
				t.Fatal(a.gets)
			}
		})
	}
}
func TestVPCGatewayRouteImport(t *testing.T) {
	for _, tc := range []struct {
		id, state, kind string
		valid           bool
	}{
		{"1/007", "applied", "static", true}, {"1/7", "failed", "static", true}, {"1/7", "pending", "static", true},
		{"1/7", "deleting", "static", false}, {"1/7", "applied", "attachment", false}, {"1/8", "applied", "static", false},
		{"1", "applied", "static", false}, {"0/7", "applied", "static", false}, {"1/a", "applied", "static", false},
	} {
		t.Run(tc.id+tc.state+tc.kind, func(t *testing.T) {
			row := gatewayRouteRow(tc.state)
			row.Kind = tc.kind
			c := gatewayRouteTestClient(t, &gatewayRouteAPI{rows: []gona.VPCGatewayRoute{row}})
			d := gatewayRouteData(t)
			d.SetId(tc.id)
			out, err := gatewayRouteImport(context.Background(), d, c)
			if (err == nil) != tc.valid {
				t.Fatal(err)
			}
			if tc.valid && (len(out) != 1 || d.Id() != "1/7" || d.Get("vpc_id") != 1) {
				t.Fatal(d.State())
			}
		})
	}
}
func TestVPCGatewayRoutePlan(t *testing.T) {
	r := Provider().ResourcesMap["netactuate_vpc_gateway_route"]
	for _, tc := range []struct {
		name, state, key, value string
		empty, replace          bool
	}{
		{"applied", "applied", "", "", true, false}, {"pending", "pending", "", "", true, false}, {"failed", "failed", "", "", false, false},
		{"destination", "applied", "destination", "192.168.61.0/24", false, true}, {"failed replacement", "failed", "destination", "192.168.61.0/24", false, true},
		{"next hop", "applied", "next_hop", "10.0.0.3", false, false}, {"description", "applied", "description", "changed", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := map[string]interface{}{"vpc_id": 1, "destination": "192.168.60.0/24", "next_hop": "10.0.0.2", "description": "example"}
			state := map[string]string{"vpc_id": "1", "route_id": "7", "destination": "192.168.60.0/24", "next_hop": "10.0.0.2", "description": "example", "state": tc.state, "failure_reason": "reason", "created_on": "created", "first_applied_on": "applied"}
			if tc.key != "" {
				config[tc.key] = tc.value
			}
			diff, err := edgePlan(r, state, config)
			if err != nil {
				t.Fatal(err)
			}
			if diff.Empty() != tc.empty || diff.RequiresNew() != tc.replace {
				t.Fatalf("%#v", diff)
			}
			if tc.name == "failed" || tc.name == "next hop" {
				for _, key := range []string{"state", "failure_reason"} {
					if diff.Attributes[key] == nil || !diff.Attributes[key].NewComputed {
						t.Fatal(diff.Attributes)
					}
				}
			}
		})
	}
}
