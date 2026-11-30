package netactuate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

func fakeNeighborServer(t *testing.T, routerID, getStatus int, getData string, put chan<- []byte) *httptest.Server {
	path := fmt.Sprintf("/cloud-routing/routers/%d/config/vrfs/7/bgp/neighbors/3", routerID)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			w.WriteHeader(getStatus)
			w.Write([]byte(`{"code":` + fmt.Sprint(getStatus) + `,"data":` + getData + `}`))
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			put <- body
			w.Write([]byte(`{"code":200,"data":{"neighborId":3}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func neighborUpdateData(t *testing.T, routerID int) *schema.ResourceData {
	d := schema.TestResourceDataRaw(t, resourceRouterVRFBGPNeighbor().Schema, map[string]interface{}{
		"router_id":    routerID,
		"vrf_id":       7,
		"name":         "n1",
		"address":      "192.0.2.1",
		"remote_asn":   65001,
		"ipv4_enabled": true,
	})
	d.SetId(fmt.Sprintf("%d/7/3", routerID))
	return d
}

const neighborGetNoTimers = `{"neighborId":3,"name":"n1","address":"192.0.2.1","isShutdown":false,"doAsOverride":false,"doNextHelpSelf":true,"enabledIpVersion":{"ipv4":true,"ipv6":false},"asn":{"remote":65001},"import":{"doDefaultDrop":false,"rules":[]},"export":{"doDefaultDrop":false,"rules":[]},"source":{"address":null}}`

const neighborGetWithTimers = `{"neighborId":3,"name":"n1","address":"192.0.2.1","isShutdown":false,"doAsOverride":false,"doNextHelpSelf":true,"enabledIpVersion":{"ipv4":true,"ipv6":false},"asn":{"remote":65001},"import":{"doDefaultDrop":false,"rules":[]},"export":{"doDefaultDrop":false,"rules":[]},"source":{"address":null},"timers":{"keepalive":10,"holdtime":30},"bfd":{"enabled":true}}`

const neighborPutV049 = `{"address":"192.0.2.1","isShutdown":false,"doAsOverride":false,"doNextHelpSelf":true,"enabledIpVersion":{"ipv4":true,"ipv6":false},"asn":{"remote":65001},"import":{"doDefaultDrop":false},"export":{"doDefaultDrop":false},"name":"n1"}`

func waitNeighborPut(t *testing.T, put <-chan []byte) string {
	t.Helper()
	select {
	case body := <-put:
		return string(body)
	case <-time.After(10 * time.Second):
		t.Fatal("no PUT")
	}
	return ""
}

func TestRouterVRFBGPNeighborUpdateCarriesTimersAndBFD(t *testing.T) {
	put := make(chan []byte, 1)
	srv := fakeNeighborServer(t, 995101, http.StatusOK, neighborGetWithTimers, put)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	go resourceRouterVRFBGPNeighborUpdate(context.Background(), neighborUpdateData(t, 995101), clients)

	body := waitNeighborPut(t, put)
	for _, want := range []string{`"timers":{"keepalive":10,"holdtime":30}`, `"bfd":{"enabled":true}`} {
		if !strings.Contains(body, want) {
			t.Errorf("PUT body = %s, want it to contain %s", body, want)
		}
	}
}

func TestRouterVRFBGPNeighborUpdateV049BodyUnchanged(t *testing.T) {
	put := make(chan []byte, 1)
	srv := fakeNeighborServer(t, 995102, http.StatusOK, neighborGetNoTimers, put)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	go resourceRouterVRFBGPNeighborUpdate(context.Background(), neighborUpdateData(t, 995102), clients)

	if body := waitNeighborPut(t, put); body != neighborPutV049 {
		t.Fatalf("PUT body = %s\nwant      %s", body, neighborPutV049)
	}
}

func TestRouterVRFBGPNeighborUpdateGetErrorSendsNoPut(t *testing.T) {
	t.Parallel()
	put := make(chan []byte, 1)
	srv := fakeNeighborServer(t, 995103, http.StatusInternalServerError, `null`, put)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	done := make(chan diag.Diagnostics, 1)
	go func() {
		done <- resourceRouterVRFBGPNeighborUpdate(context.Background(), neighborUpdateData(t, 995103), clients)
	}()

	select {
	case diags := <-done:
		if !diags.HasError() {
			t.Fatal("want an error")
		}
	case body := <-put:
		t.Fatalf("unexpected PUT %s", body)
	case <-time.After(routerQueryDelay + 30*time.Second):
		t.Fatal("Update did not return")
	}
	select {
	case body := <-put:
		t.Fatalf("unexpected PUT %s", body)
	default:
	}
}

// ctyFromRaw converts a raw config value to ty, null when raw is nil.
func ctyFromRaw(t *testing.T, v interface{}, ty cty.Type) cty.Value {
	t.Helper()
	if v == nil {
		return cty.NullVal(ty)
	}
	switch {
	case ty.IsObjectType():
		m := v.(map[string]interface{})
		vals := make(map[string]cty.Value)
		for name, aty := range ty.AttributeTypes() {
			vals[name] = ctyFromRaw(t, m[name], aty)
		}
		return cty.ObjectVal(vals)
	case ty.IsListType():
		l := v.([]interface{})
		if len(l) == 0 {
			return cty.ListValEmpty(ty.ElementType())
		}
		elems := make([]cty.Value, len(l))
		for i, e := range l {
			elems[i] = ctyFromRaw(t, e, ty.ElementType())
		}
		return cty.ListVal(elems)
	case ty == cty.String:
		return cty.StringVal(v.(string))
	case ty == cty.Number:
		return cty.NumberIntVal(int64(v.(int)))
	case ty == cty.Bool:
		return cty.BoolVal(v.(bool))
	}
	t.Fatalf("ctyFromRaw: unsupported type %s", ty.FriendlyName())
	return cty.NilVal
}

// routerAttrPriorState builds prior state with raw as RawConfig. A nil prior is a create.
func routerAttrPriorState(t *testing.T, r *schema.Resource, id string, prior map[string]string, raw map[string]interface{}) *terraform.InstanceState {
	t.Helper()
	state := &terraform.InstanceState{RawConfig: ctyFromRaw(t, raw, r.CoreConfigSchema().ImpliedType())}
	if prior != nil {
		state.ID = id
		state.Attributes = prior
	}
	return state
}

// routerAttrPlan runs the resource's diff, CustomizeDiff included.
func routerAttrPlan(t *testing.T, r *schema.Resource, id string, prior map[string]string, raw map[string]interface{}) (*terraform.InstanceDiff, error) {
	t.Helper()
	return r.Diff(context.Background(), routerAttrPriorState(t, r, id, prior, raw), terraform.NewResourceConfigRaw(raw), &ProviderClients{})
}

// routerAttrApplyData builds the ResourceData an apply passes to Create or Update.
func routerAttrApplyData(t *testing.T, r *schema.Resource, id string, prior map[string]string, raw map[string]interface{}) *schema.ResourceData {
	t.Helper()
	state := routerAttrPriorState(t, r, id, prior, raw)
	diff, err := r.Diff(context.Background(), state, terraform.NewResourceConfigRaw(raw), &ProviderClients{})
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if diff == nil {
		diff = &terraform.InstanceDiff{}
	}
	diff.RawConfig = state.RawConfig
	d, err := schema.InternalMap(r.Schema).Data(state, diff)
	if err != nil {
		t.Fatalf("Data: %v", err)
	}
	return d
}

// assertNoDiff fails on a plan error or any planned change.
func assertNoDiff(t *testing.T) func(*terraform.InstanceDiff, error) {
	t.Helper()
	return func(diff *terraform.InstanceDiff, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		if diff == nil {
			return
		}
		for k, a := range diff.Attributes {
			t.Errorf("unexpected diff %s: %q -> %q (computed %v)", k, a.Old, a.New, a.NewComputed)
		}
	}
}

func neighborStateV049() map[string]string {
	return map[string]string{
		"id":                  "110/7/3",
		"router_id":           "110",
		"vrf_id":              "7",
		"neighbor_id":         "3",
		"name":                "n1",
		"description":         "",
		"address":             "192.0.2.1",
		"remote_asn":          "65001",
		"is_shutdown":         "false",
		"do_as_override":      "false",
		"do_next_hop_self":    "true",
		"ipv4_enabled":        "true",
		"ipv6_enabled":        "false",
		"import_default_drop": "false",
		"export_default_drop": "false",
	}
}

func neighborConfig(extra map[string]interface{}) map[string]interface{} {
	raw := map[string]interface{}{
		"router_id":    110,
		"vrf_id":       7,
		"name":         "n1",
		"address":      "192.0.2.1",
		"remote_asn":   65001,
		"ipv4_enabled": true,
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func TestRouterVRFBGPNeighborNewAttributesPlanEmpty(t *testing.T) {
	assertNoDiff(t)(routerAttrPlan(t, resourceRouterVRFBGPNeighbor(), "110/7/3", neighborStateV049(), neighborConfig(nil)))

	refreshed := neighborStateV049()
	refreshed["timers_keepalive"] = "10"
	refreshed["timers_holdtime"] = "30"
	refreshed["bfd_enabled"] = "true"
	assertNoDiff(t)(routerAttrPlan(t, resourceRouterVRFBGPNeighbor(), "110/7/3", refreshed, neighborConfig(nil)))

	assertNoDiff(t)(routerAttrPlan(t, resourceRouterVRFBGPNeighbor(), "110/7/3", refreshed, neighborConfig(map[string]interface{}{
		"timers_keepalive": 10, "timers_holdtime": 30, "bfd_enabled": true,
	})))
}

func TestRouterVRFBGPNeighborTimersValidation(t *testing.T) {
	refreshed := neighborStateV049()
	refreshed["timers_keepalive"] = "30"
	refreshed["timers_holdtime"] = "90"
	refreshed["bfd_enabled"] = "false"

	for _, tc := range []struct {
		name    string
		prior   map[string]string
		config  map[string]interface{}
		wantErr bool
	}{
		{"create keepalive only, default holdtime too short", nil, map[string]interface{}{"timers_keepalive": 100}, true},
		{"create keepalive only", nil, map[string]interface{}{"timers_keepalive": 60}, false},
		{"create holdtime below 3x", nil, map[string]interface{}{"timers_keepalive": 10, "timers_holdtime": 20}, true},
		{"create holdtime 0", nil, map[string]interface{}{"timers_keepalive": 10, "timers_holdtime": 0}, false},
		{"create holdtime 3x", nil, map[string]interface{}{"timers_keepalive": 10, "timers_holdtime": 30}, false},
		{"update keepalive above current holdtime/3", refreshed, map[string]interface{}{"timers_keepalive": 40}, true},
		{"update keepalive within current holdtime", refreshed, map[string]interface{}{"timers_keepalive": 20}, false},
		{"update holdtime only", refreshed, map[string]interface{}{"timers_holdtime": 60}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := routerAttrPlan(t, resourceRouterVRFBGPNeighbor(), "110/7/3", tc.prior, neighborConfig(tc.config))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error %v", err, tc.wantErr)
			}
		})
	}
}

func TestRouterVRFBGPNeighborCreateTimersAndBFD(t *testing.T) {
	r := resourceRouterVRFBGPNeighbor()

	timers, bfd := routerVRFBGPNeighborTimersAndBFD(routerAttrApplyData(t, r, "", nil, neighborConfig(nil)), nil)
	if timers != nil || bfd != nil {
		t.Fatalf("unset: timers %+v, bfd %+v, want nil", timers, bfd)
	}

	d := routerAttrApplyData(t, r, "", nil, neighborConfig(map[string]interface{}{"timers_holdtime": 0, "bfd_enabled": false}))
	timers, bfd = routerVRFBGPNeighborTimersAndBFD(d, nil)
	if timers == nil || *timers != (gona.BGPNeighborTimers{Keepalive: 60, Holdtime: 0}) {
		t.Errorf("timers = %+v, want keepalive 60 holdtime 0", timers)
	}
	if bfd == nil || bfd.Enabled {
		t.Errorf("bfd = %+v, want enabled false", bfd)
	}
}

func TestRouterVRFBGPNeighborUpdateTimersMerge(t *testing.T) {
	r := resourceRouterVRFBGPNeighbor()
	refreshed := neighborStateV049()
	refreshed["timers_keepalive"] = "30"
	refreshed["timers_holdtime"] = "90"
	refreshed["bfd_enabled"] = "true"
	current := &gona.RouterVRFBGPNeighbor{Timers: &gona.BGPNeighborTimers{Keepalive: 30, Holdtime: 90}, BFD: &gona.BGPNeighborBFD{Enabled: true}}

	d := routerAttrApplyData(t, r, "110/7/3", refreshed, neighborConfig(map[string]interface{}{"timers_keepalive": 20}))
	timers, bfd := routerVRFBGPNeighborTimersAndBFD(d, current)
	if timers == nil || *timers != (gona.BGPNeighborTimers{Keepalive: 20, Holdtime: 90}) {
		t.Errorf("timers = %+v, want keepalive 20 holdtime 90", timers)
	}
	if bfd != current.BFD {
		t.Errorf("bfd = %+v, want the API's", bfd)
	}

	d = routerAttrApplyData(t, r, "110/7/3", refreshed, neighborConfig(map[string]interface{}{"timers_keepalive": 20}))
	timers, _ = routerVRFBGPNeighborTimersAndBFD(d, &gona.RouterVRFBGPNeighbor{})
	if timers == nil || *timers != (gona.BGPNeighborTimers{Keepalive: 20, Holdtime: 180}) {
		t.Errorf("no current timers: timers = %+v, want keepalive 20 holdtime 180", timers)
	}
}

func TestRouterVRFBGPNeighborUpdateSendsConfiguredTimersAndBFD(t *testing.T) {
	put := make(chan []byte, 1)
	srv := fakeNeighborServer(t, 995111, http.StatusOK, neighborGetWithTimers, put)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	prior := neighborStateV049()
	prior["id"] = "995111/7/3"
	prior["router_id"] = "995111"
	raw := neighborConfig(map[string]interface{}{"router_id": 995111, "timers_keepalive": 5, "timers_holdtime": 0, "bfd_enabled": false})
	d := routerAttrApplyData(t, resourceRouterVRFBGPNeighbor(), "995111/7/3", prior, raw)

	go resourceRouterVRFBGPNeighborUpdate(context.Background(), d, clients)

	body := waitNeighborPut(t, put)
	for _, want := range []string{`"timers":{"keepalive":5,"holdtime":0}`, `"bfd":{"enabled":false}`} {
		if !strings.Contains(body, want) {
			t.Errorf("PUT body = %s, want it to contain %s", body, want)
		}
	}
}

func TestRouterVRFBGPNeighborReadTimersAndBFD(t *testing.T) {
	for _, tc := range []struct {
		name, get           string
		keepalive, holdtime string
		bfd                 string
	}{
		{"set", neighborGetWithTimers, "10", "30", "true"},
		{"none", strings.Replace(neighborGetWithTimers, `"timers":{"keepalive":10,"holdtime":30},"bfd":{"enabled":true}`, `"timers":null,"bfd":{"enabled":false}`, 1), "60", "180", "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := fakeNeighborServer(t, 995112, http.StatusOK, tc.get, nil)
			clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

			d := resourceRouterVRFBGPNeighbor().Data(&terraform.InstanceState{ID: "995112/7/3"})
			if diags := resourceRouterVRFBGPNeighborRead(context.Background(), d, clients); diags.HasError() {
				t.Fatalf("Read: %v", diags)
			}
			state := d.State().Attributes
			if state["timers_keepalive"] != tc.keepalive || state["timers_holdtime"] != tc.holdtime || state["bfd_enabled"] != tc.bfd {
				t.Fatalf("state keepalive %s holdtime %s bfd %s, want %s %s %s", state["timers_keepalive"], state["timers_holdtime"], state["bfd_enabled"], tc.keepalive, tc.holdtime, tc.bfd)
			}
		})
	}
}

func TestRouterVRFBGPNeighborNeedsAnAddressFamily(t *testing.T) {
	_, err := routerAttrPlan(t, resourceRouterVRFBGPNeighbor(), "", nil, neighborConfig(map[string]interface{}{"ipv4_enabled": false}))
	if err == nil || !strings.Contains(err.Error(), "ipv4_enabled or ipv6_enabled") {
		t.Fatalf("err = %v, want the address family error", err)
	}
	if _, err := routerAttrPlan(t, resourceRouterVRFBGPNeighbor(), "", nil, neighborConfig(map[string]interface{}{"ipv4_enabled": false, "ipv6_enabled": true})); err != nil {
		t.Fatalf("ipv6 only: %v", err)
	}
}
