package netactuate

import (
	"context"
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

const (
	routerGoneBody    = `{"code":404,"message":"The cloud router does not exist.","bad_fields":{"bad_field":"routerId"}}`
	vrfGoneBody       = `{"code":400,"message":"Your request is not valid.","errors":["This VRF does not exist."],"error_details":{"bad_values":{"network":"This VRF does not exist."}}}`
	interfaceGoneBody = `{"code":400,"message":"Your request is not valid.","errors":["The interface does not exist"],"error_details":{"bad_values":{"interfaceId":"The interface does not exist"}}}`
	routerErrorBody   = `{"code":500,"message":"An error occurred while processing your request. Please try again later."}`
)

func fakeRouterChildServer(t *testing.T, code int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

type routerChildRead struct {
	name     string
	resource func() *schema.Resource
	read     schema.ReadContextFunc
	id       string
	gone     map[string]struct {
		code int
		body string
	}
}

func routerChildReads() []routerChildRead {
	type answer = struct {
		code int
		body string
	}
	return []routerChildRead{
		{
			name: "vrf_interface", resource: resourceRouterVRFInterface, read: resourceRouterVRFInterfaceRead, id: "110/5/7",
			gone: map[string]answer{
				"router":    {404, routerGoneBody},
				"vrf":       {400, vrfGoneBody},
				"interface": {400, interfaceGoneBody},
			},
		},
		{
			name: "vrf", resource: resourceRouterVRF, read: resourceRouterVRFRead, id: "110/5",
			gone: map[string]answer{
				"router": {404, routerGoneBody},
				"vrf":    {400, vrfGoneBody},
			},
		},
		{
			name: "static_route", resource: resourceRouterStaticRoute, read: resourceRouterStaticRouteRead, id: "110/5/3",
			gone: map[string]answer{
				"router": {404, routerGoneBody},
				"vrf":    {400, vrfGoneBody},
				"route":  {200, `{"code":200,"data":[{"routeId":4,"network":"10.1.0.0/16"}]}`},
			},
		},
		{
			name: "ntp", resource: resourceRouterNTP, read: resourceRouterNTPRead, id: "110",
			gone: map[string]answer{
				"router": {404, routerGoneBody},
			},
		},
		{
			name: "vrf_dhcp", resource: resourceRouterVRFDHCP, read: resourceRouterVRFDHCPRead, id: "110/5",
			gone: map[string]answer{
				"router": {404, routerGoneBody},
				"vrf":    {400, vrfGoneBody},
			},
		},
	}
}

// A 5xx during refresh returns the error and keeps the resource in state.
func TestRouterChildReadServerErrorKeepsState(t *testing.T) {
	for _, tc := range routerChildReads() {
		t.Run(tc.name, func(t *testing.T) {
			srv := fakeRouterChildServer(t, http.StatusInternalServerError, routerErrorBody)
			clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

			d := tc.resource().Data(&terraform.InstanceState{ID: tc.id})
			diags := tc.read(context.Background(), d, clients)

			if !diags.HasError() {
				t.Errorf("want an error on HTTP 500, got none")
			}
			if d.Id() != tc.id {
				t.Errorf("id = %q, want %q kept", d.Id(), tc.id)
			}
		})
	}
}

func TestRouterChildReadGoneDropsState(t *testing.T) {
	for _, tc := range routerChildReads() {
		for what, a := range tc.gone {
			t.Run(tc.name+"/"+what, func(t *testing.T) {
				srv := fakeRouterChildServer(t, a.code, a.body)
				clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

				d := tc.resource().Data(&terraform.InstanceState{ID: tc.id})
				diags := tc.read(context.Background(), d, clients)

				if diags.HasError() {
					t.Errorf("want no error, got %v", diags)
				}
				if d.Id() != "" {
					t.Errorf("id = %q, want it dropped", d.Id())
				}
			})
		}
	}
}

// fakeDHCPDeleteServer answers failPath with failCode and failBody, and sends a PUT to put.
func fakeDHCPDeleteServer(t *testing.T, routerID string, failPath string, failCode int, failBody string, put chan<- struct{}) *httptest.Server {
	t.Helper()
	base := "/cloud-routing/routers/" + routerID
	ok := map[string]string{
		base:                                  `{"code":200,"data":{"id":` + routerID + `}}`,
		base + "/config/vrfs/5":               `{"code":200,"data":{"vrfId":5,"name":"vrf5"}}`,
		base + "/config/vrfs/5/services/dhcp": `{"code":200,"data":{"enabled":true,"subnet":"10.5.0.0/24","leaseTimeout":86400}}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPut && r.URL.Path == base+"/config/vrfs/5/services/dhcp" {
			put <- struct{}{}
			w.Write([]byte(`{"code":200,"data":{}}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == failPath {
			w.WriteHeader(failCode)
			w.Write([]byte(failBody))
			return
		}
		if body, found := ok[r.URL.Path]; found && r.Method == http.MethodGet {
			w.Write([]byte(body))
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Only a not-found lookup lets DHCP Delete skip the disable.
func TestRouterVRFDHCPDeleteLookupErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		routerID string
		fail     string // path suffix after /cloud-routing/routers/<id>
		code     int
		body     string
		wantErr  bool
		wantID   bool
	}{
		{"router 500", "992101", "", 500, routerErrorBody, true, true},
		{"vrf 500", "992102", "/config/vrfs/5", 500, routerErrorBody, true, true},
		{"dhcp 500", "992103", "/config/vrfs/5/services/dhcp", 500, routerErrorBody, true, true},
		{"router gone", "992104", "", 404, routerGoneBody, false, false},
		{"vrf gone", "992105", "/config/vrfs/5", 400, vrfGoneBody, false, false},
		{"dhcp vrf gone", "992106", "/config/vrfs/5/services/dhcp", 400, vrfGoneBody, false, false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			put := make(chan struct{}, 1)
			srv := fakeDHCPDeleteServer(t, tc.routerID, "/cloud-routing/routers/"+tc.routerID+tc.fail, tc.code, tc.body, put)
			clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

			id := tc.routerID + "/5"
			d := resourceRouterVRFDHCP().Data(&terraform.InstanceState{ID: id})
			done := make(chan diag.Diagnostics, 1)
			go func() { done <- resourceRouterVRFDHCPDelete(context.Background(), d, clients) }()

			var diags diag.Diagnostics
			select {
			case diags = <-done:
			case <-time.After(routerQueryDelay + 30*time.Second):
				t.Fatal("Delete did not return")
			}

			if diags.HasError() != tc.wantErr {
				t.Errorf("error = %v, want error %v", diags, tc.wantErr)
			}
			if tc.wantErr && !strings.Contains(diagsText(diags), "HTTP 500") {
				t.Errorf("error = %v, want the HTTP 500", diags)
			}
			if kept := d.Id() == id; kept != tc.wantID {
				t.Errorf("id = %q, want kept %v", d.Id(), tc.wantID)
			}
			select {
			case <-put:
				t.Errorf("Delete sent the disable PUT after a failed lookup")
			default:
			}
		})
	}
}

func diagsText(diags diag.Diagnostics) string {
	var b strings.Builder
	for _, d := range diags {
		b.WriteString(d.Summary)
		b.WriteString(d.Detail)
	}
	return b.String()
}
