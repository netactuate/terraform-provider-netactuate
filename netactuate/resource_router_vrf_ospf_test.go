package netactuate

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

type ospfAnswer struct {
	code int
	body string
}

var (
	ospfOK          = ospfAnswer{200, `{"code":200}`}
	ospfNotStored   = ospfAnswer{200, `{"code":200,"data":{"enabled":false,"areas":[],"interfaces":[]}}`}
	ospfServerError = ospfAnswer{500, routerErrorBody}

	ospfNetworkMode = ospfAnswer{200, `{"code":200,"data":{"enabled":true,"ospfRouterId":"192.0.2.1","areas":[
		{"areaId":0,"networks":[{"network":{"cidr":"10.0.0.0/24","addr":"10.0.0.0","prefix":24}},{"network":{"cidr":"10.1.0.0/16","addr":"10.1.0.0","prefix":16}}]},
		{"areaId":"0.0.0.1","networks":[{"network":"10.2.0.0/24"}]}],"interfaces":[]}}`}
	ospfInterfaceMode = ospfAnswer{200, `{"code":200,"data":{"enabled":true,"ospfRouterId":"192.0.2.1","areas":[
		{"areaId":1,"networks":[]}],"interfaces":[
		{"area":1,"type":"point-to-point","cost":10,"hello":10,"dead":40,"passive":false,"interfaceId":12},
		{"area":1,"type":"broadcast","cost":5,"hello":2,"dead":8,"passive":true,"tunnelId":3}]}}`}
)

// fakeOSPFAPI scripts the OSPF endpoints. Each GET answer is used once and the last repeats.
type fakeOSPFAPI struct {
	t    *testing.T
	gets []ospfAnswer
	put  ospfAnswer
	del  ospfAnswer

	mu      sync.Mutex
	calls   []string
	putBody string
	nGet    int
}

func (f *fakeOSPFAPI) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// lock stands in for lockRouter without the unlock delay.
func (f *fakeOSPFAPI) lock(int) func() {
	f.record("lock")
	return func() { f.record("unlock") }
}

func (f *fakeOSPFAPI) clients() *ProviderClients {
	const path = "/cloud-routing/routers/1/config/vrfs/5/ospf"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		write := func(a ospfAnswer) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(a.code)
			w.Write([]byte(a.body))
		}
		if r.URL.Path != path {
			f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.Method {
		case http.MethodGet:
			f.calls = append(f.calls, "get")
			a := f.gets[len(f.gets)-1]
			if f.nGet < len(f.gets) {
				a = f.gets[f.nGet]
			}
			f.nGet++
			write(a)
		case http.MethodPut:
			f.calls = append(f.calls, "put")
			body, _ := io.ReadAll(r.Body)
			f.putBody = string(body)
			write(f.put)
		case http.MethodDelete:
			f.calls = append(f.calls, "delete")
			write(f.del)
		default:
			f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	f.t.Cleanup(srv.Close)
	return &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}
}

func (f *fakeOSPFAPI) wantCalls(t *testing.T, want ...string) {
	t.Helper()
	f.mu.Lock()
	got := append([]string(nil), f.calls...)
	f.mu.Unlock()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v\nwant    %v", got, want)
	}
}

func ospfArea(id string, networks ...interface{}) map[string]interface{} {
	return map[string]interface{}{"area_id": id, "networks": networks}
}

func ospfConfig(extra map[string]interface{}) map[string]interface{} {
	raw := map[string]interface{}{
		"router_id": 1,
		"vrf_id":    5,
		"area":      []interface{}{ospfArea("0", "10.0.0.0/24", "10.1.0.0/16"), ospfArea("0.0.0.1", "10.2.0.0/24")},
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func ospfInterfaceConfig(extra map[string]interface{}) map[string]interface{} {
	raw := ospfConfig(map[string]interface{}{
		"area": []interface{}{ospfArea("1")},
		"interface": []interface{}{
			map[string]interface{}{"interface_id": 12, "area": "1", "network_type": "point-to-point"},
			map[string]interface{}{"tunnel_id": 3, "area": "1", "network_type": "broadcast", "cost": 5, "hello_interval": 2, "dead_interval": 8, "passive": true},
		},
	})
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func ospfRawConfig(raw map[string]interface{}) cty.Value {
	routerID := cty.NullVal(cty.String)
	if v, ok := raw["ospf_router_id"].(string); ok {
		routerID = cty.StringVal(v)
	}
	return cty.ObjectVal(map[string]cty.Value{
		"router_id":      cty.NumberIntVal(1),
		"vrf_id":         cty.NumberIntVal(5),
		"ospf_router_id": routerID,
	})
}

// ospfPriorState builds prior state with raw as RawConfig.
func ospfPriorState(prior map[string]string, raw map[string]interface{}) *terraform.InstanceState {
	if prior == nil {
		return nil
	}
	return &terraform.InstanceState{ID: "1/5", Attributes: prior, RawConfig: ospfRawConfig(raw)}
}

func ospfPlan(prior map[string]string, raw map[string]interface{}) (*terraform.InstanceDiff, error) {
	return resourceRouterVRFOSPF().Diff(context.Background(), ospfPriorState(prior, raw), terraform.NewResourceConfigRaw(raw), &ProviderClients{})
}

// ospfApplyData builds the ResourceData an apply passes to Create or Update.
func ospfApplyData(t *testing.T, prior map[string]string, raw map[string]interface{}) *schema.ResourceData {
	t.Helper()
	r := resourceRouterVRFOSPF()
	state := ospfPriorState(prior, raw)
	diff, err := r.Diff(context.Background(), state, terraform.NewResourceConfigRaw(raw), &ProviderClients{})
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if diff == nil {
		diff = &terraform.InstanceDiff{}
	}
	diff.RawConfig = ospfRawConfig(raw)
	d, err := schema.InternalMap(r.Schema).Data(state, diff)
	if err != nil {
		t.Fatalf("Data: %v", err)
	}
	return d
}

func ospfReadState(t *testing.T, answer ospfAnswer) map[string]string {
	t.Helper()
	f := &fakeOSPFAPI{t: t, gets: []ospfAnswer{answer}}
	d := resourceRouterVRFOSPF().Data(&terraform.InstanceState{ID: "1/5"})
	if diags := resourceRouterVRFOSPFRead(context.Background(), d, f.clients()); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	if d.Id() != "1/5" {
		t.Fatalf("id = %q after Read, want 1/5", d.Id())
	}
	return d.State().Attributes
}

func wantEmptyOSPFPlan(t *testing.T, prior map[string]string, raw map[string]interface{}) {
	t.Helper()
	diff, err := ospfPlan(prior, raw)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if diff != nil && !diff.Empty() {
		for k, a := range diff.Attributes {
			t.Errorf("planned %s: %q -> %q (new computed %v)", k, a.Old, a.New, a.NewComputed)
		}
	}
}

func TestRouterVRFOSPFReadThenPlanIsEmpty(t *testing.T) {
	t.Run("network mode", func(t *testing.T) {
		state := ospfReadState(t, ospfNetworkMode)
		for k, want := range map[string]string{
			"ospf_router_id": "192.0.2.1", "area.#": "2", "area.0.area_id": "0", "area.0.networks.0": "10.0.0.0/24",
			"area.0.networks.1": "10.1.0.0/16", "area.1.area_id": "0.0.0.1", "area.1.networks.0": "10.2.0.0/24", "interface.#": "0",
		} {
			if state[k] != want {
				t.Errorf("%s = %q, want %q", k, state[k], want)
			}
		}
		wantEmptyOSPFPlan(t, state, ospfConfig(nil))
	})
	t.Run("interface mode", func(t *testing.T) {
		state := ospfReadState(t, ospfInterfaceMode)
		for k, want := range map[string]string{
			"area.0.area_id": "1", "interface.0.interface_id": "12", "interface.0.tunnel_id": "0", "interface.0.area": "1",
			"interface.1.tunnel_id": "3", "interface.1.interface_id": "0", "interface.1.passive": "true", "interface.1.dead_interval": "8",
		} {
			if state[k] != want {
				t.Errorf("%s = %q, want %q", k, state[k], want)
			}
		}
		wantEmptyOSPFPlan(t, state, ospfInterfaceConfig(nil))
	})
	t.Run("derived router id kept without config", func(t *testing.T) {
		state := ospfReadState(t, ospfNetworkMode)
		wantEmptyOSPFPlan(t, state, ospfConfig(nil))
		diff, err := ospfPlan(state, ospfConfig(map[string]interface{}{"ospf_router_id": "192.0.2.9"}))
		if err != nil {
			t.Fatal(err)
		}
		if a := diff.Attributes["ospf_router_id"]; a == nil || a.New != "192.0.2.9" || a.RequiresNew {
			t.Errorf("ospf_router_id diff = %+v, want an in-place change to 192.0.2.9", a)
		}
	})
	t.Run("area written differently", func(t *testing.T) {
		state := ospfReadState(t, ospfInterfaceMode)
		raw := ospfInterfaceConfig(map[string]interface{}{"area": []interface{}{ospfArea("0.0.0.1")}})
		diff, err := ospfPlan(state, raw)
		if err != nil {
			t.Fatal(err)
		}
		if a := diff.Attributes["area.0.area_id"]; a == nil || a.Old != "1" || a.New != "0.0.0.1" || a.RequiresNew {
			t.Errorf("area_id diff = %+v, want an in-place 1 -> 0.0.0.1", a)
		}
	})
}

func TestRouterVRFOSPFRead(t *testing.T) {
	cases := []struct {
		name    string
		answer  ospfAnswer
		wantID  bool
		wantErr bool
	}{
		{"stored", ospfNetworkMode, true, false},
		{"not stored", ospfNotStored, false, false},
		{"router gone", ospfAnswer{404, routerGoneBody}, false, false},
		{"vrf gone", ospfAnswer{400, vrfGoneBody}, false, false},
		{"server error", ospfServerError, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeOSPFAPI{t: t, gets: []ospfAnswer{tc.answer}}
			prior := map[string]string{"router_id": "1", "vrf_id": "5", "ospf_router_id": "192.0.2.7", "area.#": "1", "area.0.area_id": "0"}
			d := resourceRouterVRFOSPF().Data(&terraform.InstanceState{ID: "1/5", Attributes: prior})

			diags := resourceRouterVRFOSPFRead(context.Background(), d, f.clients())

			if diags.HasError() != tc.wantErr {
				t.Errorf("diags = %v, want error %v", diags, tc.wantErr)
			}
			if kept := d.Id() == "1/5"; kept != tc.wantID {
				t.Errorf("id = %q, want kept %v", d.Id(), tc.wantID)
			}
			if tc.wantErr && d.Get("ospf_router_id") != "192.0.2.7" {
				t.Errorf("ospf_router_id = %v, want the state kept on error", d.Get("ospf_router_id"))
			}
			f.wantCalls(t, "get")
		})
	}
}

func TestRouterVRFOSPFCreate(t *testing.T) {
	f := &fakeOSPFAPI{t: t, gets: []ospfAnswer{ospfNotStored, ospfNetworkMode}, put: ospfOK}
	d := ospfApplyData(t, nil, ospfConfig(nil))

	if diags := createRouterVRFOSPF(context.Background(), d, f.clients(), f.lock); diags.HasError() {
		t.Fatalf("Create: %v", diags)
	}
	f.wantCalls(t, "lock", "get", "put", "unlock", "get")
	want := `{"enabled":true,"areas":[{"areaId":0,"networks":[{"network":"10.0.0.0/24"},{"network":"10.1.0.0/16"}]},{"areaId":"0.0.0.1","networks":[{"network":"10.2.0.0/24"}]}],"interfaces":[]}`
	if f.putBody != want {
		t.Errorf("PUT body = %s\nwant       %s", f.putBody, want)
	}
	if d.Id() != "1/5" || d.Get("ospf_router_id") != "192.0.2.1" {
		t.Errorf("id = %q, ospf_router_id = %v, want 1/5 and the derived 192.0.2.1", d.Id(), d.Get("ospf_router_id"))
	}
}

func TestRouterVRFOSPFCreateInterfaceMode(t *testing.T) {
	f := &fakeOSPFAPI{t: t, gets: []ospfAnswer{ospfNotStored, ospfInterfaceMode}, put: ospfOK}
	d := ospfApplyData(t, nil, ospfInterfaceConfig(map[string]interface{}{"ospf_router_id": "192.0.2.1"}))

	if diags := createRouterVRFOSPF(context.Background(), d, f.clients(), f.lock); diags.HasError() {
		t.Fatalf("Create: %v", diags)
	}
	want := `{"enabled":true,"ospfRouterId":"192.0.2.1","areas":[{"areaId":1,"networks":[]}],"interfaces":[` +
		`{"area":1,"type":"point-to-point","cost":10,"hello":10,"dead":40,"passive":false,"interfaceId":12},` +
		`{"area":1,"type":"broadcast","cost":5,"hello":2,"dead":8,"passive":true,"tunnelId":3}]}`
	if f.putBody != want {
		t.Errorf("PUT body = %s\nwant       %s", f.putBody, want)
	}
}

func TestRouterVRFOSPFCreateRefusesExistingConfig(t *testing.T) {
	f := &fakeOSPFAPI{t: t, gets: []ospfAnswer{ospfInterfaceMode}, put: ospfOK}
	d := ospfApplyData(t, nil, ospfConfig(nil))

	diags := createRouterVRFOSPF(context.Background(), d, f.clients(), f.lock)

	want := "OSPF is already configured on router 1 VRF 5; import it with terraform import <address> 1/5 instead of creating it"
	if !diags.HasError() || diagsText(diags) != want {
		t.Errorf("diags = %q\nwant      %q", diagsText(diags), want)
	}
	if d.Id() != "" {
		t.Errorf("id = %q, want none", d.Id())
	}
	f.wantCalls(t, "lock", "get", "unlock")
}

func TestRouterVRFOSPFCreateCheckErrorSendsNothing(t *testing.T) {
	for _, answer := range []ospfAnswer{ospfServerError, {400, vrfGoneBody}} {
		f := &fakeOSPFAPI{t: t, gets: []ospfAnswer{answer}, put: ospfOK}
		d := ospfApplyData(t, nil, ospfConfig(nil))

		if diags := createRouterVRFOSPF(context.Background(), d, f.clients(), f.lock); !diags.HasError() {
			t.Errorf("%d: want an error", answer.code)
		}
		if d.Id() != "" {
			t.Errorf("%d: id = %q, want none", answer.code, d.Id())
		}
		f.wantCalls(t, "lock", "get", "unlock")
	}
}

func TestRouterVRFOSPFCreatePutRefused(t *testing.T) {
	f := &fakeOSPFAPI{t: t, gets: []ospfAnswer{ospfNotStored}, put: ospfAnswer{400, `{"code":400,"message":"Your request is not valid.","errors":["Set an OSPF router ID or a VRF BGP/dummy address."]}`}}
	d := ospfApplyData(t, nil, ospfConfig(nil))

	diags := createRouterVRFOSPF(context.Background(), d, f.clients(), f.lock)
	if !diags.HasError() || !strings.Contains(diagsText(diags), "Set an OSPF router ID") {
		t.Errorf("diags = %v, want the API's refusal", diags)
	}
	if d.Id() != "" {
		t.Errorf("id = %q, want none", d.Id())
	}
	f.wantCalls(t, "lock", "get", "put", "unlock")
}

func TestRouterVRFOSPFUpdate(t *testing.T) {
	prior := ospfReadState(t, ospfNetworkMode)
	f := &fakeOSPFAPI{t: t, gets: []ospfAnswer{ospfNetworkMode}, put: ospfOK}
	d := ospfApplyData(t, prior, ospfConfig(map[string]interface{}{"area": []interface{}{ospfArea("0", "10.0.0.0/24")}}))

	if diags := updateRouterVRFOSPF(context.Background(), d, f.clients(), f.lock); diags.HasError() {
		t.Fatalf("Update: %v", diags)
	}
	f.wantCalls(t, "lock", "put", "unlock", "get")
	if want := `{"enabled":true,"areas":[{"areaId":0,"networks":[{"network":"10.0.0.0/24"}]}],"interfaces":[]}`; f.putBody != want {
		t.Errorf("PUT body = %s\nwant       %s", f.putBody, want)
	}
}

func TestRouterVRFOSPFUpdateError(t *testing.T) {
	f := &fakeOSPFAPI{t: t, gets: []ospfAnswer{ospfNetworkMode}, put: ospfServerError}
	d := ospfApplyData(t, ospfReadState(t, ospfNetworkMode), ospfConfig(nil))

	if diags := updateRouterVRFOSPF(context.Background(), d, f.clients(), f.lock); !diags.HasError() {
		t.Fatal("want an error")
	}
	f.wantCalls(t, "lock", "put", "unlock")
}

func TestRouterVRFOSPFDelete(t *testing.T) {
	cases := []struct {
		name    string
		answer  ospfAnswer
		wantErr bool
	}{
		{"deleted", ospfOK, false},
		{"router gone", ospfAnswer{404, routerGoneBody}, false},
		{"vrf gone", ospfAnswer{400, vrfGoneBody}, false},
		{"server error", ospfServerError, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeOSPFAPI{t: t, del: tc.answer}
			d := resourceRouterVRFOSPF().Data(&terraform.InstanceState{ID: "1/5"})

			diags := deleteRouterVRFOSPF(context.Background(), d, f.clients(), f.lock)

			if diags.HasError() != tc.wantErr {
				t.Errorf("diags = %v, want error %v", diags, tc.wantErr)
			}
			if kept := d.Id() == "1/5"; kept != tc.wantErr {
				t.Errorf("id = %q, want kept %v", d.Id(), tc.wantErr)
			}
			f.wantCalls(t, "lock", "delete", "unlock")
		})
	}
}

func TestRouterVRFOSPFImport(t *testing.T) {
	r := resourceRouterVRFOSPF()
	d := r.Data(&terraform.InstanceState{ID: "1/5"})
	if _, err := resourceRouterVRFOSPFImport(context.Background(), d, nil); err != nil {
		t.Fatal(err)
	}
	if d.Id() != "1/5" || d.Get("router_id") != 1 || d.Get("vrf_id") != 5 {
		t.Errorf("id = %q, router_id = %v, vrf_id = %v", d.Id(), d.Get("router_id"), d.Get("vrf_id"))
	}

	for _, bad := range []string{"1", "1/5/3", "a/5", "1/b", "", "/5"} {
		d := r.Data(&terraform.InstanceState{ID: bad})
		if _, err := resourceRouterVRFOSPFImport(context.Background(), d, nil); err == nil {
			t.Errorf("import %q: want an error", bad)
		}
	}
}

func TestRouterVRFOSPFImportWithoutOSPF(t *testing.T) {
	f := &fakeOSPFAPI{t: t, gets: []ospfAnswer{ospfNotStored}}
	d := resourceRouterVRFOSPF().Data(&terraform.InstanceState{ID: "1/5"})
	if _, err := resourceRouterVRFOSPFImport(context.Background(), d, f.clients()); err != nil {
		t.Fatal(err)
	}
	if diags := resourceRouterVRFOSPFRead(context.Background(), d, f.clients()); diags.HasError() || d.Id() != "" {
		t.Errorf("diags = %v, id = %q, want dropped", diags, d.Id())
	}
}

func TestRouterVRFOSPFCustomizeDiff(t *testing.T) {
	port := func(kv ...interface{}) map[string]interface{} {
		m := map[string]interface{}{"area": "1", "network_type": "broadcast"}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	withPorts := func(ports ...interface{}) map[string]interface{} {
		return ospfConfig(map[string]interface{}{"area": []interface{}{ospfArea("1")}, "interface": ports})
	}
	unknown := ipsecPeerUnknownValue
	cases := []struct {
		name    string
		raw     map[string]interface{}
		wantErr string
	}{
		{"network mode", ospfConfig(nil), ""},
		{"interface mode", ospfInterfaceConfig(nil), ""},
		{"neither id", withPorts(port()), "interface 0: set exactly one of interface_id and tunnel_id"},
		{"both ids", withPorts(port("interface_id", 12, "tunnel_id", 3)), "interface 0: set exactly one of interface_id and tunnel_id"},
		{"second port bad", withPorts(port("interface_id", 12), port()), "interface 1: set exactly one"},
		{"unknown interface_id", withPorts(port("interface_id", unknown)), ""},
		{"unknown tunnel_id", withPorts(port("tunnel_id", unknown)), ""},
		{"dead below twice hello", withPorts(port("interface_id", 12, "hello_interval", 10, "dead_interval", 19)), "interface 0: dead_interval (19) must be at least twice hello_interval (10)"},
		{"default dead below twice hello", withPorts(port("interface_id", 12, "hello_interval", 21)), "dead_interval (40) must be at least twice hello_interval (21)"},
		{"dead exactly twice hello", withPorts(port("interface_id", 12, "hello_interval", 20)), ""},
		{"unknown hello", withPorts(port("interface_id", 12, "hello_interval", unknown, "dead_interval", 2)), ""},
		{"unknown dead", withPorts(port("interface_id", 12, "hello_interval", 30, "dead_interval", unknown)), ""},
		{"mixed", ospfConfig(map[string]interface{}{"area": []interface{}{ospfArea("1"), ospfArea("2", "10.0.0.0/24")}, "interface": []interface{}{port("interface_id", 12)}}), "area 1: area networks and interface blocks can't be used together"},
		{"mixed with unknown networks", ospfConfig(map[string]interface{}{"area": []interface{}{map[string]interface{}{"area_id": "1", "networks": unknown}}, "interface": []interface{}{port("interface_id", 12)}}), ""},
		{"unknown interface list", ospfConfig(map[string]interface{}{"interface": unknown}), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ospfPlan(nil, tc.raw)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("err = %v, want none", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestRouterVRFOSPFAreaIDValidation(t *testing.T) {
	for _, ok := range []string{"0", "1", "4294967295", "0.0.0.0", "0.0.0.1", "255.255.255.255"} {
		if diags := validateOSPFAreaID(ok, nil); diags.HasError() {
			t.Errorf("%q refused: %v", ok, diags)
		}
	}
	for _, bad := range []string{"01", "00", "4294967296", "-1", "+1", "1.2.3", "1.2.3.4.5", "01.0.0.0", "256.0.0.0", "::1", "0x1", "1 ", ""} {
		if diags := validateOSPFAreaID(bad, nil); !diags.HasError() {
			t.Errorf("%q accepted", bad)
		}
	}

	validate := func(raw map[string]interface{}) string {
		return diagsText(resourceRouterVRFOSPF().Validate(terraform.NewResourceConfigRaw(raw)))
	}
	if got := validate(ospfConfig(map[string]interface{}{"area": []interface{}{ospfArea("01")}})); !strings.Contains(got, `"01" is not an OSPF area ID`) {
		t.Errorf("area_id 01: diags = %q", got)
	}
	raw := ospfInterfaceConfig(nil)
	raw["interface"].([]interface{})[0].(map[string]interface{})["area"] = "1.2.3"
	if got := validate(raw); !strings.Contains(got, `"1.2.3" is not an OSPF area ID`) {
		t.Errorf("interface area 1.2.3: diags = %q", got)
	}
	if got := validate(ospfInterfaceConfig(nil)); got != "" {
		t.Errorf("valid config: diags = %q", got)
	}
}

func TestRouterVRFOSPFValueValidation(t *testing.T) {
	for _, ok := range []string{"10.0.0.0/24", "0.0.0.0/0", "192.0.2.1/32"} {
		if diags := validateOSPFNetwork(ok, nil); diags.HasError() {
			t.Errorf("network %q refused: %v", ok, diags)
		}
	}
	for _, bad := range []string{"10.0.0.1/24", "10.0.0.0", "2001:db8::/32", "::ffff:10.0.0.0/120", "x"} {
		if diags := validateOSPFNetwork(bad, nil); !diags.HasError() {
			t.Errorf("network %q accepted", bad)
		}
	}
	if diags := validateOSPFRouterID("192.0.2.1", nil); diags.HasError() {
		t.Errorf("router id refused: %v", diags)
	}
	for _, bad := range []string{"192.0.2.1/32", "2001:db8::1", "::ffff:192.0.2.1", "", "192.0.2"} {
		if diags := validateOSPFRouterID(bad, nil); !diags.HasError() {
			t.Errorf("router id %q accepted", bad)
		}
	}
}

func TestRouterVRFOSPFSchema(t *testing.T) {
	r := resourceRouterVRFOSPF()
	if r.UpdateContext == nil || r.CustomizeDiff == nil || r.Importer == nil {
		t.Fatal("resource needs Update, CustomizeDiff and an importer")
	}
	if !strings.HasPrefix(r.Description, "Beta. The cloud router family is in beta") {
		t.Errorf("description = %q, want the Beta prefix", r.Description)
	}
	if len(r.Schema) != 5 {
		t.Errorf("schema has %d attributes, want 5", len(r.Schema))
	}
	for _, k := range []string{"router_id", "vrf_id"} {
		if s := r.Schema[k]; s == nil || s.Type != schema.TypeInt || !s.Required || !s.ForceNew {
			t.Errorf("%s = %+v, want Required+ForceNew Int", k, s)
		}
	}
	if s := r.Schema["ospf_router_id"]; s == nil || s.Type != schema.TypeString || !s.Optional || !s.Computed || s.ForceNew || s.Default != nil {
		t.Errorf("ospf_router_id = %+v, want Optional+Computed String", s)
	}
	if s := r.Schema["area"]; s == nil || s.Type != schema.TypeList || !s.Required || s.MinItems != 1 || s.ForceNew {
		t.Errorf("area = %+v, want a Required list with MinItems 1", s)
	}
	if s := r.Schema["interface"]; s == nil || s.Type != schema.TypeList || !s.Optional || s.ForceNew {
		t.Errorf("interface = %+v, want an Optional list", s)
	}
	area := r.Schema["area"].Elem.(*schema.Resource).Schema
	if s := area["area_id"]; s == nil || s.Type != schema.TypeString || !s.Required {
		t.Errorf("area_id = %+v", s)
	}
	if s := area["networks"]; s == nil || s.Type != schema.TypeList || !s.Optional {
		t.Errorf("networks = %+v", s)
	}
	port := r.Schema["interface"].Elem.(*schema.Resource).Schema
	defaults := map[string]interface{}{"cost": 10, "hello_interval": 10, "dead_interval": 40, "passive": false}
	for k, want := range defaults {
		if s := port[k]; s == nil || !s.Optional || s.Default != want {
			t.Errorf("%s = %+v, want Optional with Default %v", k, s, want)
		}
	}
	for _, k := range []string{"interface_id", "tunnel_id"} {
		if s := port[k]; s == nil || s.Type != schema.TypeInt || !s.Optional || s.Default != nil {
			t.Errorf("%s = %+v, want Optional Int with no Default", k, s)
		}
	}
	for _, k := range []string{"area", "network_type"} {
		if s := port[k]; s == nil || s.Type != schema.TypeString || !s.Required {
			t.Errorf("%s = %+v, want Required String", k, s)
		}
	}
	if len(port) != 8 || len(area) != 2 {
		t.Errorf("interface has %d attributes, area %d; want 8 and 2", len(port), len(area))
	}
	var walk func(prefix string, m map[string]*schema.Schema)
	walk = func(prefix string, m map[string]*schema.Schema) {
		for k, s := range m {
			if s.Description == "" {
				t.Errorf("%s%s has no description", prefix, k)
			}
			if s.ForceNew && prefix == "" && k != "router_id" && k != "vrf_id" {
				t.Errorf("%s is ForceNew", k)
			}
			if s.ForceNew && prefix != "" {
				t.Errorf("%s%s is ForceNew", prefix, k)
			}
			if e, ok := s.Elem.(*schema.Resource); ok {
				walk(prefix+k+".", e.Schema)
			}
		}
	}
	walk("", r.Schema)
	if _, ok := r.Schema["enabled"]; ok {
		t.Error("schema has enabled")
	}
}

// Removing ospf_router_id from config plans nothing until another change.
func TestRouterVRFOSPFRouterIDRemovedFromConfig(t *testing.T) {
	explicit := ospfConfig(map[string]interface{}{"ospf_router_id": "192.0.2.9"})
	state := ospfReadState(t, ospfAnswer{200, strings.Replace(ospfNetworkMode.body, "192.0.2.1", "192.0.2.9", 1)})
	if state["ospf_router_id"] != "192.0.2.9" {
		t.Fatalf("ospf_router_id = %q, want 192.0.2.9", state["ospf_router_id"])
	}
	wantEmptyOSPFPlan(t, state, explicit)

	wantEmptyOSPFPlan(t, state, ospfConfig(nil))

	areaChange := map[string]interface{}{"area": []interface{}{ospfArea("0", "10.0.0.0/24")}}
	newComputed := func(raw map[string]interface{}) bool {
		t.Helper()
		diff, err := ospfPlan(state, raw)
		if err != nil {
			t.Fatal(err)
		}
		a := diff.Attributes["ospf_router_id"]
		return a != nil && a.NewComputed
	}

	if !newComputed(ospfConfig(areaChange)) {
		t.Error("area change without ospf_router_id: want ospf_router_id known after apply")
	}
	f := &fakeOSPFAPI{t: t, gets: []ospfAnswer{ospfNetworkMode}, put: ospfOK}
	d := ospfApplyData(t, state, ospfConfig(areaChange))
	if diags := updateRouterVRFOSPF(context.Background(), d, f.clients(), f.lock); diags.HasError() {
		t.Fatalf("Update: %v", diags)
	}
	if strings.Contains(f.putBody, "ospfRouterId") {
		t.Errorf("PUT body = %s, want no ospfRouterId", f.putBody)
	}

	ifaceState := ospfReadState(t, ospfInterfaceMode)
	raw := ospfInterfaceConfig(nil)
	raw["interface"].([]interface{})[0].(map[string]interface{})["cost"] = 20
	diff, err := ospfPlan(ifaceState, raw)
	if err != nil {
		t.Fatal(err)
	}
	if a := diff.Attributes["ospf_router_id"]; a == nil || !a.NewComputed {
		t.Errorf("interface change without ospf_router_id: diff = %+v, want known after apply", a)
	}

	withID := ospfConfig(map[string]interface{}{"ospf_router_id": "192.0.2.9", "area": areaChange["area"]})
	if newComputed(withID) {
		t.Error("area change with ospf_router_id set: want it known")
	}
	f = &fakeOSPFAPI{t: t, gets: []ospfAnswer{ospfNetworkMode}, put: ospfOK}
	d = ospfApplyData(t, state, withID)
	if diags := updateRouterVRFOSPF(context.Background(), d, f.clients(), f.lock); diags.HasError() {
		t.Fatalf("Update: %v", diags)
	}
	if !strings.Contains(f.putBody, `"ospfRouterId":"192.0.2.9"`) {
		t.Errorf("PUT body = %s, want ospfRouterId 192.0.2.9", f.putBody)
	}

	if diff, err := ospfPlan(nil, ospfConfig(nil)); err != nil || diff.Attributes["ospf_router_id"] == nil || !diff.Attributes["ospf_router_id"].NewComputed {
		t.Errorf("create: err = %v", err)
	}
}
