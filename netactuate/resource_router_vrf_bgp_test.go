package netactuate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

func vrfBGPState(subnets ...string) map[string]string {
	s := map[string]string{
		"id":         "110/1",
		"router_id":  "110",
		"vrf_id":     "1",
		"local_asn":  "65010",
		"networks.#": strconv.Itoa(len(subnets)),
	}
	for i, subnet := range subnets {
		s["networks."+strconv.Itoa(i)+".subnet"] = subnet
	}
	return s
}

func vrfBGPConfig(subnets ...string) map[string]interface{} {
	networks := make([]interface{}, len(subnets))
	for i, subnet := range subnets {
		networks[i] = map[string]interface{}{"subnet": subnet}
	}
	return map[string]interface{}{
		"router_id": 110,
		"vrf_id":    1,
		"local_asn": "65010",
		"networks":  networks,
	}
}

func vrfBGPNetworkDiffs(t *testing.T, state map[string]string, config map[string]interface{}) map[string]string {
	t.Helper()
	diff, _ := rawDiffAndData(t, resourceRouterVRFBGP(), state, config)
	got := map[string]string{}
	if diff == nil {
		return got
	}
	if diff.RequiresNew() {
		t.Fatalf("expected no replacement, got %v", diff.Attributes)
	}
	for k, v := range diff.Attributes {
		got[k] = v.Old + " -> " + v.New
	}
	return got
}

func TestRouterVRFBGPNetworksSameOrderNoDiff(t *testing.T) {
	state := vrfBGPState("10.110.0.0/24", "192.0.2.0/24", "2001:db8:110::/48")
	config := vrfBGPConfig("10.110.0.0/24", "192.0.2.0/24", "2001:db8:110::/48")
	if got := vrfBGPNetworkDiffs(t, state, config); len(got) > 0 {
		t.Fatalf("expected an empty diff, got %v", got)
	}
}

func TestRouterVRFBGPNetworksReorderNoDiff(t *testing.T) {
	state := vrfBGPState("10.110.0.0/24", "192.0.2.0/24", "2001:db8:110::/48")
	cases := map[string][]string{
		"ipv6 first":      {"2001:db8:110::/48", "10.110.0.0/24", "192.0.2.0/24"},
		"ipv4 swapped":    {"192.0.2.0/24", "10.110.0.0/24", "2001:db8:110::/48"},
		"fully reversed":  {"2001:db8:110::/48", "192.0.2.0/24", "10.110.0.0/24"},
		"ipv6 in between": {"10.110.0.0/24", "2001:db8:110::/48", "192.0.2.0/24"},
	}
	for name, subnets := range cases {
		t.Run(name, func(t *testing.T) {
			if got := vrfBGPNetworkDiffs(t, state, vrfBGPConfig(subnets...)); len(got) > 0 {
				t.Fatalf("expected an empty diff for a reordered config, got %v", got)
			}
		})
	}
}

func TestRouterVRFBGPNetworksRealChangeDiffs(t *testing.T) {
	state := vrfBGPState("10.110.0.0/24", "2001:db8:110::/48")
	cases := map[string]struct {
		subnets []string
		attr    string
	}{
		"add":              {[]string{"10.110.0.0/24", "2001:db8:110::/48", "198.51.100.0/24"}, "networks.#"},
		"add, reordered":   {[]string{"198.51.100.0/24", "2001:db8:110::/48", "10.110.0.0/24"}, "networks.#"},
		"remove":           {[]string{"10.110.0.0/24"}, "networks.#"},
		"remove, other":    {[]string{"2001:db8:110::/48"}, "networks.#"},
		"replace":          {[]string{"10.110.0.0/24", "2001:db8:999::/48"}, "networks.1.subnet"},
		"replace, swapped": {[]string{"2001:db8:999::/48", "10.110.0.0/24"}, "networks.0.subnet"},
		"remove all":       {[]string{}, "networks.#"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := vrfBGPNetworkDiffs(t, state, vrfBGPConfig(tc.subnets...))
			if _, ok := got[tc.attr]; !ok {
				t.Fatalf("expected a diff on %s, got %v", tc.attr, got)
			}
		})
	}
}

func TestRouterVRFBGPNetworksDuplicates(t *testing.T) {
	cases := map[string]struct {
		state    []string
		config   []string
		wantDiff bool
	}{
		"config repeats a subnet":      {[]string{"10.110.0.0/24", "2001:db8:110::/48"}, []string{"10.110.0.0/24", "2001:db8:110::/48", "10.110.0.0/24"}, true},
		"state repeats a subnet":       {[]string{"10.110.0.0/24", "10.110.0.0/24"}, []string{"10.110.0.0/24", "2001:db8:110::/48"}, true},
		"same length, other duplicate": {[]string{"10.110.0.0/24", "10.110.0.0/24", "2001:db8:110::/48"}, []string{"10.110.0.0/24", "2001:db8:110::/48", "2001:db8:110::/48"}, true},
		"same duplicates, reordered":   {[]string{"10.110.0.0/24", "10.110.0.0/24", "2001:db8:110::/48"}, []string{"2001:db8:110::/48", "10.110.0.0/24", "10.110.0.0/24"}, false},
		"same duplicates, same order":  {[]string{"10.110.0.0/24", "10.110.0.0/24"}, []string{"10.110.0.0/24", "10.110.0.0/24"}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := vrfBGPNetworkDiffs(t, vrfBGPState(tc.state...), vrfBGPConfig(tc.config...))
			if tc.wantDiff && len(got) == 0 {
				t.Fatal("expected a diff, got none")
			}
			if !tc.wantDiff && len(got) > 0 {
				t.Fatalf("expected an empty diff, got %v", got)
			}
		})
	}
}

func TestRouterVRFBGPNetworksReorderWithOtherChange(t *testing.T) {
	state := vrfBGPState("10.110.0.0/24", "2001:db8:110::/48")
	config := vrfBGPConfig("2001:db8:110::/48", "10.110.0.0/24")
	config["local_asn"] = "65011"
	diff, d := rawDiffAndData(t, resourceRouterVRFBGP(), state, config)
	if diff == nil || diff.Attributes["local_asn"] == nil {
		t.Fatalf("expected a local_asn diff, got %v", diff)
	}
	for k := range diff.Attributes {
		if strings.HasPrefix(k, "networks") {
			t.Fatalf("expected no networks diff, got %s in %v", k, diff.Attributes)
		}
	}
	networks := d.Get("networks").([]interface{})
	if len(networks) != 2 ||
		networks[0].(map[string]interface{})["subnet"] != "10.110.0.0/24" ||
		networks[1].(map[string]interface{})["subnet"] != "2001:db8:110::/48" {
		t.Fatalf("expected the state order, got %v", networks)
	}
}

func TestRouterVRFBGPRouterIDPlanEmpty(t *testing.T) {
	r := resourceRouterVRFBGP()
	config := vrfBGPConfig("192.0.2.0/24")
	assertNoDiff(t)(routerAttrPlan(t, r, "110/1", vrfBGPState("192.0.2.0/24"), config))

	refreshed := vrfBGPState("192.0.2.0/24")
	refreshed["bgp_router_id"] = "10.255.0.1"
	assertNoDiff(t)(routerAttrPlan(t, r, "110/1", refreshed, config))

	refreshed["bgp_router_id"] = ""
	assertNoDiff(t)(routerAttrPlan(t, r, "110/1", refreshed, config))

	config["bgp_router_id"] = "10.255.0.1"
	refreshed["bgp_router_id"] = "10.255.0.1"
	assertNoDiff(t)(routerAttrPlan(t, r, "110/1", refreshed, config))
}

func TestRouterVRFBGPRouterIDValidation(t *testing.T) {
	r := resourceRouterVRFBGP()
	for _, v := range []string{"2001:db8::1", "10.255.0.1/32", "router"} {
		config := vrfBGPConfig("192.0.2.0/24")
		config["bgp_router_id"] = v
		if diags := r.Validate(terraform.NewResourceConfigRaw(config)); !diags.HasError() {
			t.Errorf("%q: want a validation error", v)
		}
	}
}

func fakeVRFBGPServer(t *testing.T, routerID int, getData string, put chan<- []byte) *httptest.Server {
	path := fmt.Sprintf("/cloud-routing/routers/%d/config/vrfs/1/bgp", routerID)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			w.Write([]byte(`{"code":200,"data":` + getData + `}`))
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			put <- body
			w.Write([]byte(`{"code":200,"data":{"routerId":` + fmt.Sprint(routerID) + `}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRouterVRFBGPUpdateSendsRouterIDOnlyWhenSet(t *testing.T) {
	for _, tc := range []struct {
		routerID       int
		routerIDConfig string
		want           string
	}{
		{995411, "", `{"networks":[{"subnet":"192.0.2.0/24"}],"asn":{"local":"65010"}}`},
		{995412, "10.255.0.1", `{"networks":[{"subnet":"192.0.2.0/24"}],"asn":{"local":"65010"},"bgpRouterId":"10.255.0.1"}`},
	} {
		put := make(chan []byte, 1)
		srv := fakeVRFBGPServer(t, tc.routerID, `{"localAsn":"65010","bgpRouterId":"10.255.0.9","networks":[],"neighbors":[]}`, put)
		clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

		config := vrfBGPConfig("192.0.2.0/24")
		config["router_id"] = tc.routerID
		if tc.routerIDConfig != "" {
			config["bgp_router_id"] = tc.routerIDConfig
		}
		state := vrfBGPState("192.0.2.0/24")
		state["id"], state["router_id"] = fmt.Sprintf("%d/1", tc.routerID), fmt.Sprint(tc.routerID)
		d := routerAttrApplyData(t, resourceRouterVRFBGP(), state["id"], state, config)
		go resourceRouterVRFBGPUpdate(context.Background(), d, clients)

		select {
		case body := <-put:
			if string(body) != tc.want {
				t.Errorf("PUT body = %s\nwant      %s", body, tc.want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no PUT")
		}
	}
}

func TestRouterVRFBGPReadRouterID(t *testing.T) {
	for _, tc := range []struct {
		get, want string
	}{
		{`{"localAsn":"65010","routerId":"10.255.0.1","bgpRouterId":"10.255.0.1","networks":[],"neighbors":[]}`, "10.255.0.1"},
		{`{"localAsn":"65010","routerId":null,"bgpRouterId":null,"networks":[],"neighbors":[]}`, ""},
	} {
		srv := fakeVRFBGPServer(t, 995413, tc.get, nil)
		clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

		d := resourceRouterVRFBGP().Data(&terraform.InstanceState{ID: "995413/1"})
		if diags := resourceRouterVRFBGPRead(context.Background(), d, clients); diags.HasError() {
			t.Fatalf("Read: %v", diags)
		}
		if got := d.Get("bgp_router_id").(string); got != tc.want {
			t.Errorf("bgp_router_id = %q, want %q", got, tc.want)
		}
	}
}
