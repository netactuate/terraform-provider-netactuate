package netactuate

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

type showFake struct {
	requests []string
	bodies   []map[string]interface{}
}

func (f *showFake) clients(t *testing.T, status int, body string) *ProviderClients {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		raw, _ := io.ReadAll(r.Body)
		var sent map[string]interface{}
		if err := json.Unmarshal(raw, &sent); err != nil {
			t.Errorf("request body %q: %v", raw, err)
		}
		f.bodies = append(f.bodies, sent)
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &ProviderClients{V3: gona.NewV3Client("k", srv.URL)}
}

func readShow(t *testing.T, raw map[string]interface{}, status int, body string) (*schema.ResourceData, bool, *showFake) {
	t.Helper()
	fake := &showFake{}
	clients := fake.clients(t, status, body)
	r := dataSourceCloudRoutingRouterVRFShow()
	d := schema.TestResourceDataRaw(t, r.Schema, raw)
	diags := r.ReadContext(context.Background(), d, clients)
	return d, diags.HasError(), fake
}

func TestCloudRoutingRouterVRFShowRead(t *testing.T) {
	if Provider().DataSourcesMap["netactuate_cloud_routing_router_vrf_show"] == nil {
		t.Fatal("netactuate_cloud_routing_router_vrf_show is not registered")
	}
	output := "{\n  \"vrfName\": \"vrf3\",\n  \"neighbors\": {\n    \"169.254.10.2\": {\n      \"nbrState\": \"Full\"\n    }\n  }\n}"
	body, _ := json.Marshal(map[string]interface{}{"code": 200, "data": map[string]interface{}{
		"command": "ospf-neighbor", "output": output, "readAt": "2026-11-25T10:00:00.000Z",
	}})
	d, failed, fake := readShow(t, map[string]interface{}{"router_id": 7, "vrf_id": 3, "command": "ospf-neighbor"}, http.StatusOK, string(body))
	if failed {
		t.Fatal("read failed")
	}
	if len(fake.requests) != 1 || fake.requests[0] != "POST /cloud-routing/routers/7/view/show/3" {
		t.Fatalf("requests = %v", fake.requests)
	}
	if sent := fake.bodies[0]; len(sent) != 1 || sent["command"] != "ospf-neighbor" {
		t.Errorf("sent %v, want only command", sent)
	}
	if d.Get("output") != output {
		t.Errorf("output = %q", d.Get("output"))
	}
	want := `{"neighbors":{"169.254.10.2":{"nbrState":"Full"}},"vrfName":"vrf3"}`
	if d.Get("output_json") != want {
		t.Errorf("output_json = %q, want %q", d.Get("output_json"), want)
	}
	if d.Get("read_at") != "2026-11-25T10:00:00.000Z" {
		t.Errorf("read_at = %q", d.Get("read_at"))
	}
	if d.Id() != "cloud-router-7-vrf-3-show-ospf-neighbor" {
		t.Errorf("id = %q", d.Id())
	}
}

// Output that isn't JSON stays in output, and output_json is empty.
func TestCloudRoutingRouterVRFShowKeepsOutputThatIsNotJSON(t *testing.T) {
	output := "{\n  \"peers\": {\n    \"169.254.10.2\": {\n      \"state\": \"Established\",\n    }\n  }\n}"
	body, _ := json.Marshal(map[string]interface{}{"code": 200, "data": map[string]interface{}{"command": "bgp-summary", "output": output, "readAt": "x"}})
	d, failed, _ := readShow(t, map[string]interface{}{"router_id": 7, "vrf_id": 3, "command": "bgp-summary"}, http.StatusOK, string(body))
	if failed {
		t.Fatal("read failed")
	}
	if d.Get("output") != output || d.Get("output_json") != "" {
		t.Errorf("output = %q, output_json = %q", d.Get("output"), d.Get("output_json"))
	}
}

func TestCloudRoutingRouterVRFShowSendsArguments(t *testing.T) {
	ok := `{"code":200,"data":{"command":"x","output":"{}","readAt":"x"}}`
	for _, tc := range []struct {
		raw  map[string]interface{}
		sent map[string]interface{}
	}{
		{map[string]interface{}{"command": "bgp-neighbor", "neighbor": "169.254.10.2"}, map[string]interface{}{"command": "bgp-neighbor", "neighbor": "169.254.10.2"}},
		{map[string]interface{}{"command": "route", "address": "2001:db8::1"}, map[string]interface{}{"command": "route", "address": "2001:db8::1"}},
		{map[string]interface{}{"command": "route"}, map[string]interface{}{"command": "route"}},
	} {
		tc.raw["router_id"], tc.raw["vrf_id"] = 7, 3
		_, failed, fake := readShow(t, tc.raw, http.StatusOK, ok)
		if failed || len(fake.bodies) != 1 {
			t.Fatalf("%v: failed %v, %d requests", tc.raw, failed, len(fake.bodies))
		}
		if len(fake.bodies[0]) != len(tc.sent) {
			t.Errorf("sent %v, want %v", fake.bodies[0], tc.sent)
		}
		for k, v := range tc.sent {
			if fake.bodies[0][k] != v {
				t.Errorf("sent %v, want %v", fake.bodies[0], tc.sent)
			}
		}
	}
}

// Invalid argument combinations fail before any request.
func TestCloudRoutingRouterVRFShowRejectsArgumentsBeforeCalling(t *testing.T) {
	for _, raw := range []map[string]interface{}{
		{"command": "bgp-neighbor"},
		{"command": "bgp-summary", "neighbor": "169.254.10.2"},
		{"command": "bgp-neighbor", "neighbor": "169.254.10.2", "address": "10.0.0.1"},
	} {
		raw["router_id"], raw["vrf_id"] = 7, 3
		d, failed, fake := readShow(t, raw, http.StatusOK, `{"code":200,"data":{}}`)
		if !failed {
			t.Errorf("%v: read succeeded", raw)
		}
		if len(fake.requests) != 0 || d.Id() != "" {
			t.Errorf("%v: requests %v, id %q", raw, fake.requests, d.Id())
		}
	}
}

func TestCloudRoutingRouterVRFShowValidatesCommand(t *testing.T) {
	r := dataSourceCloudRoutingRouterVRFShow()
	for _, command := range routerShowCommands {
		if diags := r.Validate(terraform.NewResourceConfigRaw(map[string]interface{}{"router_id": 7, "vrf_id": 3, "command": command})); diags.HasError() {
			t.Errorf("%s rejected: %v", command, diags)
		}
	}
	for _, raw := range []map[string]interface{}{
		{"command": "running-config"},
		{"command": "clear bgp *"},
		{"command": "BGP-SUMMARY"},
		{"command": ""},
		{"command": "bgp-neighbor", "neighbor": "2001:db8::1"},
		{"command": "route", "address": "10.0.0.0/8"},
	} {
		raw["router_id"], raw["vrf_id"] = 7, 3
		if diags := r.Validate(terraform.NewResourceConfigRaw(raw)); !diags.HasError() {
			t.Errorf("%v accepted", raw)
		}
	}
	want := []string{"bgp-summary", "bgp-neighbor", "route", "route-summary", "interface-brief", "ospf-neighbor", "ospf-interface"}
	if strings.Join(routerShowCommands, ",") != strings.Join(want, ",") {
		t.Errorf("allow-list = %v, want the API's %v", routerShowCommands, want)
	}
}

func TestCloudRoutingRouterVRFShowReturnsErrors(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusInternalServerError, http.StatusServiceUnavailable} {
		d, failed, fake := readShow(t, map[string]interface{}{"router_id": 7, "vrf_id": 3, "command": "bgp-summary"}, status, `{"code":0,"message":"no"}`)
		if !failed {
			t.Errorf("%d: read succeeded", status)
		}
		if d.Id() != "" {
			t.Errorf("%d: id = %q, want empty", status, d.Id())
		}
		if len(fake.requests) != 1 {
			t.Errorf("%d: %d requests, want 1", status, len(fake.requests))
		}
	}
}
