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

const (
	vrrpInterfacesPath = "/cloud-routing/routers/1/config/vrfs/5/interfaces"
	vrrpGroupsPath     = "/cloud-routing/routers/1/config/vrfs/5/vrrp-groups"
)

var (
	vrrpServerError = firewallAnswer{500, routerErrorBody}
	vrrpNotFound    = firewallAnswer{404, `{"code":404,"message":"The cloud router does not exist."}`}
	vrrpEmptyList   = firewallAnswer{200, `{"code":200,"data":[]}`}
	vrrpInterfaces  = firewallAnswer{200, `{"code":200,"data":{"3":{"interfaceId":3,"type":"dummy","name":"lan","ipv4Cidr":"10.0.0.2/24"}}}`}

	vrrpGroupListed = firewallAnswer{200, `{"code":200,"data":[
		{"vrrpGroupId":20,"name":"other","interfaceId":3,"vrid":9,"priority":100,"virtualAddresses":["10.0.0.9/24"],"preempt":true,"advertiseIntervalSeconds":1,"authentication":null},
		{"vrrpGroupId":21,"name":"lan-gw","interfaceId":3,"vrid":10,"priority":150,"virtualAddresses":["10.0.0.1/24","2001:db8::1:0:0:0:1/64"],"preempt":false,"advertiseIntervalSeconds":2,"authentication":"********"}]}`}
	vrrpGroupNoAuth = firewallAnswer{200, `{"code":200,"data":[
		{"vrrpGroupId":21,"name":"lan-gw","interfaceId":3,"vrid":10,"priority":150,"virtualAddresses":["10.0.0.1/24","2001:db8::1:0:0:0:1/64"],"preempt":false,"advertiseIntervalSeconds":2,"authentication":null}]}`}
	vrrpGroupDefaults = firewallAnswer{200, `{"code":200,"data":[
		{"vrrpGroupId":21,"name":"lan-gw","interfaceId":3,"vrid":10,"priority":100,"virtualAddresses":["10.0.0.1/24"],"preempt":true,"advertiseIntervalSeconds":1,"authentication":null}]}`}
	vrrpCreated = firewallAnswer{200, `{"code":200,"data":{"vrrpGroupId":21}}`}
)

// fakeVRRPAPI scripts the interface list and VRRP endpoints.
type fakeVRRPAPI struct {
	t       *testing.T
	answers map[string][]firewallAnswer

	mu     sync.Mutex
	calls  []string
	bodies []string
	n      map[string]int
}

func (f *fakeVRRPAPI) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeVRRPAPI) lock(int) func() {
	f.record("lock")
	return func() { f.record("unlock") }
}

func (f *fakeVRRPAPI) clients() *ProviderClients {
	f.n = map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var kind string
		switch {
		case r.URL.Path == vrrpInterfacesPath:
			kind = "interfaces"
		case r.URL.Path == vrrpGroupsPath:
			kind = "groups"
		case strings.HasPrefix(r.URL.Path, vrrpGroupsPath+"/"):
			kind = "group"
		}
		key := r.Method + " " + kind
		answers := f.answers[key]
		if kind == "" || len(answers) == 0 {
			f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		call := key
		if kind == "group" {
			call = r.Method + " " + r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		}
		f.calls = append(f.calls, call)
		if body, _ := io.ReadAll(r.Body); len(body) > 0 {
			f.bodies = append(f.bodies, string(body))
		}
		a := answers[len(answers)-1]
		if f.n[key] < len(answers) {
			a = answers[f.n[key]]
		}
		f.n[key]++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(a.code)
		w.Write([]byte(a.body))
	}))
	f.t.Cleanup(srv.Close)
	return &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}
}

func (f *fakeVRRPAPI) wantCalls(t *testing.T, want ...string) {
	t.Helper()
	f.mu.Lock()
	got := append([]string(nil), f.calls...)
	f.mu.Unlock()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v\nwant    %v", got, want)
	}
}

func (f *fakeVRRPAPI) wantBodies(t *testing.T, want ...string) {
	t.Helper()
	f.mu.Lock()
	got := append([]string(nil), f.bodies...)
	f.mu.Unlock()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("bodies = %v\nwant     %v", got, want)
	}
}

// vrrpGroupConfig matches vrrpGroupListed, with the IPv6 address spelled differently.
func vrrpGroupConfig(extra map[string]interface{}) map[string]interface{} {
	raw := map[string]interface{}{
		"router_id":                  1,
		"vrf_id":                     5,
		"name":                       "lan-gw",
		"interface_id":               3,
		"vrid":                       10,
		"priority":                   150,
		"preempt":                    false,
		"advertise_interval_seconds": 2,
		"virtual_addresses":          []interface{}{"10.0.0.1/24", "2001:DB8:0:1::1/64"},
		"authentication":             "s3cret",
	}
	for k, v := range extra {
		if v == nil {
			delete(raw, k)
			continue
		}
		raw[k] = v
	}
	return raw
}

func vrrpPlan(t *testing.T, state *terraform.InstanceState, raw map[string]interface{}) *terraform.InstanceDiff {
	t.Helper()
	diff, err := resourceRouterVRFVRRPGroup().Diff(context.Background(), state, terraform.NewResourceConfigRaw(raw), &ProviderClients{})
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	return diff
}

func wantEmptyPlan(t *testing.T, diff *terraform.InstanceDiff) {
	t.Helper()
	if diff != nil && !diff.Empty() {
		for k, a := range diff.Attributes {
			t.Errorf("planned %s: %q -> %q", k, a.Old, a.New)
		}
	}
}

func TestRouterVRFVRRPGroupSchema(t *testing.T) {
	r := resourceRouterVRFVRRPGroup()
	if !strings.HasPrefix(r.Description, "Beta. The cloud router family is in beta: behaviour and schema may change. ") {
		t.Error("description lacks the beta prefix")
	}
	for k, s := range r.Schema {
		want := k == "router_id" || k == "vrf_id"
		if s.ForceNew != want {
			t.Errorf("%s ForceNew = %v, want %v", k, s.ForceNew, want)
		}
	}
	if !r.Schema["authentication"].Sensitive {
		t.Error("authentication is not Sensitive")
	}
	for k, want := range map[string]interface{}{"priority": 100, "preempt": true, "advertise_interval_seconds": 1} {
		if r.Schema[k].Default != want {
			t.Errorf("%s Default = %v, want %v (the API's)", k, r.Schema[k].Default, want)
		}
	}
}

func TestRouterVRFVRRPGroupValueValidation(t *testing.T) {
	for _, v := range []string{"10.0.0.1/24", "10.0.0.1/32", "2001:db8::1/64", "2001:DB8::1/64", "fe80::1/64"} {
		if diags := validateVRRPVirtualAddress(v, nil); diags.HasError() {
			t.Errorf("address %q refused: %v", v, diags)
		}
	}
	for _, v := range []string{"", "10.0.0.1", "10.0.0.1/33", "010.0.0.1/24", "10.0.0.1/024", "::ffff:10.0.0.1/120", "fe80::1%eth0/64", "host/24", " 10.0.0.1/24"} {
		if diags := validateVRRPVirtualAddress(v, nil); !diags.HasError() {
			t.Errorf("address %q accepted", v)
		}
	}
	for _, v := range []string{"a", "s3cret", "12345678", "!~#$%^&*", "*******"} {
		if diags := validateVRRPAuthentication(v, nil); diags.HasError() {
			t.Errorf("password %q refused: %v", v, diags)
		}
	}
	for _, v := range []string{"", "123456789", "two words", "tab\t", "café", "********"} {
		if diags := validateVRRPAuthentication(v, nil); !diags.HasError() {
			t.Errorf("password %q accepted", v)
		}
	}
}

func TestRouterVRFVRRPGroupPlanValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		extra   map[string]interface{}
		wantErr string
	}{
		{"valid", nil, ""},
		{"minimal", map[string]interface{}{"priority": nil, "preempt": nil, "advertise_interval_seconds": nil, "authentication": nil}, ""},
		{"same address twice", map[string]interface{}{"virtual_addresses": []interface{}{"2001:db8::1/64", "2001:DB8::1/64"}}, "are the same address"},
		{"same address other prefix", map[string]interface{}{"virtual_addresses": []interface{}{"10.0.0.1/24", "10.0.0.1/32"}}, ""},
		{"no addresses", map[string]interface{}{"virtual_addresses": []interface{}{}}, "virtual_addresses"},
		{"vrid 0", map[string]interface{}{"vrid": 0}, "vrid"},
		{"vrid 256", map[string]interface{}{"vrid": 256}, "vrid"},
		{"priority 255", map[string]interface{}{"priority": 255}, "priority"},
		{"priority 0", map[string]interface{}{"priority": 0}, "priority"},
		{"interval 256", map[string]interface{}{"advertise_interval_seconds": 256}, "advertise_interval_seconds"},
		{"long name", map[string]interface{}{"name": strings.Repeat("x", 65)}, "name"},
		{"masked password", map[string]interface{}{"authentication": "********"}, "can't be used"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := resourceRouterVRFVRRPGroup()
			c := terraform.NewResourceConfigRaw(vrrpGroupConfig(tc.extra))
			diags := r.Validate(c)
			var err error
			if !diags.HasError() {
				_, err = r.Diff(context.Background(), nil, c, &ProviderClients{})
			}
			var text []string
			for _, d := range diags {
				text = append(text, d.Summary+" "+d.Detail+" "+strings.Join(attrPathSteps(d.AttributePath), "."))
			}
			if err != nil {
				text = append(text, err.Error())
			}
			got := strings.Join(text, "\n")
			switch {
			case tc.wantErr == "" && got != "":
				t.Errorf("refused: %s", got)
			case tc.wantErr != "" && !strings.Contains(got, tc.wantErr):
				t.Errorf("errors = %q, want one containing %q", got, tc.wantErr)
			}
		})
	}
}

func TestRouterVRFVRRPGroupReadPlansEmpty(t *testing.T) {
	f := &fakeVRRPAPI{t: t, answers: map[string][]firewallAnswer{"GET groups": {vrrpGroupListed}}}
	r := resourceRouterVRFVRRPGroup()
	d := schema.TestResourceDataRaw(t, r.Schema, vrrpGroupConfig(nil))
	d.SetId("1/5/21")

	if diags := resourceRouterVRFVRRPGroupRead(context.Background(), d, f.clients()); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	f.wantCalls(t, "GET groups")
	got := d.State().Attributes
	for k, want := range map[string]string{"vrrp_group_id": "21", "name": "lan-gw", "interface_id": "3", "vrid": "10", "priority": "150",
		"preempt": "false", "advertise_interval_seconds": "2", "authentication": "s3cret", "virtual_addresses.#": "2"} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}
	set := d.Get("virtual_addresses").(*schema.Set)
	if !set.Contains("2001:DB8:0:1::1/64") || !set.Contains("10.0.0.1/24") {
		t.Errorf("virtual_addresses = %v, want the configured spelling", set.List())
	}
	wantEmptyPlan(t, vrrpPlan(t, d.State(), vrrpGroupConfig(nil)))
}

func TestRouterVRFVRRPGroupReadAfterImport(t *testing.T) {
	f := &fakeVRRPAPI{t: t, answers: map[string][]firewallAnswer{"GET groups": {vrrpGroupListed}}}
	r := resourceRouterVRFVRRPGroup()
	d := r.Data(&terraform.InstanceState{ID: "1/5/21"})
	if diags := resourceRouterVRFVRRPGroupRead(context.Background(), d, f.clients()); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	if d.Get("authentication") != "********" || d.Get("router_id") != 1 || d.Get("vrf_id") != 5 {
		t.Errorf("state = %v", d.State().Attributes)
	}
	if set := d.Get("virtual_addresses").(*schema.Set); !set.Contains("2001:db8::1:0:0:0:1/64") {
		t.Errorf("virtual_addresses = %v, want the API's spelling", set.List())
	}

	diff := vrrpPlan(t, d.State(), vrrpGroupConfig(map[string]interface{}{"virtual_addresses": []interface{}{"10.0.0.1/24", "2001:db8::1:0:0:0:1/64"}}))
	if diff == nil || len(diff.Attributes) != 1 || diff.Attributes["authentication"] == nil || diff.RequiresNew() {
		t.Errorf("plan after import = %v, want an in-place authentication change only", diff)
	}

	diff = vrrpPlan(t, d.State(), vrrpGroupConfig(map[string]interface{}{"authentication": nil, "virtual_addresses": []interface{}{"10.0.0.1/24", "2001:db8::1:0:0:0:1/64"}}))
	if diff == nil || diff.Attributes["authentication"] == nil || diff.Attributes["authentication"].New != "" {
		t.Errorf("plan without a password = %v, want authentication removed", diff)
	}
}

func TestRouterVRFVRRPGroupAuthenticationDrift(t *testing.T) {
	f := &fakeVRRPAPI{t: t, answers: map[string][]firewallAnswer{"GET groups": {vrrpGroupNoAuth}}}
	d := schema.TestResourceDataRaw(t, resourceRouterVRFVRRPGroup().Schema, vrrpGroupConfig(nil))
	d.SetId("1/5/21")
	if diags := resourceRouterVRFVRRPGroupRead(context.Background(), d, f.clients()); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	if d.Get("authentication") != "" {
		t.Errorf("authentication = %q, want empty", d.Get("authentication"))
	}
	if diff := vrrpPlan(t, d.State(), vrrpGroupConfig(nil)); diff == nil || diff.Attributes["authentication"] == nil {
		t.Errorf("plan = %v, want the password set again", diff)
	}

	f = &fakeVRRPAPI{t: t, answers: map[string][]firewallAnswer{"GET groups": {vrrpGroupListed}}}
	noAuth := vrrpGroupConfig(map[string]interface{}{"authentication": nil})
	d = schema.TestResourceDataRaw(t, resourceRouterVRFVRRPGroup().Schema, noAuth)
	d.SetId("1/5/21")
	if diags := resourceRouterVRFVRRPGroupRead(context.Background(), d, f.clients()); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	if d.Get("authentication") != "********" {
		t.Errorf("authentication = %q, want the mask", d.Get("authentication"))
	}
	if diff := vrrpPlan(t, d.State(), noAuth); diff == nil || diff.Attributes["authentication"] == nil || diff.Attributes["authentication"].New != "" {
		t.Errorf("plan = %v, want the password removed", diff)
	}
}

func TestRouterVRFVRRPGroupReadDrift(t *testing.T) {
	f := &fakeVRRPAPI{t: t, answers: map[string][]firewallAnswer{"GET groups": {{200, `{"code":200,"data":[
		{"vrrpGroupId":21,"name":null,"interfaceId":4,"vrid":12,"priority":100,"virtualAddresses":["10.0.0.7/24"],"preempt":true,"advertiseIntervalSeconds":1,"authentication":"********"}]}`}}}}
	d := schema.TestResourceDataRaw(t, resourceRouterVRFVRRPGroup().Schema, vrrpGroupConfig(nil))
	d.SetId("1/5/21")
	if diags := resourceRouterVRFVRRPGroupRead(context.Background(), d, f.clients()); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	if d.Get("name") != "lan-gw" {
		t.Errorf("name = %q, want state kept", d.Get("name"))
	}
	diff := vrrpPlan(t, d.State(), vrrpGroupConfig(nil))
	if diff == nil || diff.RequiresNew() {
		t.Fatalf("plan = %v, want an in-place update", diff)
	}
	for _, k := range []string{"interface_id", "vrid", "priority", "preempt", "advertise_interval_seconds"} {
		if diff.Attributes[k] == nil {
			t.Errorf("%s not planned", k)
		}
	}
	if diff.Attributes["name"] != nil || diff.Attributes["authentication"] != nil {
		t.Errorf("plan = %v, want name and authentication unchanged", diff.Attributes)
	}
}

func TestRouterVRFVRRPGroupReadGoneAndErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer firewallAnswer
		keep   bool
	}{
		{"missing from list", vrrpEmptyList, false},
		{"404", vrrpNotFound, false},
		{"vrf gone", firewallAnswer{404, `{"code":404,"message":"This VRF does not exist."}`}, false},
		{"500", vrrpServerError, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeVRRPAPI{t: t, answers: map[string][]firewallAnswer{"GET groups": {tc.answer}}}
			d := resourceRouterVRFVRRPGroup().Data(&terraform.InstanceState{ID: "1/5/21"})
			diags := resourceRouterVRFVRRPGroupRead(context.Background(), d, f.clients())
			if tc.keep {
				if !diags.HasError() || d.Id() != "1/5/21" {
					t.Errorf("diags %v id %q, want an error and the id kept", diags, d.Id())
				}
				return
			}
			if diags.HasError() || d.Id() != "" {
				t.Errorf("diags %v id %q, want it dropped", diags, d.Id())
			}
		})
	}
}

func TestRouterVRFVRRPGroupCreate(t *testing.T) {
	f := &fakeVRRPAPI{t: t, answers: map[string][]firewallAnswer{
		"GET interfaces": {vrrpInterfaces},
		"POST groups":    {vrrpCreated},
		"GET groups":     {vrrpGroupListed},
	}}
	d := schema.TestResourceDataRaw(t, resourceRouterVRFVRRPGroup().Schema, vrrpGroupConfig(nil))
	if diags := createRouterVRFVRRPGroup(context.Background(), d, f.clients(), f.lock); diags.HasError() {
		t.Fatalf("Create: %v", diags)
	}
	f.wantCalls(t, "lock", "GET interfaces", "POST groups", "unlock", "GET groups")
	body := `{"name":"lan-gw","interfaceId":3,"vrid":10,"priority":150,"virtualAddresses":["10.0.0.1/24","2001:DB8:0:1::1/64"],"preempt":false,"advertiseIntervalSeconds":2,"authentication":"s3cret"}`
	alt := strings.Replace(body, `"10.0.0.1/24","2001:DB8:0:1::1/64"`, `"2001:DB8:0:1::1/64","10.0.0.1/24"`, 1)
	if f.bodies[0] != body && f.bodies[0] != alt {
		t.Errorf("body = %s\nwant   %s", f.bodies[0], body)
	}
	if d.Id() != "1/5/21" || d.Get("vrrp_group_id") != 21 || d.Get("authentication") != "s3cret" {
		t.Errorf("id %q state %v", d.Id(), d.State().Attributes)
	}
	wantEmptyPlan(t, vrrpPlan(t, d.State(), vrrpGroupConfig(nil)))
}

func TestRouterVRFVRRPGroupCreateMinimalAndErrors(t *testing.T) {
	raw := map[string]interface{}{"router_id": 1, "vrf_id": 5, "name": "lan-gw", "interface_id": 3, "vrid": 10, "virtual_addresses": []interface{}{"10.0.0.1/24"}}

	f := &fakeVRRPAPI{t: t, answers: map[string][]firewallAnswer{
		"GET interfaces": {vrrpInterfaces},
		"POST groups":    {vrrpCreated},
		"GET groups":     {vrrpGroupDefaults},
	}}
	d := schema.TestResourceDataRaw(t, resourceRouterVRFVRRPGroup().Schema, raw)
	if diags := createRouterVRFVRRPGroup(context.Background(), d, f.clients(), f.lock); diags.HasError() {
		t.Fatalf("Create: %v", diags)
	}
	f.wantBodies(t, `{"name":"lan-gw","interfaceId":3,"vrid":10,"priority":100,"virtualAddresses":["10.0.0.1/24"],"preempt":true,"advertiseIntervalSeconds":1}`)
	wantEmptyPlan(t, vrrpPlan(t, d.State(), raw))

	f = &fakeVRRPAPI{t: t, answers: map[string][]firewallAnswer{
		"GET interfaces": {vrrpInterfaces},
		"POST groups":    {{400, `{"code":400,"message":"Your request is not valid.","errors":["This VRID is already used on this interface."]}`}},
	}}
	d = schema.TestResourceDataRaw(t, resourceRouterVRFVRRPGroup().Schema, raw)
	wantDiagContains(t, createRouterVRFVRRPGroup(context.Background(), d, f.clients(), f.lock), "This VRID is already used")
	if d.Id() != "" {
		t.Errorf("id = %q after a refused create", d.Id())
	}

	f = &fakeVRRPAPI{t: t, answers: map[string][]firewallAnswer{"GET interfaces": {vrrpServerError}}}
	d = schema.TestResourceDataRaw(t, resourceRouterVRFVRRPGroup().Schema, raw)
	if diags := createRouterVRFVRRPGroup(context.Background(), d, f.clients(), f.lock); !diags.HasError() {
		t.Error("Create succeeded after a failed refresh")
	}
	f.wantCalls(t, "lock", "GET interfaces", "unlock")
}

// The PUT sends every field, and omits authentication when it isn't configured.
func TestRouterVRFVRRPGroupUpdate(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra map[string]interface{}
		body  string
	}{
		{"with password", map[string]interface{}{"virtual_addresses": []interface{}{"10.0.0.1/24"}, "interface_id": 4, "vrid": 12},
			`{"name":"lan-gw","interfaceId":4,"vrid":12,"priority":150,"virtualAddresses":["10.0.0.1/24"],"preempt":false,"advertiseIntervalSeconds":2,"authentication":"s3cret"}`},
		{"password removed", map[string]interface{}{"virtual_addresses": []interface{}{"10.0.0.1/24"}, "authentication": nil},
			`{"name":"lan-gw","interfaceId":3,"vrid":10,"priority":150,"virtualAddresses":["10.0.0.1/24"],"preempt":false,"advertiseIntervalSeconds":2}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeVRRPAPI{t: t, answers: map[string][]firewallAnswer{
				"GET interfaces": {vrrpInterfaces},
				"PUT group":      {vrrpCreated},
				"GET groups":     {vrrpGroupNoAuth},
			}}
			d := schema.TestResourceDataRaw(t, resourceRouterVRFVRRPGroup().Schema, vrrpGroupConfig(tc.extra))
			d.SetId("1/5/21")
			if diags := updateRouterVRFVRRPGroup(context.Background(), d, f.clients(), f.lock); diags.HasError() {
				t.Fatalf("Update: %v", diags)
			}
			f.wantCalls(t, "lock", "GET interfaces", "PUT 21", "unlock", "GET groups")
			f.wantBodies(t, tc.body)
		})
	}
}

func TestRouterVRFVRRPGroupUpdateRefused(t *testing.T) {
	f := &fakeVRRPAPI{t: t, answers: map[string][]firewallAnswer{
		"GET interfaces": {vrrpInterfaces},
		"PUT group":      {{400, `{"code":400,"message":"Your request is not valid.","errors":["Every virtual address must be inside an interface subnet."]}`}},
	}}
	d := schema.TestResourceDataRaw(t, resourceRouterVRFVRRPGroup().Schema, vrrpGroupConfig(nil))
	d.SetId("1/5/21")
	wantDiagContains(t, updateRouterVRFVRRPGroup(context.Background(), d, f.clients(), f.lock), "inside an interface subnet")
	f.wantCalls(t, "lock", "GET interfaces", "PUT 21", "unlock")
	if d.Id() != "1/5/21" {
		t.Errorf("id = %q, want it kept", d.Id())
	}
}

func TestRouterVRFVRRPGroupDelete(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answers map[string][]firewallAnswer
		calls   []string
		keep    bool
	}{
		{"deleted", map[string][]firewallAnswer{"GET groups": {vrrpGroupListed}, "DELETE group": {vrrpCreated}},
			[]string{"lock", "GET groups", "DELETE 21", "unlock"}, false},
		{"already gone", map[string][]firewallAnswer{"GET groups": {vrrpEmptyList}},
			[]string{"lock", "GET groups", "unlock"}, false},
		{"router gone", map[string][]firewallAnswer{"GET groups": {vrrpNotFound}},
			[]string{"lock", "GET groups", "unlock"}, false},
		{"gone at delete", map[string][]firewallAnswer{"GET groups": {vrrpGroupListed}, "DELETE group": {{404, `{"code":404,"message":"This VRRP group does not exist in this VRF."}`}}},
			[]string{"lock", "GET groups", "DELETE 21", "unlock"}, false},
		{"list error", map[string][]firewallAnswer{"GET groups": {vrrpServerError}},
			[]string{"lock", "GET groups", "unlock"}, true},
		{"delete error", map[string][]firewallAnswer{"GET groups": {vrrpGroupListed}, "DELETE group": {vrrpServerError}},
			[]string{"lock", "GET groups", "DELETE 21", "unlock"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeVRRPAPI{t: t, answers: tc.answers}
			d := schema.TestResourceDataRaw(t, resourceRouterVRFVRRPGroup().Schema, vrrpGroupConfig(nil))
			d.SetId("1/5/21")
			diags := deleteRouterVRFVRRPGroup(context.Background(), d, f.clients(), f.lock)
			f.wantCalls(t, tc.calls...)
			if tc.keep {
				if !diags.HasError() || d.Id() != "1/5/21" {
					t.Errorf("diags %v id %q, want an error and the id kept", diags, d.Id())
				}
				return
			}
			if diags.HasError() || d.Id() != "" {
				t.Errorf("diags %v id %q, want it removed", diags, d.Id())
			}
		})
	}
}

func TestRouterVRFVRRPGroupImport(t *testing.T) {
	r := resourceRouterVRFVRRPGroup()
	d := r.Data(&terraform.InstanceState{ID: "1/5/21"})
	out, err := resourceRouterVRFVRRPGroupImport(context.Background(), d, nil)
	if err != nil || len(out) != 1 {
		t.Fatalf("import: %v", err)
	}
	if d.Id() != "1/5/21" || d.Get("router_id") != 1 || d.Get("vrf_id") != 5 || d.Get("vrrp_group_id") != 21 {
		t.Errorf("import state = %v", d.State().Attributes)
	}
	for _, bad := range []string{"", "1/5", "1/5/21/2", "a/5/21", "1/b/21", "1/5/c"} {
		d := r.Data(&terraform.InstanceState{ID: bad})
		if _, err := resourceRouterVRFVRRPGroupImport(context.Background(), d, nil); err == nil {
			t.Errorf("import %q accepted", bad)
		}
	}
}

func attrPathSteps(p cty.Path) []string {
	var out []string
	for _, step := range p {
		if s, ok := step.(cty.GetAttrStep); ok {
			out = append(out, s.Name)
		}
	}
	return out
}
