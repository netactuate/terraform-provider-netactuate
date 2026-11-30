package netactuate

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

type firewallAnswer struct {
	code int
	body string
}

const (
	firewallRulesetsPath = "/cloud-routing/routers/1/config/vrfs/5/firewall/rulesets"
	firewallBindingsPath = "/cloud-routing/routers/1/config/vrfs/5/firewall/bindings"
)

var (
	firewallServerError = firewallAnswer{500, routerErrorBody}
	firewallNotFound    = firewallAnswer{404, `{"code":404,"message":"The cloud router does not exist."}`}
	firewallEmptyList   = firewallAnswer{200, `{"code":200,"data":[]}`}

	firewallRulesetListed = firewallAnswer{200, `{"code":200,"data":[
		{"rulesetId":3,"name":"other","description":null,"defaultAction":"accept","rules":[],"bindings":[]},
		{"rulesetId":9,"name":"web","description":"edge","defaultAction":"drop","rules":[
			{"action":"accept","protocol":"tcp","source":{"address":"192.0.2.0/24"},"destination":{"address":"10.0.0.0/24","port":"1000-2000"},"number":10,"state":[],"log":true,"description":"tcp in"},
			{"action":"accept","number":20,"state":["established","related"],"log":false},
			{"action":"drop","number":30,"state":["invalid"],"log":false},
			{"action":"accept","protocol":"47","number":40,"state":["established"],"log":false}],
		 "bindings":[]}]}`}
	firewallRulesetBound = firewallAnswer{200, `{"code":200,"data":[
		{"rulesetId":9,"name":"web","description":null,"defaultAction":"drop","rules":[],
		 "bindings":[{"id":11,"bindingId":11,"rulesetId":9,"interfaceId":2,"direction":"in","interfaceName":"dum1","number":1011,"chain":"forward"},
		             {"id":12,"bindingId":12,"rulesetId":9,"tunnelId":4,"direction":"local","interfaceName":"tun4","number":1012,"chain":"input"}]}]}`}
	firewallRulesetUnbound = firewallAnswer{200, `{"code":200,"data":[{"rulesetId":9,"name":"web","description":null,"defaultAction":"drop","rules":[],"bindings":[]}]}`}
	firewallBindingListed  = firewallAnswer{200, `{"code":200,"data":[
		{"id":11,"field":"bindingId","vrfId":5,"rulesetId":9,"interfaceId":2,"direction":"in","interfaceName":"dum1","bindingId":11,"number":1011,"chain":"forward"},
		{"id":12,"field":"bindingId","vrfId":5,"rulesetId":9,"tunnelId":4,"direction":"local","interfaceName":"tun4","bindingId":12,"number":1012,"chain":"input"}]}`}
	firewallBoundRefusal = firewallAnswer{400, `{"code":400,"message":"Your request is not valid.","errors":["Remove bindings 11 first."]}`}
	firewallConfirmDrop  = firewallAnswer{400, `{"code":400,"message":"Your request is not valid.","errors":["Confirm that dum1 in will stop passing unmatched traffic."]}`}
)

// fakeFirewallAPI scripts the firewall endpoints. Each answer is used once and the last repeats.
type fakeFirewallAPI struct {
	t       *testing.T
	answers map[string][]firewallAnswer

	mu     sync.Mutex
	calls  []string
	bodies []string
	n      map[string]int
}

func (f *fakeFirewallAPI) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// lock stands in for lockRouter without the unlock delay.
func (f *fakeFirewallAPI) lock(int) func() {
	f.record("lock")
	return func() { f.record("unlock") }
}

func (f *fakeFirewallAPI) clients() *ProviderClients {
	f.n = map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var kind string
		switch {
		case r.URL.Path == firewallRulesetsPath:
			kind = "rulesets"
		case strings.HasPrefix(r.URL.Path, firewallRulesetsPath+"/"):
			kind = "ruleset"
		case r.URL.Path == firewallBindingsPath:
			kind = "bindings"
		case strings.HasPrefix(r.URL.Path, firewallBindingsPath+"/"):
			kind = "binding"
		}
		key := r.Method + " " + kind
		answers := f.answers[key]
		if kind == "" || len(answers) == 0 {
			f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		call := key
		if kind == "ruleset" || kind == "binding" {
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

func (f *fakeFirewallAPI) wantCalls(t *testing.T, want ...string) {
	t.Helper()
	f.mu.Lock()
	got := append([]string(nil), f.calls...)
	f.mu.Unlock()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v\nwant    %v", got, want)
	}
}

func (f *fakeFirewallAPI) wantBodies(t *testing.T, want ...string) {
	t.Helper()
	f.mu.Lock()
	got := append([]string(nil), f.bodies...)
	f.mu.Unlock()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("bodies = %v\nwant     %v", got, want)
	}
}

func firewallRulesetConfig(extra map[string]interface{}) map[string]interface{} {
	raw := map[string]interface{}{
		"router_id":      1,
		"vrf_id":         5,
		"name":           "web",
		"description":    "edge",
		"default_action": "drop",
		"rule": []interface{}{
			map[string]interface{}{"number": 10, "action": "accept", "protocol": "tcp", "source_address": "192.0.2.0/24",
				"destination_address": "10.0.0.0/24", "destination_port": "1000-2000", "log": true, "description": "tcp in"},
			map[string]interface{}{"number": 20, "action": "accept", "state": []interface{}{"established", "related"}},
			map[string]interface{}{"number": 30, "action": "drop", "state": []interface{}{"invalid"}},
			map[string]interface{}{"number": 40, "action": "accept", "protocol": "47", "state": []interface{}{"established"}},
		},
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func firewallBindingConfig(extra map[string]interface{}) map[string]interface{} {
	raw := map[string]interface{}{"router_id": 1, "vrf_id": 5, "ruleset_id": 9, "interface_id": 2, "direction": "in"}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func firewallRuleStateList(d *schema.ResourceData, i int) []string {
	set, _ := d.Get("rule." + strconv.Itoa(i) + ".state").(*schema.Set)
	if set == nil {
		return nil
	}
	var out []string
	for _, s := range []string{"established", "related", "new", "invalid"} {
		if set.Contains(s) {
			out = append(out, s)
		}
	}
	if set.Len() != len(out) {
		out = append(out, "unexpected")
	}
	return out
}

func wantDiagContains(t *testing.T, diags diag.Diagnostics, want string) {
	t.Helper()
	if !diags.HasError() {
		t.Fatalf("diags = %v, want an error containing %q", diags, want)
	}
	var text []string
	for _, d := range diags {
		text = append(text, d.Summary+" "+d.Detail)
	}
	if !strings.Contains(strings.Join(text, "\n"), want) {
		t.Errorf("diags = %v, want one containing %q", text, want)
	}
}

func TestRouterVRFFirewallSchema(t *testing.T) {
	ruleset := resourceRouterVRFFirewallRuleset()
	binding := resourceRouterVRFFirewallBinding()
	for name, r := range map[string]*schema.Resource{"ruleset": ruleset, "binding": binding} {
		if _, ok := r.Schema["confirm_drop"]; ok {
			t.Errorf("%s has confirm_drop", name)
		}
		if !strings.HasPrefix(r.Description, "Beta. The cloud router family is in beta") {
			t.Errorf("%s description lacks the beta prefix", name)
		}
	}
	for k, s := range binding.Schema {
		if !s.Computed && !s.ForceNew {
			t.Errorf("binding %s is not ForceNew", k)
		}
	}
	if binding.UpdateContext != nil {
		t.Error("binding has an Update")
	}
	for _, k := range []string{"router_id", "vrf_id"} {
		if !ruleset.Schema[k].ForceNew {
			t.Errorf("ruleset %s is not ForceNew", k)
		}
	}
	for _, k := range []string{"name", "description", "default_action", "rule"} {
		if ruleset.Schema[k].ForceNew {
			t.Errorf("ruleset %s is ForceNew; it changes in place", k)
		}
	}
	if ruleset.Schema["default_action"].Default != nil {
		t.Error("default_action has a Default; it must be chosen explicitly")
	}
}

func TestRouterVRFFirewallValueValidation(t *testing.T) {
	cases := []struct {
		name  string
		check func(interface{}, cty.Path) diag.Diagnostics
		good  []string
		bad   []string
	}{
		{"protocol", validateRouterFirewallProtocol,
			[]string{"tcp", "udp", "icmp", "all", "0", "6", "47", "255"},
			[]string{"", "TCP", "06", "006", "+6", "-1", "256", "1000", "sctp", " 6"}},
		{"address", validateFirewallAddress,
			[]string{"10.0.0.0/24", "192.0.2.10/32", "0.0.0.0/0"},
			[]string{"", "10.0.0.1/24", "010.0.0.0/24", "10.0.0.0/024", "10.0.0.0", "::ffff:10.0.0.0/120", "2001:db8::/32", "10.0.0.0/33"}},
		{"port", validateFirewallPort,
			[]string{"1", "80", "65535", "1000-2000", "80-80"},
			[]string{"", "0", "080", "65536", "2000-1000", "1-2-3", "-80", "80-", "+80", "80,443", "01-2"}},
		{"rule description", validateFirewallRuleDescription,
			[]string{"", "one line", strings.Repeat("x", 255)},
			[]string{"two\nlines", "cr\r", "nul\x00", strings.Repeat("x", 256)}},
	}
	for _, tc := range cases {
		for _, v := range tc.good {
			if diags := tc.check(v, nil); diags.HasError() {
				t.Errorf("%s %q refused: %v", tc.name, v, diags)
			}
		}
		for _, v := range tc.bad {
			if diags := tc.check(v, nil); !diags.HasError() {
				t.Errorf("%s %q accepted", tc.name, v)
			}
		}
	}
}

func firewallRulesetPlan(raw map[string]interface{}) error {
	_, err := resourceRouterVRFFirewallRuleset().Diff(context.Background(), nil, terraform.NewResourceConfigRaw(raw), &ProviderClients{})
	return err
}

func firewallNumberedRules(numbers ...interface{}) map[string]interface{} {
	rules := make([]interface{}, len(numbers))
	for i, n := range numbers {
		rules[i] = map[string]interface{}{"number": n, "action": "accept"}
	}
	return map[string]interface{}{"router_id": 1, "vrf_id": 5, "name": "web", "default_action": "accept", "rule": rules}
}

func TestRouterVRFFirewallRulesetCustomizeDiff(t *testing.T) {
	unknown := ipsecPeerUnknownValue
	for _, tc := range []struct {
		name    string
		numbers []interface{}
		wantErr string
	}{
		{"ascending", []interface{}{10, 20, 30}, ""},
		{"none", nil, ""},
		{"out of order", []interface{}{20, 10}, "rule number 10 comes after rule number 20"},
		{"out of order later", []interface{}{10, 30, 20}, "rule number 20 comes after rule number 30"},
		{"duplicate", []interface{}{10, 10}, "rule number 10 is used by more than one rule"},
		{"duplicate apart", []interface{}{10, 20, 10}, "rule number 10 is used by more than one rule"},
		{"unknown skipped", []interface{}{10, unknown, 20}, ""},
		{"unknown first", []interface{}{unknown, 10}, ""},
		{"out of order around unknown", []interface{}{20, unknown, 10}, "rule number 10 comes after rule number 20"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := firewallRulesetPlan(firewallNumberedRules(tc.numbers...))
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("plan refused: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestRouterVRFFirewallRulesetReadPlansEmpty(t *testing.T) {
	f := &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{"GET rulesets": {firewallRulesetListed}}}
	r := resourceRouterVRFFirewallRuleset()
	d := schema.TestResourceDataRaw(t, r.Schema, firewallRulesetConfig(nil))
	d.SetId("1/5/9")

	if diags := resourceRouterVRFFirewallRulesetRead(context.Background(), d, f.clients()); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	f.wantCalls(t, "GET rulesets")
	if d.Id() != "1/5/9" || d.Get("ruleset_id").(int) != 9 {
		t.Fatalf("id = %q ruleset_id = %v", d.Id(), d.Get("ruleset_id"))
	}
	for i, want := range []string{"", "established,related", "invalid", "established"} {
		if got := strings.Join(firewallRuleStateList(d, i), ","); got != want {
			t.Errorf("rule %d state = %q, want %q", i, got, want)
		}
	}
	if d.Get("rule.0.destination_port") != "1000-2000" || d.Get("rule.0.source_address") != "192.0.2.0/24" || d.Get("rule.0.log") != true || d.Get("rule.3.protocol") != "47" {
		t.Errorf("rules = %v", d.Get("rule"))
	}

	state := d.State()
	diff, err := r.Diff(context.Background(), state, terraform.NewResourceConfigRaw(firewallRulesetConfig(nil)), &ProviderClients{})
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if diff != nil && !diff.Empty() {
		for k, a := range diff.Attributes {
			t.Errorf("planned %s: %q -> %q", k, a.Old, a.New)
		}
	}
}

func TestRouterVRFFirewallRulesetSingleStateAfterImportPlansEmpty(t *testing.T) {
	f := &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{"GET rulesets": {firewallRulesetListed}}}
	r := resourceRouterVRFFirewallRuleset()
	d := r.Data(&terraform.InstanceState{ID: "1/5/9"})
	if diags := resourceRouterVRFFirewallRulesetRead(context.Background(), d, f.clients()); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	if got := strings.Join(firewallRuleStateList(d, 3), ","); got != "established" {
		t.Errorf("rule 40 state = %q, want established", got)
	}
	if got := strings.Join(firewallRuleStateList(d, 2), ","); got != "invalid" {
		t.Errorf("rule 30 state = %q, want invalid", got)
	}
	if d.Get("name") != "web" || d.Get("description") != "edge" || d.Get("default_action") != "drop" || d.Get("router_id") != 1 || d.Get("vrf_id") != 5 {
		t.Errorf("state = %v", d.State().Attributes)
	}

	diff, err := r.Diff(context.Background(), d.State(), terraform.NewResourceConfigRaw(firewallRulesetConfig(nil)), &ProviderClients{})
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if diff != nil && !diff.Empty() {
		for k, a := range diff.Attributes {
			t.Errorf("planned %s: %q -> %q", k, a.Old, a.New)
		}
	}
}

// A null name keeps state's name and description.
func TestRouterVRFFirewallRulesetReadNullMetadata(t *testing.T) {
	f := &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{"GET rulesets": {{200, `{"code":200,"data":[
		{"rulesetId":9,"name":null,"description":null,"defaultAction":"accept","rules":[],"bindings":[]},
		{"rulesetId":3,"name":"other","description":null,"defaultAction":"accept","rules":[],"bindings":[]}]}`}}}}
	c := f.clients()
	r := resourceRouterVRFFirewallRuleset()

	d := schema.TestResourceDataRaw(t, r.Schema, firewallRulesetConfig(nil))
	d.SetId("1/5/9")
	if diags := resourceRouterVRFFirewallRulesetRead(context.Background(), d, c); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	if d.Get("name") != "web" || d.Get("description") != "edge" {
		t.Errorf("no metadata row: name %q description %q, want state kept", d.Get("name"), d.Get("description"))
	}

	d = schema.TestResourceDataRaw(t, r.Schema, firewallRulesetConfig(map[string]interface{}{"name": "old"}))
	d.SetId("1/5/3")
	if diags := resourceRouterVRFFirewallRulesetRead(context.Background(), d, c); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	if d.Get("name") != "other" || d.Get("description") != "" {
		t.Errorf("metadata row: name %q description %q, want other and empty", d.Get("name"), d.Get("description"))
	}
}

func TestRouterVRFFirewallReadGoneAndErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer firewallAnswer
		keep   bool
	}{
		{"missing from list", firewallEmptyList, false},
		{"404", firewallNotFound, false},
		{"vrf gone", firewallAnswer{400, `{"code":400,"message":"Your request is not valid.","errors":["This VRF does not exist."]}`}, false},
		{"500", firewallServerError, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{"GET rulesets": {tc.answer}, "GET bindings": {tc.answer}}}
			c := f.clients()

			rs := resourceRouterVRFFirewallRuleset().Data(&terraform.InstanceState{ID: "1/5/9"})
			diags := resourceRouterVRFFirewallRulesetRead(context.Background(), rs, c)
			b := resourceRouterVRFFirewallBinding().Data(&terraform.InstanceState{ID: "1/5/11"})
			bdiags := resourceRouterVRFFirewallBindingRead(context.Background(), b, c)

			if tc.keep {
				if !diags.HasError() || rs.Id() != "1/5/9" {
					t.Errorf("ruleset: diags %v id %q, want an error and the id kept", diags, rs.Id())
				}
				if !bdiags.HasError() || b.Id() != "1/5/11" {
					t.Errorf("binding: diags %v id %q, want an error and the id kept", bdiags, b.Id())
				}
				return
			}
			if diags.HasError() || rs.Id() != "" {
				t.Errorf("ruleset: diags %v id %q, want it dropped", diags, rs.Id())
			}
			if bdiags.HasError() || b.Id() != "" {
				t.Errorf("binding: diags %v id %q, want it dropped", bdiags, b.Id())
			}
		})
	}
}

func TestRouterVRFFirewallRulesetCreate(t *testing.T) {
	f := &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{
		"GET rulesets":  {firewallEmptyList, firewallRulesetListed},
		"POST rulesets": {{200, `{"code":200,"data":{"rulesetId":9}}`}},
	}}
	d := schema.TestResourceDataRaw(t, resourceRouterVRFFirewallRuleset().Schema, firewallRulesetConfig(nil))

	if diags := createRouterVRFFirewallRuleset(context.Background(), d, f.clients(), f.lock); diags.HasError() {
		t.Fatalf("Create: %v", diags)
	}
	f.wantCalls(t, "lock", "GET rulesets", "POST rulesets", "unlock", "GET rulesets")
	f.wantBodies(t, `{"name":"web","description":"edge","defaultAction":"drop","rules":[`+
		`{"number":10,"action":"accept","protocol":"tcp","source":{"address":"192.0.2.0/24"},"destination":{"address":"10.0.0.0/24","port":"1000-2000"},"log":true,"description":"tcp in"},`+
		`{"number":20,"action":"accept","state":["established","related"]},`+
		`{"number":30,"action":"drop","state":["invalid"]},`+
		`{"number":40,"action":"accept","protocol":"47","state":["established"]}]}`)
	if d.Id() != "1/5/9" {
		t.Errorf("id = %q, want 1/5/9", d.Id())
	}
	if got := strings.Join(firewallRuleStateList(d, 2), ","); got != "invalid" {
		t.Errorf("rule 30 state after create = %q, want invalid", got)
	}
}

func TestRouterVRFFirewallRulesetCreateMinimalAndErrors(t *testing.T) {
	raw := map[string]interface{}{"router_id": 1, "vrf_id": 5, "name": "web", "default_action": "accept"}

	f := &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{
		"GET rulesets":  {firewallEmptyList, {200, `{"code":200,"data":[{"rulesetId":9,"name":"web","description":null,"defaultAction":"accept","rules":[],"bindings":[]}]}`}},
		"POST rulesets": {{200, `{"code":200,"data":{"rulesetId":9}}`}},
	}}
	d := schema.TestResourceDataRaw(t, resourceRouterVRFFirewallRuleset().Schema, raw)
	if diags := createRouterVRFFirewallRuleset(context.Background(), d, f.clients(), f.lock); diags.HasError() {
		t.Fatalf("Create: %v", diags)
	}
	f.wantBodies(t, `{"name":"web","defaultAction":"accept","rules":[]}`)

	f = &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{
		"GET rulesets":  {firewallEmptyList},
		"POST rulesets": {{400, `{"code":400,"message":"Your request is not valid.","errors":["Ports require tcp or udp protocol."]}`}},
	}}
	d = schema.TestResourceDataRaw(t, resourceRouterVRFFirewallRuleset().Schema, raw)
	wantDiagContains(t, createRouterVRFFirewallRuleset(context.Background(), d, f.clients(), f.lock), "Ports require tcp or udp")
	if d.Id() != "" {
		t.Errorf("id = %q after a refused create", d.Id())
	}

	f = &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{"GET rulesets": {firewallServerError}}}
	d = schema.TestResourceDataRaw(t, resourceRouterVRFFirewallRuleset().Schema, raw)
	if diags := createRouterVRFFirewallRuleset(context.Background(), d, f.clients(), f.lock); !diags.HasError() {
		t.Error("Create succeeded after a failed refresh")
	}
	f.wantCalls(t, "lock", "GET rulesets", "unlock")
}

// confirmDrop is sent only when the new default action isn't accept.
func TestRouterVRFFirewallRulesetUpdateConfirmDrop(t *testing.T) {
	for _, tc := range []struct {
		action  string
		confirm bool
	}{{"accept", false}, {"drop", true}, {"reject", true}} {
		t.Run(tc.action, func(t *testing.T) {
			f := &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{
				"GET rulesets": {firewallRulesetBound},
				"PUT ruleset":  {{200, `{"code":200,"data":{"rulesetId":9}}`}},
			}}
			raw := map[string]interface{}{"router_id": 1, "vrf_id": 5, "name": "web", "default_action": tc.action}
			d := schema.TestResourceDataRaw(t, resourceRouterVRFFirewallRuleset().Schema, raw)
			d.SetId("1/5/9")

			if diags := updateRouterVRFFirewallRuleset(context.Background(), d, f.clients(), f.lock); diags.HasError() {
				t.Fatalf("Update: %v", diags)
			}
			f.wantCalls(t, "lock", "GET rulesets", "PUT 9", "unlock", "GET rulesets")
			want := `{"name":"web","defaultAction":"` + tc.action + `","rules":[]}`
			if tc.confirm {
				want = `{"name":"web","defaultAction":"` + tc.action + `","rules":[],"confirmDrop":true}`
			}
			f.wantBodies(t, want)
		})
	}
}

func TestRouterVRFFirewallRulesetUpdateRefused(t *testing.T) {
	f := &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{
		"GET rulesets": {firewallRulesetBound},
		"PUT ruleset":  {firewallConfirmDrop},
	}}
	d := schema.TestResourceDataRaw(t, resourceRouterVRFFirewallRuleset().Schema, firewallRulesetConfig(nil))
	d.SetId("1/5/9")
	wantDiagContains(t, updateRouterVRFFirewallRuleset(context.Background(), d, f.clients(), f.lock), "will stop passing unmatched traffic")
	f.wantCalls(t, "lock", "GET rulesets", "PUT 9", "unlock")
	if d.Id() != "1/5/9" {
		t.Errorf("id = %q, want it kept", d.Id())
	}
}

func TestRouterVRFFirewallRulesetDelete(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answers map[string][]firewallAnswer
		calls   []string
		wantErr string
	}{
		{"deleted", map[string][]firewallAnswer{"GET rulesets": {firewallRulesetUnbound}, "DELETE ruleset": {{200, `{"code":200,"data":{"rulesetId":9}}`}}},
			[]string{"lock", "GET rulesets", "DELETE 9", "unlock"}, ""},
		{"already gone", map[string][]firewallAnswer{"GET rulesets": {firewallEmptyList}},
			[]string{"lock", "GET rulesets", "unlock"}, ""},
		{"router gone", map[string][]firewallAnswer{"GET rulesets": {firewallNotFound}},
			[]string{"lock", "GET rulesets", "unlock"}, ""},
		{"gone at delete", map[string][]firewallAnswer{"GET rulesets": {firewallRulesetUnbound}, "DELETE ruleset": {{400, `{"code":400,"errors":["This ruleset does not exist in this VRF."]}`}}},
			[]string{"lock", "GET rulesets", "DELETE 9", "unlock"}, ""},
		{"bound in the list", map[string][]firewallAnswer{"GET rulesets": {firewallRulesetBound}},
			[]string{"lock", "GET rulesets", "unlock"}, "is still bound (binding 11 12), so it can't be destroyed. Destroy those bindings first"},
		{"refused by the API", map[string][]firewallAnswer{"GET rulesets": {firewallRulesetUnbound}, "DELETE ruleset": {firewallBoundRefusal}},
			[]string{"lock", "GET rulesets", "DELETE 9", "unlock"}, "is still bound (binding 11), so it can't be destroyed"},
		{"list error", map[string][]firewallAnswer{"GET rulesets": {firewallServerError}},
			[]string{"lock", "GET rulesets", "unlock"}, "HTTP 500"},
		{"delete error", map[string][]firewallAnswer{"GET rulesets": {firewallRulesetUnbound}, "DELETE ruleset": {firewallServerError}},
			[]string{"lock", "GET rulesets", "DELETE 9", "unlock"}, "HTTP 500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeFirewallAPI{t: t, answers: tc.answers}
			d := schema.TestResourceDataRaw(t, resourceRouterVRFFirewallRuleset().Schema, firewallRulesetConfig(nil))
			d.SetId("1/5/9")
			diags := deleteRouterVRFFirewallRuleset(context.Background(), d, f.clients(), f.lock)
			f.wantCalls(t, tc.calls...)
			if tc.wantErr == "" {
				if diags.HasError() || d.Id() != "" {
					t.Errorf("diags %v id %q, want it removed", diags, d.Id())
				}
				return
			}
			wantDiagContains(t, diags, tc.wantErr)
			if d.Id() != "1/5/9" {
				t.Errorf("id = %q, want it kept", d.Id())
			}
		})
	}
}

func TestRouterVRFFirewallBindingCreate(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  map[string]interface{}
		body string
		id   string
	}{
		{"interface", firewallBindingConfig(nil), `{"rulesetId":9,"direction":"in","interfaceId":2,"confirmDrop":true}`, "1/5/11"},
		{"tunnel", firewallBindingConfig(map[string]interface{}{"interface_id": nil, "tunnel_id": 4, "direction": "local"}),
			`{"rulesetId":9,"direction":"local","tunnelId":4,"confirmDrop":true}`, "1/5/12"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.id[strings.LastIndex(tc.id, "/")+1:]
			f := &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{
				"GET bindings":  {firewallEmptyList, firewallBindingListed},
				"POST bindings": {{200, `{"code":200,"data":{"bindingId":` + id + `}}`}},
			}}
			raw := tc.raw
			if raw["interface_id"] == nil {
				delete(raw, "interface_id")
			}
			d := schema.TestResourceDataRaw(t, resourceRouterVRFFirewallBinding().Schema, raw)
			if diags := createRouterVRFFirewallBinding(context.Background(), d, f.clients(), f.lock); diags.HasError() {
				t.Fatalf("Create: %v", diags)
			}
			f.wantCalls(t, "lock", "GET bindings", "POST bindings", "unlock", "GET bindings")
			f.wantBodies(t, tc.body)
			if d.Id() != tc.id || d.Get("binding_id").(int) == 0 || d.Get("ruleset_id") != 9 {
				t.Errorf("id %q state %v", d.Id(), d.State().Attributes)
			}
		})
	}
}

func TestRouterVRFFirewallBindingCreateRefused(t *testing.T) {
	f := &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{
		"GET bindings":  {firewallBindingListed},
		"POST bindings": {{400, `{"code":400,"message":"Your request is not valid.","errors":["This interface and direction already have a binding."]}`}},
	}}
	d := schema.TestResourceDataRaw(t, resourceRouterVRFFirewallBinding().Schema, firewallBindingConfig(nil))
	wantDiagContains(t, createRouterVRFFirewallBinding(context.Background(), d, f.clients(), f.lock), "already have a binding")
	if d.Id() != "" {
		t.Errorf("id = %q after a refused create", d.Id())
	}
}

func TestRouterVRFFirewallBindingRead(t *testing.T) {
	f := &fakeFirewallAPI{t: t, answers: map[string][]firewallAnswer{"GET bindings": {firewallBindingListed}}}
	c := f.clients()
	r := resourceRouterVRFFirewallBinding()

	d := r.Data(&terraform.InstanceState{ID: "1/5/12"})
	if diags := resourceRouterVRFFirewallBindingRead(context.Background(), d, c); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	got := d.State().Attributes
	for k, want := range map[string]string{"router_id": "1", "vrf_id": "5", "ruleset_id": "9", "tunnel_id": "4", "interface_id": "0", "direction": "local", "binding_id": "12"} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}

	d = r.Data(&terraform.InstanceState{ID: "1/5/11"})
	if diags := resourceRouterVRFFirewallBindingRead(context.Background(), d, c); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	diff, err := r.Diff(context.Background(), d.State(), terraform.NewResourceConfigRaw(firewallBindingConfig(nil)), &ProviderClients{})
	if err != nil {
		t.Fatal(err)
	}
	if diff != nil && !diff.Empty() {
		t.Errorf("plan after read = %v, want empty", diff.Attributes)
	}
	tunnel := r.Data(&terraform.InstanceState{ID: "1/5/12"})
	if diags := resourceRouterVRFFirewallBindingRead(context.Background(), tunnel, c); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	tunnelConfig := firewallBindingConfig(map[string]interface{}{"tunnel_id": 4, "direction": "local"})
	delete(tunnelConfig, "interface_id")
	diff, err = r.Diff(context.Background(), tunnel.State(), terraform.NewResourceConfigRaw(tunnelConfig), &ProviderClients{})
	if err != nil {
		t.Fatal(err)
	}
	if diff != nil && !diff.Empty() {
		t.Errorf("tunnel plan after read = %v, want empty", diff.Attributes)
	}

	diff, err = r.Diff(context.Background(), d.State(), terraform.NewResourceConfigRaw(firewallBindingConfig(map[string]interface{}{"ruleset_id": 3})), &ProviderClients{})
	if err != nil {
		t.Fatal(err)
	}
	if diff == nil || !diff.RequiresNew() {
		t.Errorf("ruleset_id change plans %v, want a replacement", diff)
	}
}

func TestRouterVRFFirewallBindingDelete(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answers map[string][]firewallAnswer
		calls   []string
		keep    bool
	}{
		{"deleted", map[string][]firewallAnswer{"GET bindings": {firewallBindingListed}, "DELETE binding": {{200, `{"code":200,"data":{"bindingId":11}}`}}},
			[]string{"lock", "GET bindings", "DELETE 11", "unlock"}, false},
		{"already gone", map[string][]firewallAnswer{"GET bindings": {firewallEmptyList}},
			[]string{"lock", "GET bindings", "unlock"}, false},
		{"gone at delete", map[string][]firewallAnswer{"GET bindings": {firewallBindingListed}, "DELETE binding": {{400, `{"code":400,"errors":["This binding does not exist in this VRF."]}`}}},
			[]string{"lock", "GET bindings", "DELETE 11", "unlock"}, false},
		{"list error", map[string][]firewallAnswer{"GET bindings": {firewallServerError}},
			[]string{"lock", "GET bindings", "unlock"}, true},
		{"delete error", map[string][]firewallAnswer{"GET bindings": {firewallBindingListed}, "DELETE binding": {firewallServerError}},
			[]string{"lock", "GET bindings", "DELETE 11", "unlock"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeFirewallAPI{t: t, answers: tc.answers}
			d := schema.TestResourceDataRaw(t, resourceRouterVRFFirewallBinding().Schema, firewallBindingConfig(nil))
			d.SetId("1/5/11")
			diags := deleteRouterVRFFirewallBinding(context.Background(), d, f.clients(), f.lock)
			f.wantCalls(t, tc.calls...)
			if tc.keep {
				if !diags.HasError() || d.Id() != "1/5/11" {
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

func TestRouterVRFFirewallImport(t *testing.T) {
	type importer func(context.Context, *schema.ResourceData, interface{}) ([]*schema.ResourceData, error)
	for name, tc := range map[string]struct {
		r   *schema.Resource
		imp importer
	}{
		"ruleset": {resourceRouterVRFFirewallRuleset(), resourceRouterVRFFirewallRulesetImport},
		"binding": {resourceRouterVRFFirewallBinding(), resourceRouterVRFFirewallBindingImport},
	} {
		d := tc.r.Data(&terraform.InstanceState{ID: "1/5/9"})
		out, err := tc.imp(context.Background(), d, nil)
		if err != nil || len(out) != 1 {
			t.Fatalf("%s import: %v", name, err)
		}
		if d.Id() != "1/5/9" || d.Get("router_id") != 1 || d.Get("vrf_id") != 5 {
			t.Errorf("%s import state = %v", name, d.State().Attributes)
		}
		for _, bad := range []string{"", "1/5", "1/5/9/2", "a/5/9", "1/b/9", "1/5/c"} {
			d := tc.r.Data(&terraform.InstanceState{ID: bad})
			if _, err := tc.imp(context.Background(), d, nil); err == nil {
				t.Errorf("%s import %q accepted", name, bad)
			}
		}
	}
}
