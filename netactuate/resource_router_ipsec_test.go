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

func routerIPSecState(autoReneg string) map[string]string {
	return map[string]string{
		"id":                        "109",
		"router_id":                 "109",
		"ike_do_auto_renegotiation": autoReneg,
	}
}

func TestRouterIPSecAutoRenegotiationDefaultTruePlansEmpty(t *testing.T) {
	diff, _ := rawDiffAndData(t, resourceRouterIPSec(), routerIPSecState("true"), map[string]interface{}{"router_id": 109})
	if diff != nil {
		if a := diff.Attributes["ike_do_auto_renegotiation"]; a != nil {
			t.Fatalf("unexpected diff on ike_do_auto_renegotiation: %#v", a)
		}
	}
}

func TestRouterIPSecAutoRenegotiationFalseUpdatesInPlace(t *testing.T) {
	diff, _ := rawDiffAndData(t, resourceRouterIPSec(), routerIPSecState("false"), map[string]interface{}{"router_id": 109})
	if diff == nil {
		t.Fatal("expected a diff")
	}
	a := diff.Attributes["ike_do_auto_renegotiation"]
	if a == nil || a.Old != "false" || a.New != "true" {
		t.Fatalf("ike_do_auto_renegotiation diff = %#v, want false -> true", a)
	}
	if diff.RequiresNew() {
		t.Fatal("the change must update in place, not replace")
	}
}

func TestRouterIPSecAutoRenegotiationExplicitPlansEmpty(t *testing.T) {
	for _, v := range []bool{true, false} {
		state := routerIPSecState("false")
		if v {
			state = routerIPSecState("true")
		}
		diff, _ := rawDiffAndData(t, resourceRouterIPSec(), state, map[string]interface{}{"router_id": 109, "ike_do_auto_renegotiation": v})
		if diff != nil && diff.Attributes["ike_do_auto_renegotiation"] != nil {
			t.Fatalf("explicit %v: unexpected diff %#v", v, diff.Attributes["ike_do_auto_renegotiation"])
		}
	}
}

func TestRouterIPSecCreateRequestDefaultsTrue(t *testing.T) {
	_, d := rawDiffAndData(t, resourceRouterIPSec(), map[string]string{}, map[string]interface{}{"router_id": 109})
	req := buildIPSecConfigRequest(d)
	if !req.IKEGroup.DoAutoRenegotiation {
		t.Fatal("DoAutoRenegotiation = false, want true when not configured")
	}
}

// The test checks the PUT on the fake and doesn't wait for Delete's router lock.
func TestRouterIPSecDeleteSendsAutoRenegotiationTrue(t *testing.T) {
	put := make(chan []byte, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/cloud-routing/routers/993109/config/ipSec" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		put <- body
		w.Write([]byte(`{"code":200,"data":{}}`))
	}))
	t.Cleanup(srv.Close)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	d := resourceRouterIPSec().Data(&terraform.InstanceState{ID: "993109", Attributes: routerIPSecState("false")})
	go resourceRouterIPSecDelete(context.Background(), d, clients)

	select {
	case body := <-put:
		if !strings.Contains(string(body), `"doAutoRenegotiation":true`) {
			t.Fatalf("PUT body = %s, want \"doAutoRenegotiation\":true", body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no PUT")
	}
}

func fakeIPSecServer(t *testing.T, routerID, getStatus int, getData string, put chan<- []byte) *httptest.Server {
	path := fmt.Sprintf("/cloud-routing/routers/%d/config/ipSec", routerID)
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
			w.Write([]byte(`{"code":200,"data":{"routerId":` + fmt.Sprint(routerID) + `}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// routerIPSecData is config with every argument at its default.
func routerIPSecData(t *testing.T, routerID int, create bool) *schema.ResourceData {
	d := schema.TestResourceDataRaw(t, resourceRouterIPSec().Schema, map[string]interface{}{
		"router_id":                 routerID,
		"ike_do_auto_renegotiation": false,
	})
	if !create {
		d.SetId(fmt.Sprint(routerID))
	}
	return d
}

const ipsecGetNoDPD = `{"ikeGroup":{"doAutoRenegotiation":false,"keyExchangeVersion":2,"lifetimeSeconds":28800,"dhGroupNumber":14,"encryption":"aes256","hash":"sha256","prf":"prfsha256"},"espGroup":{"lifetimeSeconds":3600,"encryption":"aes256","hash":"sha256"}}`

const ipsecGetWithDPD = `{"ikeGroup":{"doAutoRenegotiation":false,"deadPeerDetection":{"action":"restart","interval":10,"timeout":60},"keyExchangeVersion":2,"lifetimeSeconds":28800,"dhGroupNumber":14,"encryption":"aes256","hash":"sha256","prf":"prfsha256"},"espGroup":{"lifetimeSeconds":3600,"encryption":"aes256","hash":"sha256"}}`

const ipsecPutV049 = `{"ikeGroup":{"doAutoRenegotiation":false,"keyExchangeVersion":2,"lifetimeSeconds":28800,"dhGroupNumber":14,"encryption":"aes256","hash":"sha256","prf":"prfsha256"},"espGroup":{"lifetimeSeconds":3600,"encryption":"aes256","hash":"sha256"}}`

const ipsecDPDSet = `"deadPeerDetection":{"action":"restart","interval":10,"timeout":60}`

func waitIPSecPut(t *testing.T, put <-chan []byte) string {
	t.Helper()
	select {
	case body := <-put:
		return string(body)
	case <-time.After(10 * time.Second):
		t.Fatal("no PUT")
	}
	return ""
}

func TestRouterIPSecCreateAndUpdateCarryDeadPeerDetection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		routerID int
		create   bool
	}{
		{"create", 995301, true},
		{"update", 995302, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			put := make(chan []byte, 1)
			srv := fakeIPSecServer(t, tc.routerID, http.StatusOK, ipsecGetWithDPD, put)
			clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

			d := routerIPSecData(t, tc.routerID, tc.create)
			if tc.create {
				go resourceRouterIPSecCreate(context.Background(), d, clients)
			} else {
				go resourceRouterIPSecUpdate(context.Background(), d, clients)
			}

			if body := waitIPSecPut(t, put); !strings.Contains(body, ipsecDPDSet) {
				t.Fatalf("PUT body = %s, want it to contain %s", body, ipsecDPDSet)
			}
		})
	}
}

func TestRouterIPSecCreateAndUpdateV049BodyUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name     string
		routerID int
		create   bool
	}{
		{"create", 995303, true},
		{"update", 995304, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			put := make(chan []byte, 1)
			srv := fakeIPSecServer(t, tc.routerID, http.StatusOK, ipsecGetNoDPD, put)
			clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

			d := routerIPSecData(t, tc.routerID, tc.create)
			if tc.create {
				go resourceRouterIPSecCreate(context.Background(), d, clients)
			} else {
				go resourceRouterIPSecUpdate(context.Background(), d, clients)
			}

			if body := waitIPSecPut(t, put); body != ipsecPutV049 {
				t.Fatalf("PUT body = %s\nwant      %s", body, ipsecPutV049)
			}
		})
	}
}

func TestRouterIPSecCreateOnUnconfiguredRouterBodyUnchanged(t *testing.T) {
	put := make(chan []byte, 1)
	srv := fakeIPSecServer(t, 995305, http.StatusOK, `null`, put)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	go resourceRouterIPSecCreate(context.Background(), routerIPSecData(t, 995305, true), clients)

	if body := waitIPSecPut(t, put); body != ipsecPutV049 {
		t.Fatalf("PUT body = %s\nwant      %s", body, ipsecPutV049)
	}
}

func TestRouterIPSecGetErrorSendsNoPut(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		routerID int
		create   bool
	}{
		{"create", 995306, true},
		{"update", 995307, false},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			put := make(chan []byte, 1)
			srv := fakeIPSecServer(t, tc.routerID, http.StatusInternalServerError, `null`, put)
			clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

			d := routerIPSecData(t, tc.routerID, tc.create)
			done := make(chan diag.Diagnostics, 1)
			go func() {
				if tc.create {
					done <- resourceRouterIPSecCreate(context.Background(), d, clients)
				} else {
					done <- resourceRouterIPSecUpdate(context.Background(), d, clients)
				}
			}()

			select {
			case diags := <-done:
				if !diags.HasError() {
					t.Fatal("want an error")
				}
				if tc.create && d.Id() != "" {
					t.Fatalf("a failed Create must not set an id, got %q", d.Id())
				}
			case body := <-put:
				t.Fatalf("unexpected PUT %s", body)
			case <-time.After(routerQueryDelay + 30*time.Second):
				t.Fatal("did not return")
			}
			select {
			case body := <-put:
				t.Fatalf("unexpected PUT %s", body)
			default:
			}
		})
	}
}

func TestRouterIPSecDeleteSendsNoDeadPeerDetection(t *testing.T) {
	put := make(chan []byte, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/cloud-routing/routers/995308/config/ipSec" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		put <- body
		w.Write([]byte(`{"code":200,"data":{}}`))
	}))
	t.Cleanup(srv.Close)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	d := resourceRouterIPSec().Data(&terraform.InstanceState{ID: "995308", Attributes: routerIPSecState("false")})
	go resourceRouterIPSecDelete(context.Background(), d, clients)

	if body := waitIPSecPut(t, put); strings.Contains(body, "deadPeerDetection") {
		t.Fatalf("PUT body = %s, want no deadPeerDetection", body)
	}
}

func routerIPSecStateV049() map[string]string {
	return map[string]string{
		"id":                        "109",
		"router_id":                 "109",
		"ike_do_auto_renegotiation": "false",
		"ike_key_exchange_version":  "2",
		"ike_lifetime_seconds":      "28800",
		"ike_dh_group_number":       "14",
		"ike_encryption":            "aes256",
		"ike_hash":                  "sha256",
		"ike_prf":                   "prfsha256",
		"esp_lifetime_seconds":      "3600",
		"esp_encryption":            "aes256",
		"esp_hash":                  "sha256",
	}
}

func routerIPSecConfig(routerID int, extra map[string]interface{}) map[string]interface{} {
	raw := map[string]interface{}{"router_id": routerID, "ike_do_auto_renegotiation": false}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func TestRouterIPSecDeadPeerDetectionPlanEmpty(t *testing.T) {
	r := resourceRouterIPSec()
	assertNoDiff(t)(routerAttrPlan(t, r, "109", routerIPSecStateV049(), routerIPSecConfig(109, nil)))

	refreshed := routerIPSecStateV049()
	refreshed["ike_dead_peer_detection_action"] = "clear"
	refreshed["ike_dead_peer_detection_interval"] = "30"
	refreshed["ike_dead_peer_detection_timeout"] = "120"
	assertNoDiff(t)(routerAttrPlan(t, r, "109", refreshed, routerIPSecConfig(109, nil)))
	assertNoDiff(t)(routerAttrPlan(t, r, "109", refreshed, routerIPSecConfig(109, map[string]interface{}{
		"ike_dead_peer_detection_action": "clear", "ike_dead_peer_detection_interval": 30, "ike_dead_peer_detection_timeout": 120,
	})))
}

func TestRouterIPSecDeadPeerDetectionValidation(t *testing.T) {
	r := resourceRouterIPSec()
	for _, extra := range []map[string]interface{}{
		{"ike_dead_peer_detection_action": "none"},
		{"ike_dead_peer_detection_interval": 0},
		{"ike_dead_peer_detection_interval": 86401},
		{"ike_dead_peer_detection_timeout": 0},
		{"ike_dead_peer_detection_timeout": 86401},
	} {
		if diags := r.Validate(terraform.NewResourceConfigRaw(routerIPSecConfig(109, extra))); !diags.HasError() {
			t.Errorf("%v: want a validation error", extra)
		}
	}
}

// A configured DPD member replaces the API's and the rest are kept.
func TestRouterIPSecDeadPeerDetectionMerge(t *testing.T) {
	r := resourceRouterIPSec()
	current := &gona.RouterIPSecDeadPeerDetection{Action: "restart", Interval: 10, Timeout: 60}

	d := routerAttrApplyData(t, r, "109", routerIPSecStateV049(), routerIPSecConfig(109, nil))
	if got := routerIPSecDeadPeerDetection(d, current); got != current {
		t.Errorf("unset: %+v, want the API's", got)
	}
	if got := routerIPSecDeadPeerDetection(d, nil); got != nil {
		t.Errorf("unset, none on the API: %+v, want nil", got)
	}

	d = routerAttrApplyData(t, r, "109", routerIPSecStateV049(), routerIPSecConfig(109, map[string]interface{}{"ike_dead_peer_detection_timeout": 300}))
	if got := routerIPSecDeadPeerDetection(d, current); got == nil || *got != (gona.RouterIPSecDeadPeerDetection{Action: "restart", Interval: 10, Timeout: 300}) {
		t.Errorf("timeout set: %+v, want restart/10/300", got)
	}
	if got := routerIPSecDeadPeerDetection(d, nil); got == nil || *got != (gona.RouterIPSecDeadPeerDetection{Action: "clear", Interval: 30, Timeout: 300}) {
		t.Errorf("timeout set, none on the API: %+v, want clear/30/300", got)
	}
}

func TestRouterIPSecCreateAndUpdateSendConfiguredDeadPeerDetection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		routerID int
		create   bool
	}{
		{"create", 995311, true},
		{"update", 995312, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			put := make(chan []byte, 1)
			srv := fakeIPSecServer(t, tc.routerID, http.StatusOK, ipsecGetWithDPD, put)
			clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

			raw := routerIPSecConfig(tc.routerID, map[string]interface{}{
				"ike_dead_peer_detection_action": "restart", "ike_dead_peer_detection_interval": 15, "ike_dead_peer_detection_timeout": 45,
			})
			var prior map[string]string
			if !tc.create {
				prior = routerIPSecStateV049()
				prior["id"], prior["router_id"] = fmt.Sprint(tc.routerID), fmt.Sprint(tc.routerID)
			}
			d := routerAttrApplyData(t, resourceRouterIPSec(), fmt.Sprint(tc.routerID), prior, raw)
			if tc.create {
				go resourceRouterIPSecCreate(context.Background(), d, clients)
			} else {
				go resourceRouterIPSecUpdate(context.Background(), d, clients)
			}

			want := `"deadPeerDetection":{"action":"restart","interval":15,"timeout":45}`
			if body := waitIPSecPut(t, put); !strings.Contains(body, want) {
				t.Fatalf("PUT body = %s, want it to contain %s", body, want)
			}
		})
	}
}

func TestRouterIPSecReadDeadPeerDetection(t *testing.T) {
	srv := fakeIPSecServer(t, 995313, http.StatusOK, ipsecGetWithDPD, nil)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	d := resourceRouterIPSec().Data(&terraform.InstanceState{ID: "995313"})
	if diags := resourceRouterIPSecRead(context.Background(), d, clients); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	state := d.State().Attributes
	if state["ike_dead_peer_detection_action"] != "restart" || state["ike_dead_peer_detection_interval"] != "10" || state["ike_dead_peer_detection_timeout"] != "60" {
		t.Fatalf("state = %v, want restart/10/60", state)
	}

	srv = fakeIPSecServer(t, 995314, http.StatusOK, ipsecGetNoDPD, nil)
	clients = &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}
	d = resourceRouterIPSec().Data(&terraform.InstanceState{ID: "995314"})
	if diags := resourceRouterIPSecRead(context.Background(), d, clients); diags.HasError() {
		t.Fatalf("Read: %v", diags)
	}
	if _, ok := d.State().Attributes["ike_dead_peer_detection_action"]; ok {
		t.Fatalf("no DPD in the GET: state = %v, want no ike_dead_peer_detection_action", d.State().Attributes)
	}
}
