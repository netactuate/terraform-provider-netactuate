package netactuate

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

// fakeWireguardPeerServer answers GET with peerJSON and POST with peer 985.
func fakeWireguardPeerServer(t *testing.T, peerJSON string, posted chan<- []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/wireguard-peers") {
			body, _ := io.ReadAll(r.Body)
			if posted != nil {
				posted <- body
			}
			w.Write([]byte(`{"code":200,"data":{"wireguardPeerId":985}}`))
			return
		}
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/wireguard-peers/985") {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"code":200,"data":` + peerJSON + `}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

const wireguardPeerNoRemoteJSON = `{"wireguardPeerId":985,"publicKey":"cHVibGljLWtleQ==","allowedIps":[{"network":"10.9.0.2/32"}],"remote":null}`

func wireguardPeerState() map[string]string {
	return map[string]string{
		"id":                    "110/5/7/985",
		"router_id":             "110",
		"vrf_id":                "5",
		"interface_id":          "7",
		"wireguard_peer_id":     "985",
		"public_key":            "cHVibGljLWtleQ==",
		"private_key":           "",
		"remote":                "",
		"allowed_ips.#":         "1",
		"allowed_ips.0.network": "10.9.0.2/32",
	}
}

func wireguardPeerConfig(extra map[string]interface{}) map[string]interface{} {
	raw := map[string]interface{}{
		"router_id":    110,
		"vrf_id":       5,
		"interface_id": 7,
		"public_key":   "cHVibGljLWtleQ==",
		"allowed_ips":  []interface{}{map[string]interface{}{"network": "10.9.0.2/32"}},
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func readWireguardPeer(t *testing.T, prior map[string]string, peerJSON string) map[string]string {
	t.Helper()
	srv := fakeWireguardPeerServer(t, peerJSON, nil)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}
	d := resourceRouterVRFInterfaceWireguardPeer().Data(&terraform.InstanceState{ID: "110/5/7/985", Attributes: prior})
	if diags := resourceRouterVRFInterfaceWireguardPeerRead(context.Background(), d, clients); diags.HasError() {
		t.Fatalf("read: %v", diags)
	}
	return d.State().Attributes
}

func TestWireguardPeerReadMapsRemoteToAddressPort(t *testing.T) {
	got := readWireguardPeer(t, wireguardPeerState(), `{"wireguardPeerId":985,"publicKey":"cHVibGljLWtleQ==","allowedIps":[{"network":"10.9.0.2/32"}],"remote":{"address":"203.0.113.5","port":"51890"}}`)
	if got["remote"] != "203.0.113.5:51890" {
		t.Fatalf("remote = %q, want 203.0.113.5:51890", got["remote"])
	}

	got = readWireguardPeer(t, wireguardPeerState(), `{"wireguardPeerId":985,"publicKey":"cHVibGljLWtleQ==","allowedIps":[{"network":"10.9.0.2/32"}],"remote":{"address":"2001:db8::1","port":51820}}`)
	if got["remote"] != "[2001:db8::1]:51820" {
		t.Fatalf("remote = %q, want [2001:db8::1]:51820", got["remote"])
	}
}

func TestWireguardPeerReadMapsNullRemoteToEmpty(t *testing.T) {
	prior := wireguardPeerState()
	prior["remote"] = "203.0.113.5:51890"
	got := readWireguardPeer(t, prior, `{"wireguardPeerId":985,"publicKey":"cHVibGljLWtleQ==","allowedIps":[{"network":"10.9.0.2/32"}],"remote":null}`)
	if got["remote"] != "" {
		t.Fatalf("remote = %q, want empty", got["remote"])
	}
}

func TestWireguardPeerReadKeepsPrivateKeyWhenOmitted(t *testing.T) {
	prior := wireguardPeerState()
	prior["private_key"] = "c3RhdGUta2V5"
	got := readWireguardPeer(t, prior, `{"wireguardPeerId":985,"publicKey":"cHVibGljLWtleQ==","allowedIps":[{"network":"10.9.0.2/32"}],"remote":null}`)
	if got["private_key"] != "c3RhdGUta2V5" {
		t.Fatalf("private_key = %q, want the state value kept", got["private_key"])
	}
}

func TestWireguardPeerReadSetsPrivateKeyWhenReturned(t *testing.T) {
	prior := wireguardPeerState()
	prior["private_key"] = "c3RhdGUta2V5"
	got := readWireguardPeer(t, prior, `{"wireguardPeerId":985,"publicKey":"cHVibGljLWtleQ==","privateKey":"YXBpLWtleQ==","allowedIps":[{"network":"10.9.0.2/32"}],"remote":null}`)
	if got["private_key"] != "YXBpLWtleQ==" {
		t.Fatalf("private_key = %q, want the API value", got["private_key"])
	}
}

func TestWireguardPeerRemoteValidation(t *testing.T) {
	r := resourceRouterVRFInterfaceWireguardPeer()
	for _, ok := range []string{"203.0.113.5:51890", "[2001:db8::1]:51820", "[::1]:1", "198.51.100.1:65535"} {
		if diags := r.Validate(terraform.NewResourceConfigRaw(wireguardPeerConfig(map[string]interface{}{"remote": ok}))); diags.HasError() {
			t.Errorf("%q: unexpected error %v", ok, diags)
		}
	}
	for _, bad := range []string{
		"1.2.3.4:051820",          // leading zero
		"1.2.3.4:+51820",          // sign
		"[::1]:0",                 // port out of range
		"1.2.3.4:65536",           // port out of range
		"host",                    // no port
		"1.2.3.4",                 // no port
		"vpn.example.com:51820",   // not an IP
		"[2001:DB8::1]:51820",     // upper case IPv6
		"[2001:db8:0:0::1]:51820", // uncompressed IPv6
		"[1.2.3.4]:51820",         // bracketed IPv4
		"[::ffff:1.2.3.4]:51820",  // IPv4-mapped
	} {
		if diags := r.Validate(terraform.NewResourceConfigRaw(wireguardPeerConfig(map[string]interface{}{"remote": bad}))); !diags.HasError() {
			t.Errorf("%q: want a validation error", bad)
		}
	}
}

// Each test that takes the router lock uses its own router ID.
func TestWireguardPeerCreateSendsRemoteObject(t *testing.T) {
	posted := make(chan []byte, 1)
	srv := fakeWireguardPeerServer(t, wireguardPeerNoRemoteJSON, posted)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	cfg := wireguardPeerConfig(map[string]interface{}{"router_id": 990110, "remote": "203.0.113.5:51890"})
	r := resourceRouterVRFInterfaceWireguardPeer()
	d := schema.TestResourceDataRaw(t, r.Schema, cfg)
	go resourceRouterVRFInterfaceWireguardPeerCreate(context.Background(), d, clients)

	body := waitForPost(t, posted)
	var got struct {
		Remote *struct {
			Address string      `json:"address"`
			Port    interface{} `json:"port"`
		} `json:"remote"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("body %s: %v", body, err)
	}
	if got.Remote == nil || got.Remote.Address != "203.0.113.5" || got.Remote.Port != float64(51890) {
		t.Fatalf("body = %s, want remote {address 203.0.113.5, port 51890}", body)
	}
}

func TestWireguardPeerCreateWithoutRemoteSendsNull(t *testing.T) {
	posted := make(chan []byte, 1)
	srv := fakeWireguardPeerServer(t, wireguardPeerNoRemoteJSON, posted)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	cfg := wireguardPeerConfig(map[string]interface{}{"router_id": 991110})
	r := resourceRouterVRFInterfaceWireguardPeer()
	d := schema.TestResourceDataRaw(t, r.Schema, cfg)
	go resourceRouterVRFInterfaceWireguardPeerCreate(context.Background(), d, clients)

	body := waitForPost(t, posted)
	if !strings.Contains(string(body), `"remote":null`) {
		t.Fatalf("body = %s, want \"remote\":null", body)
	}
}

func TestWireguardPeerExistingStatePlansEmpty(t *testing.T) {
	diff, _ := rawDiffAndData(t, resourceRouterVRFInterfaceWireguardPeer(), wireguardPeerState(), wireguardPeerConfig(nil))
	if diff != nil && (diff.RequiresNew() || len(diff.Attributes) > 0) {
		t.Fatalf("expected an empty diff, got RequiresNew=%v attrs=%v", diff.RequiresNew(), diff.Attributes)
	}

	prior := wireguardPeerState()
	prior["remote"] = "203.0.113.5:51890"
	diff, _ = rawDiffAndData(t, resourceRouterVRFInterfaceWireguardPeer(), prior, wireguardPeerConfig(map[string]interface{}{"remote": "203.0.113.5:51890"}))
	if diff != nil && (diff.RequiresNew() || len(diff.Attributes) > 0) {
		t.Fatalf("expected an empty diff, got RequiresNew=%v attrs=%v", diff.RequiresNew(), diff.Attributes)
	}
}

func waitForPost(t *testing.T, posted <-chan []byte) []byte {
	t.Helper()
	select {
	case body := <-posted:
		return body
	case <-time.After(10 * time.Second):
		t.Fatal("no POST")
		return nil
	}
}

func TestWireguardPeerCreateRejectsNonCanonicalRemote(t *testing.T) {
	var requests []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		mu.Unlock()
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	for _, remote := range []string{"203.0.113.5:051890", "[2001:DB8::1]:51820"} {
		r := resourceRouterVRFInterfaceWireguardPeer()
		d := schema.TestResourceDataRaw(t, r.Schema, wireguardPeerConfig(map[string]interface{}{"router_id": 992110, "remote": remote}))
		done := make(chan diag.Diagnostics, 1)
		go func() { done <- resourceRouterVRFInterfaceWireguardPeerCreate(context.Background(), d, clients) }()
		select {
		case diags := <-done:
			if !diags.HasError() {
				t.Fatalf("%q: want an error", remote)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%q: Create did not return before the router lock delay", remote)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 0 {
		t.Fatalf("expected no requests, got %v", requests)
	}
}

type wireguardPeerRequest struct {
	method, path string
	body         []byte
}

// fakeWireguardPeerMutationServer sends every request to requests.
func fakeWireguardPeerMutationServer(t *testing.T, peerJSON string, requests chan<- wireguardPeerRequest) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- wireguardPeerRequest{r.Method, r.URL.Path, body}
		switch r.Method {
		case http.MethodPost, http.MethodPut:
			w.Write([]byte(`{"code":200,"data":{"wireguardPeerId":985}}`))
		case http.MethodGet:
			w.Write([]byte(`{"code":200,"data":` + peerJSON + `}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func waitForRequest(t *testing.T, requests <-chan wireguardPeerRequest) wireguardPeerRequest {
	t.Helper()
	select {
	case req := <-requests:
		return req
	case <-time.After(10 * time.Second):
		t.Fatal("no request")
		return wireguardPeerRequest{}
	}
}

func wireguardPeerUpdateData(t *testing.T, id string, prior map[string]string, cfg map[string]interface{}, rawKeepalive *int) *schema.ResourceData {
	t.Helper()
	r := resourceRouterVRFInterfaceWireguardPeer()
	var priorState *terraform.InstanceState
	if prior != nil {
		priorState = &terraform.InstanceState{ID: id, Attributes: prior}
	}
	diff, err := schema.InternalMap(r.Schema).Diff(context.Background(), priorState, terraform.NewResourceConfigRaw(cfg), nil, nil, true)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	keepalive := cty.NullVal(cty.Number)
	if rawKeepalive != nil {
		keepalive = cty.NumberIntVal(int64(*rawKeepalive))
	}
	diff.RawConfig = cty.ObjectVal(map[string]cty.Value{"persistent_keepalive": keepalive})
	d, err := schema.InternalMap(r.Schema).Data(priorState, diff)
	if err != nil {
		t.Fatalf("Data: %v", err)
	}
	if prior == nil {
		d.SetId("")
	}
	return d
}

func TestWireguardPeerChangesPlanInPlace(t *testing.T) {
	prior := wireguardPeerState()
	prior["name"] = "a"
	prior["description"] = "d"
	prior["pre_shared_key"] = "cHNr"
	prior["persistent_keepalive"] = "25"
	base := map[string]interface{}{"name": "a", "description": "d", "pre_shared_key": "cHNr"}

	for name, change := range map[string]map[string]interface{}{
		"name":                 {"name": "b"},
		"description":          {"description": "e"},
		"allowed_ips":          {"allowed_ips": []interface{}{map[string]interface{}{"network": "10.9.0.3/32"}}},
		"pre_shared_key":       {"pre_shared_key": "b3RoZXI="},
		"persistent_keepalive": {"persistent_keepalive": 15},
	} {
		cfg := wireguardPeerConfig(base)
		for k, v := range change {
			cfg[k] = v
		}
		diff, _ := rawDiffAndData(t, resourceRouterVRFInterfaceWireguardPeer(), prior, cfg)
		if diff == nil || len(diff.Attributes) == 0 {
			t.Errorf("%s: want a diff", name)
			continue
		}
		if diff.RequiresNew() {
			t.Errorf("%s: want an in-place update, got a replace: %v", name, diff.Attributes)
		}
	}

	for name, change := range map[string]map[string]interface{}{
		"remote":       {"remote": "203.0.113.5:51890"},
		"router_id":    {"router_id": 111},
		"vrf_id":       {"vrf_id": 6},
		"interface_id": {"interface_id": 8},
		"public_key":   {"public_key": "b3RoZXIta2V5"},
	} {
		cfg := wireguardPeerConfig(base)
		for k, v := range change {
			cfg[k] = v
		}
		diff, _ := rawDiffAndData(t, resourceRouterVRFInterfaceWireguardPeer(), prior, cfg)
		if diff == nil || !diff.RequiresNew() {
			t.Errorf("%s: want a replace", name)
		}
	}
}

func TestWireguardPeerRefreshedKeepalivePlansEmpty(t *testing.T) {
	prior := wireguardPeerState()
	prior["persistent_keepalive"] = "25"
	diff, _ := rawDiffAndData(t, resourceRouterVRFInterfaceWireguardPeer(), prior, wireguardPeerConfig(nil))
	if diff != nil && (diff.RequiresNew() || len(diff.Attributes) > 0) {
		t.Fatalf("expected an empty diff, got RequiresNew=%v attrs=%v", diff.RequiresNew(), diff.Attributes)
	}
}

func TestWireguardPeerReadSetsKeepalive(t *testing.T) {
	got := readWireguardPeer(t, wireguardPeerState(), `{"wireguardPeerId":985,"publicKey":"cHVibGljLWtleQ==","allowedIps":[{"network":"10.9.0.2/32"}],"remote":null,"persistentKeepalive":0}`)
	if got["persistent_keepalive"] != "0" {
		t.Fatalf("persistent_keepalive = %q, want 0", got["persistent_keepalive"])
	}
}

func TestWireguardPeerUpdateSendsPUT(t *testing.T) {
	requests := make(chan wireguardPeerRequest, 10)
	srv := fakeWireguardPeerMutationServer(t, wireguardPeerNoRemoteJSON, requests)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	prior := wireguardPeerState()
	prior["id"] = "993110/5/7/985"
	prior["router_id"] = "993110"
	prior["description"] = "d"
	prior["pre_shared_key"] = "cHNr"
	prior["persistent_keepalive"] = "40"
	cfg := wireguardPeerConfig(map[string]interface{}{
		"router_id":      993110,
		"name":           "b",
		"remote":         "[2001:db8::1]:51820",
		"pre_shared_key": "cHNr",
		"allowed_ips":    []interface{}{map[string]interface{}{"network": "10.9.0.2/32"}, map[string]interface{}{"network": "10.9.1.0/24"}},
	})
	d := wireguardPeerUpdateData(t, "993110/5/7/985", prior, cfg, nil)
	go resourceRouterVRFInterfaceWireguardPeerUpdate(context.Background(), d, clients)

	req := waitForRequest(t, requests)
	if req.method != http.MethodPut || req.path != "/cloud-routing/routers/993110/config/vrfs/5/interfaces/7/wireguard-peers/985" {
		t.Fatalf("first request = %s %s, want the PUT", req.method, req.path)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(req.body, &got); err != nil {
		t.Fatalf("body %s: %v", req.body, err)
	}
	for _, key := range []string{"publicKey", "preSharedKey", "persistentKeepalive"} {
		if _, ok := got[key]; ok {
			t.Errorf("body %s: want no %s", req.body, key)
		}
	}
	if v, ok := got["description"]; !ok || v != nil {
		t.Errorf("body %s: want description null", req.body)
	}
	remote, _ := got["remote"].(map[string]interface{})
	if got["name"] != "b" || remote["address"] != "2001:db8::1" || remote["port"] != float64(51820) {
		t.Errorf("body = %s", req.body)
	}
	if ips, _ := got["allowedIps"].([]interface{}); len(ips) != 2 {
		t.Errorf("body %s: want both allowed IPs", req.body)
	}

	if next := waitForRequest(t, requests); next.method != http.MethodGet {
		t.Fatalf("second request = %s %s, want the read", next.method, next.path)
	}
}

func TestWireguardPeerUpdateSendsChangedKeyAndKeepalive(t *testing.T) {
	requests := make(chan wireguardPeerRequest, 10)
	srv := fakeWireguardPeerMutationServer(t, wireguardPeerNoRemoteJSON, requests)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	prior := wireguardPeerState()
	prior["id"] = "994110/5/7/985"
	prior["router_id"] = "994110"
	prior["pre_shared_key"] = "cHNr"
	prior["persistent_keepalive"] = "25"
	fifteen := 15
	d := wireguardPeerUpdateData(t, "994110/5/7/985", prior, wireguardPeerConfig(map[string]interface{}{"router_id": 994110, "persistent_keepalive": 15}), &fifteen)
	go resourceRouterVRFInterfaceWireguardPeerUpdate(context.Background(), d, clients)

	req := waitForRequest(t, requests)
	if req.method != http.MethodPut {
		t.Fatalf("first request = %s %s, want the PUT", req.method, req.path)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(req.body, &got); err != nil {
		t.Fatalf("body %s: %v", req.body, err)
	}
	if got["preSharedKey"] != "" || got["persistentKeepalive"] != float64(15) {
		t.Fatalf("body = %s, want preSharedKey \"\" and persistentKeepalive 15", req.body)
	}
	if v, ok := got["remote"]; !ok || v != nil {
		t.Fatalf("body = %s, want remote null", req.body)
	}
}

func TestWireguardPeerCreateWithKeepaliveSendsPUT(t *testing.T) {
	requests := make(chan wireguardPeerRequest, 10)
	srv := fakeWireguardPeerMutationServer(t, wireguardPeerNoRemoteJSON, requests)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	fifteen := 15
	d := wireguardPeerUpdateData(t, "", nil, wireguardPeerConfig(map[string]interface{}{"router_id": 995110, "name": "a", "persistent_keepalive": 15}), &fifteen)
	go resourceRouterVRFInterfaceWireguardPeerCreate(context.Background(), d, clients)

	if req := waitForRequest(t, requests); req.method != http.MethodPost {
		t.Fatalf("first request = %s %s, want the POST", req.method, req.path)
	}
	req := waitForRequest(t, requests)
	if req.method != http.MethodPut || req.path != "/cloud-routing/routers/995110/config/vrfs/5/interfaces/7/wireguard-peers/985" {
		t.Fatalf("second request = %s %s, want the PUT", req.method, req.path)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(req.body, &got); err != nil {
		t.Fatalf("body %s: %v", req.body, err)
	}
	if got["persistentKeepalive"] != float64(15) || got["name"] != "a" {
		t.Fatalf("body = %s", req.body)
	}
	if _, ok := got["preSharedKey"]; ok {
		t.Fatalf("body %s: want no preSharedKey", req.body)
	}
}

func TestWireguardPeerCreateWithoutKeepaliveSkipsPUT(t *testing.T) {
	requests := make(chan wireguardPeerRequest, 10)
	srv := fakeWireguardPeerMutationServer(t, wireguardPeerNoRemoteJSON, requests)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	d := wireguardPeerUpdateData(t, "", nil, wireguardPeerConfig(map[string]interface{}{"router_id": 996110}), nil)
	go resourceRouterVRFInterfaceWireguardPeerCreate(context.Background(), d, clients)

	if req := waitForRequest(t, requests); req.method != http.MethodPost {
		t.Fatalf("first request = %s %s, want the POST", req.method, req.path)
	}
	if req := waitForRequest(t, requests); req.method != http.MethodGet {
		t.Fatalf("second request = %s %s, want the read", req.method, req.path)
	}
}

func TestWireguardPeerUpdateClearsNameWithEmptyString(t *testing.T) {
	requests := make(chan wireguardPeerRequest, 10)
	srv := fakeWireguardPeerMutationServer(t, wireguardPeerNoRemoteJSON, requests)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	prior := wireguardPeerState()
	prior["id"] = "993111/5/7/985"
	prior["router_id"] = "993111"
	prior["name"] = "a"
	cfg := wireguardPeerConfig(map[string]interface{}{"router_id": 993111})
	delete(cfg, "name")
	d := wireguardPeerUpdateData(t, "993111/5/7/985", prior, cfg, nil)
	go resourceRouterVRFInterfaceWireguardPeerUpdate(context.Background(), d, clients)

	req := waitForRequest(t, requests)
	var got map[string]interface{}
	if err := json.Unmarshal(req.body, &got); err != nil {
		t.Fatalf("body %s: %v", req.body, err)
	}
	if v, ok := got["name"]; !ok || v != "" {
		t.Errorf("body %s: want name \"\"", req.body)
	}
}

func TestWireguardPeerRemoveRemotePlansInPlace(t *testing.T) {
	prior := wireguardPeerState()
	prior["remote"] = "203.0.113.5:51890"
	cfg := wireguardPeerConfig(nil)
	delete(cfg, "remote")
	diff, _ := rawDiffAndData(t, resourceRouterVRFInterfaceWireguardPeer(), prior, cfg)
	if diff == nil || diff.Attributes["remote"] == nil {
		t.Fatalf("diff = %v, want a remote change", diff)
	}
	if diff.RequiresNew() {
		t.Fatalf("removing remote: want in place, got %v", diff.Attributes)
	}
}

func TestWireguardPeerWithRemoteReplacesOnChange(t *testing.T) {
	prior := wireguardPeerState()
	prior["remote"] = "203.0.113.5:51890"
	prior["name"] = "a"
	cfg := wireguardPeerConfig(map[string]interface{}{"remote": "203.0.113.5:51890", "name": "b"})
	diff, _ := rawDiffAndData(t, resourceRouterVRFInterfaceWireguardPeer(), prior, cfg)
	if diff == nil || !diff.RequiresNew() {
		t.Fatalf("diff = %v, want a replace", diff)
	}
}

func TestWireguardPeerRemoteWithKeepaliveRefused(t *testing.T) {
	cfg := wireguardPeerConfig(map[string]interface{}{"remote": "203.0.113.5:51890", "persistent_keepalive": 40})
	_, err := routerAttrPlan(t, resourceRouterVRFInterfaceWireguardPeer(), "", nil, cfg)
	if err == nil || !strings.Contains(err.Error(), "it is always 25") {
		t.Fatalf("err = %v, want the keepalive refusal", err)
	}
}

func TestWireguardPeerKeepaliveZeroRefusedAtPlan(t *testing.T) {
	r := resourceRouterVRFInterfaceWireguardPeer()
	for _, v := range []int{0, 65536} {
		cfg := wireguardPeerConfig(map[string]interface{}{"persistent_keepalive": v})
		if diags := r.Validate(terraform.NewResourceConfigRaw(cfg)); !diags.HasError() {
			t.Errorf("persistent_keepalive = %d: want a validation error", v)
		}
	}
	cfg := wireguardPeerConfig(map[string]interface{}{"persistent_keepalive": 1})
	if diags := r.Validate(terraform.NewResourceConfigRaw(cfg)); diags.HasError() {
		t.Errorf("persistent_keepalive = 1: unexpected error %v", diags)
	}
}
