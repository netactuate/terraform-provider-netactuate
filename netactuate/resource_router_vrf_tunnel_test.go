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

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

func fakeTunnelServer(t *testing.T, routerID, getStatus int, getData string, put chan<- []byte) *httptest.Server {
	path := fmt.Sprintf("/cloud-routing/routers/%d/config/vrfs/7/tunnels/4", routerID)
	configPath := fmt.Sprintf("/cloud-routing/routers/%d/config", routerID)
	createPath := fmt.Sprintf("/cloud-routing/routers/%d/config/vrfs/7/tunnels", routerID)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == configPath {
			w.Write([]byte(`{"code":200,"data":{"metadata":{"ipv4Address":"198.51.100.1"}}}`))
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == createPath {
			body, _ := io.ReadAll(r.Body)
			put <- body
			w.Write([]byte(`{"code":200,"data":{"tunnelId":4}}`))
			return
		}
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
			w.Write([]byte(`{"code":200,"data":{"tunnelId":4}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func tunnelUpdateData(t *testing.T, routerID int) *schema.ResourceData {
	d := schema.TestResourceDataRaw(t, resourceRouterVRFTunnel().Schema, map[string]interface{}{
		"router_id":               routerID,
		"vrf_id":                  7,
		"ip_key":                  5,
		"name":                    "t1",
		"mtu":                     1400,
		"ipv4_cidr":               "10.9.9.1/30",
		"endpoint_address_remote": "203.0.113.9",
	})
	d.SetId(fmt.Sprintf("%d/7/4", routerID))
	return d
}

const tunnelGetNoSource = `{"tunnelId":4,"name":"t1","description":null,"ipKey":5,"mtu":"1400","ipv4Cidr":"10.9.9.1/30","ipv6Cidr":null,"ipVersion":4,"endpointAddress":{"source":"198.51.100.1","remote":"203.0.113.9"}}`

const tunnelGetWithSource = `{"tunnelId":4,"name":"t1","description":null,"ipKey":5,"mtu":"1400","ipv4Cidr":"10.9.9.1/30","ipv6Cidr":null,"ipVersion":4,"sourceAddress":"198.51.100.7","encapsulation":"gretap","endpointAddress":{"source":"198.51.100.7","remote":"203.0.113.9"}}`

const tunnelPutV049 = `{"ipKey":5,"name":"t1","description":null,"mtu":1400,"ipv4Cidr":"10.9.9.1/30","ipv6Cidr":null,"endpointAddress":{"remote":"203.0.113.9"}}`

func waitTunnelPut(t *testing.T, put <-chan []byte) string {
	t.Helper()
	select {
	case body := <-put:
		return string(body)
	case <-time.After(10 * time.Second):
		t.Fatal("no PUT")
	}
	return ""
}

func TestRouterVRFTunnelUpdateCarriesEncapsulationAndSource(t *testing.T) {
	put := make(chan []byte, 1)
	srv := fakeTunnelServer(t, 995201, http.StatusOK, tunnelGetWithSource, put)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	go resourceRouterVRFTunnelUpdate(context.Background(), tunnelUpdateData(t, 995201), clients)

	body := waitTunnelPut(t, put)
	for _, want := range []string{`"sourceAddress":"198.51.100.7"`, `"encapsulation":"gretap"`} {
		if !strings.Contains(body, want) {
			t.Errorf("PUT body = %s, want it to contain %s", body, want)
		}
	}
}

func TestRouterVRFTunnelUpdateV049BodyUnchanged(t *testing.T) {
	put := make(chan []byte, 1)
	srv := fakeTunnelServer(t, 995202, http.StatusOK, tunnelGetNoSource, put)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	go resourceRouterVRFTunnelUpdate(context.Background(), tunnelUpdateData(t, 995202), clients)

	if body := waitTunnelPut(t, put); body != tunnelPutV049 {
		t.Fatalf("PUT body = %s\nwant      %s", body, tunnelPutV049)
	}
}

func TestRouterVRFTunnelUpdateGetErrorSendsNoPut(t *testing.T) {
	t.Parallel()
	put := make(chan []byte, 1)
	srv := fakeTunnelServer(t, 995203, http.StatusInternalServerError, `null`, put)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	done := make(chan diag.Diagnostics, 1)
	go func() {
		done <- resourceRouterVRFTunnelUpdate(context.Background(), tunnelUpdateData(t, 995203), clients)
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

func tunnelStateV049(routerID int) map[string]string {
	return map[string]string{
		"id":                      fmt.Sprintf("%d/7/4", routerID),
		"router_id":               fmt.Sprint(routerID),
		"vrf_id":                  "7",
		"tunnel_id":               "4",
		"ip_key":                  "5",
		"name":                    "t1",
		"description":             "",
		"mtu":                     "1400",
		"ipv4_cidr":               "10.9.9.1/30",
		"ipv6_cidr":               "",
		"endpoint_address_remote": "203.0.113.9",
		"endpoint_address_source": "198.51.100.1",
		"ip_version":              "4",
	}
}

func tunnelConfig(routerID int, extra map[string]interface{}) map[string]interface{} {
	raw := map[string]interface{}{
		"router_id":               routerID,
		"vrf_id":                  7,
		"ip_key":                  5,
		"name":                    "t1",
		"mtu":                     1400,
		"ipv4_cidr":               "10.9.9.1/30",
		"endpoint_address_remote": "203.0.113.9",
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func TestRouterVRFTunnelNewAttributesPlanEmpty(t *testing.T) {
	r := resourceRouterVRFTunnel()
	assertNoDiff(t)(routerAttrPlan(t, r, "110/7/4", tunnelStateV049(110), tunnelConfig(110, nil)))

	refreshed := tunnelStateV049(110)
	refreshed["encapsulation"] = "gretap"
	refreshed["source_address"] = "198.51.100.7"
	assertNoDiff(t)(routerAttrPlan(t, r, "110/7/4", refreshed, tunnelConfig(110, nil)))
	assertNoDiff(t)(routerAttrPlan(t, r, "110/7/4", refreshed, tunnelConfig(110, map[string]interface{}{
		"encapsulation": "gretap", "source_address": "198.51.100.7",
	})))
}

func TestRouterVRFTunnelNewAttributesValidation(t *testing.T) {
	r := resourceRouterVRFTunnel()
	for _, extra := range []map[string]interface{}{
		{"encapsulation": "ipip"},
		{"source_address": "2001:db8::1"},
		{"source_address": "not-an-address"},
	} {
		diags := r.Validate(terraform.NewResourceConfigRaw(tunnelConfig(110, extra)))
		if !diags.HasError() {
			t.Errorf("%v: want a validation error", extra)
		}
	}
}

func TestRouterVRFTunnelUpdateSendsConfiguredEncapsulationAndSource(t *testing.T) {
	put := make(chan []byte, 1)
	srv := fakeTunnelServer(t, 995211, http.StatusOK, tunnelGetWithSource, put)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	d := routerAttrApplyData(t, resourceRouterVRFTunnel(), "995211/7/4", tunnelStateV049(995211), tunnelConfig(995211, map[string]interface{}{
		"encapsulation": "gre", "source_address": "10.255.0.1",
	}))
	go resourceRouterVRFTunnelUpdate(context.Background(), d, clients)

	body := waitTunnelPut(t, put)
	for _, want := range []string{`"sourceAddress":"10.255.0.1"`, `"encapsulation":"gre"`} {
		if !strings.Contains(body, want) {
			t.Errorf("PUT body = %s, want it to contain %s", body, want)
		}
	}
}

func TestRouterVRFTunnelUpdateLeavesPublicSourceToAPI(t *testing.T) {
	put := make(chan []byte, 1)
	get := strings.Replace(tunnelGetWithSource, `"sourceAddress":"198.51.100.7","encapsulation":"gretap"`, `"sourceAddress":"198.51.100.1","encapsulation":"gre"`, 1)
	srv := fakeTunnelServer(t, 995212, http.StatusOK, get, put)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	go resourceRouterVRFTunnelUpdate(context.Background(), tunnelUpdateData(t, 995212), clients)

	body := waitTunnelPut(t, put)
	if strings.Contains(body, "sourceAddress") || !strings.Contains(body, `"encapsulation":"gre"`) {
		t.Fatalf("PUT body = %s, want encapsulation gre and no sourceAddress", body)
	}
}

func TestRouterVRFTunnelCreateSendsOnlyConfigured(t *testing.T) {
	for _, tc := range []struct {
		routerID int
		extra    map[string]interface{}
		want     []string
		notWant  []string
	}{
		{995213, nil, nil, []string{"sourceAddress", "encapsulation"}},
		{995214, map[string]interface{}{"encapsulation": "gretap", "source_address": "10.255.0.1"}, []string{`"sourceAddress":"10.255.0.1"`, `"encapsulation":"gretap"`}, nil},
	} {
		put := make(chan []byte, 1)
		srv := fakeTunnelServer(t, tc.routerID, http.StatusOK, tunnelGetWithSource, put)
		clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

		d := routerAttrApplyData(t, resourceRouterVRFTunnel(), "", nil, tunnelConfig(tc.routerID, tc.extra))
		go resourceRouterVRFTunnelCreate(context.Background(), d, clients)

		body := waitTunnelPut(t, put)
		for _, want := range tc.want {
			if !strings.Contains(body, want) {
				t.Errorf("POST body = %s, want it to contain %s", body, want)
			}
		}
		for _, notWant := range tc.notWant {
			if strings.Contains(body, notWant) {
				t.Errorf("POST body = %s, want no %s", body, notWant)
			}
		}
	}
}

func TestRouterVRFTunnelReadEncapsulationAndSource(t *testing.T) {
	srv := fakeTunnelServer(t, 995215, http.StatusOK, tunnelGetWithSource, nil)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	d := resourceRouterVRFTunnel().Data(&terraform.InstanceState{ID: "995215/7/4"})
	if diags := resourceRouterVRFTunnelRead(context.Background(), d, clients); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	if got := d.Get("encapsulation").(string); got != "gretap" {
		t.Errorf("encapsulation = %q, want gretap", got)
	}
	if got := d.Get("source_address").(string); got != "198.51.100.7" {
		t.Errorf("source_address = %q, want 198.51.100.7", got)
	}
}

func TestRouterVRFTunnelForceDestroyPlans(t *testing.T) {
	r := resourceRouterVRFTunnel()
	diff, err := routerAttrPlan(t, r, "110/7/4", tunnelStateV049(110), tunnelConfig(110, map[string]interface{}{"force_destroy": true}))
	if err != nil {
		t.Fatal(err)
	}
	if diff == nil || diff.Attributes["force_destroy"] == nil || diff.Attributes["force_destroy"].RequiresNew {
		t.Fatalf("diff = %+v, want an in-place force_destroy change", diff)
	}
}

func TestRouterVRFTunnelForceDestroyOnlyChangeSendsNothing(t *testing.T) {
	put := make(chan []byte, 1)
	srv := fakeTunnelServer(t, 995212, http.StatusOK, `{}`, put)
	d := routerAttrApplyData(t, resourceRouterVRFTunnel(), "995212/7/4", tunnelStateV049(995212), tunnelConfig(995212, map[string]interface{}{"force_destroy": true}))
	if diags := resourceRouterVRFTunnelUpdate(context.Background(), d, &ProviderClients{V3: gona.NewV3Client("k", srv.URL)}); diags.HasError() {
		t.Fatal(diags)
	}
	select {
	case b := <-put:
		t.Fatalf("PUT sent: %s", b)
	default:
	}
}
