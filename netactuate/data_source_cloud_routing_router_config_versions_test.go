package netactuate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

const (
	configVersionGoneBody   = `{"code":400,"message":"Your request is not valid.","errors":["Stored version does not exist."]}`
	configAgainstGoneBody   = `{"code":400,"message":"Your request is not valid.","errors":["Stored comparison version does not exist."]}`
	configVersionDetailBody = `{"code":200,"data":{"version":5,"createdOn":"2026-11-13T10:00:00.000Z","summary":"Interface 4 created",
		"config":{"interfaces":{"wireguard":{"wg0":{"port":"51820","private-key":"********"}}}}}}`
	configVersionDiffBody = `{"code":200,"data":[
		{"op":"delete","path":["interfaces","dummy","dum1","address"],"value":null},
		{"op":"set","path":["interfaces","wireguard","wg0","address"],"value":["10.0.0.1/30","10.0.1.1/30"]},
		{"op":"set","path":["interfaces","wireguard","wg0","port"],"value":"51820"}]}`
)

// fakeConfigVersionServer answers the given paths and records each request.
func fakeConfigVersionServer(t *testing.T, routes map[string]string, seen *[]string) *ProviderClients {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		q.Del("key")
		req := r.URL.Path
		if len(q) > 0 {
			req += "?" + q.Encode()
		}
		*seen = append(*seen, req)
		body, ok := routes[req]
		if !ok {
			t.Errorf("unexpected request %s", req)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if strings.HasPrefix(body, `{"code":400`) {
			w.WriteHeader(http.StatusBadRequest)
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &ProviderClients{V3: gona.NewV3Client("k", srv.URL)}
}

func TestCloudRoutingRouterConfigVersionsDataSourceRead(t *testing.T) {
	list := `{"code":200,"data":[
		{"version":5,"createdOn":"2026-11-13T10:00:00.000Z","summary":"Interface 4 created"},
		{"version":4,"createdOn":"2026-11-13T09:00:00.000Z","summary":"Router 7 updated"}]}`
	cases := []struct {
		name    string
		raw     map[string]interface{}
		request string
	}{
		{"no paging", map[string]interface{}{"router_id": 7}, "/cloud-routing/routers/7/config-versions"},
		{"limit and before", map[string]interface{}{"router_id": 7, "limit": 2, "before": 6}, "/cloud-routing/routers/7/config-versions?before=6&limit=2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen []string
			clients := fakeConfigVersionServer(t, map[string]string{tc.request: list}, &seen)
			d := schema.TestResourceDataRaw(t, dataSourceCloudRoutingRouterConfigVersions().Schema, tc.raw)
			if diags := dataSourceCloudRoutingRouterConfigVersionsRead(context.Background(), d, clients); diags.HasError() {
				t.Fatalf("read: %v", diags)
			}
			if len(seen) != 1 || seen[0] != tc.request {
				t.Fatalf("requests = %v, want [%s]", seen, tc.request)
			}
			versions := d.Get("versions").([]interface{})
			if len(versions) != 2 {
				t.Fatalf("versions = %v", versions)
			}
			first := versions[0].(map[string]interface{})
			if first["version"] != 5 || first["created_on"] != "2026-11-13T10:00:00.000Z" || first["summary"] != "Interface 4 created" {
				t.Fatalf("first = %v", first)
			}
			if versions[1].(map[string]interface{})["version"] != 4 {
				t.Fatalf("second = %v", versions[1])
			}
			if d.Id() != "cloud-router-7-config-versions" {
				t.Fatalf("id = %q", d.Id())
			}
		})
	}
}

func TestCloudRoutingRouterConfigVersionsValidation(t *testing.T) {
	cases := []struct {
		name    string
		r       *schema.Resource
		raw     map[string]interface{}
		wantErr bool
	}{
		{"limit 1", dataSourceCloudRoutingRouterConfigVersions(), map[string]interface{}{"router_id": 7, "limit": 1}, false},
		{"limit 200", dataSourceCloudRoutingRouterConfigVersions(), map[string]interface{}{"router_id": 7, "limit": 200}, false},
		{"limit 0", dataSourceCloudRoutingRouterConfigVersions(), map[string]interface{}{"router_id": 7, "limit": 0}, true},
		{"limit 201", dataSourceCloudRoutingRouterConfigVersions(), map[string]interface{}{"router_id": 7, "limit": 201}, true},
		{"before 0", dataSourceCloudRoutingRouterConfigVersions(), map[string]interface{}{"router_id": 7, "before": 0}, true},
		{"version 0", dataSourceCloudRoutingRouterConfigVersion(), map[string]interface{}{"router_id": 7, "version": 0}, true},
		{"against 0", dataSourceCloudRoutingRouterConfigVersion(), map[string]interface{}{"router_id": 7, "version": 2, "against": 0}, true},
		{"version 2 against 1", dataSourceCloudRoutingRouterConfigVersion(), map[string]interface{}{"router_id": 7, "version": 2, "against": 1}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diags := tc.r.Validate(terraform.NewResourceConfigRaw(tc.raw))
			if diags.HasError() != tc.wantErr {
				t.Fatalf("diags = %v, wantErr %v", diags, tc.wantErr)
			}
		})
	}
}

func TestCloudRoutingRouterConfigVersionDataSourceRead(t *testing.T) {
	const (
		detail = "/cloud-routing/routers/7/config-versions/5"
		diff   = "/cloud-routing/routers/7/config-versions/5/diff"
	)
	wantChanges := `[{"op":"delete","path":["interfaces","dummy","dum1","address"],"value":null},` +
		`{"op":"set","path":["interfaces","wireguard","wg0","address"],"value":["10.0.0.1/30","10.0.1.1/30"]},` +
		`{"op":"set","path":["interfaces","wireguard","wg0","port"],"value":"51820"}]`
	cases := []struct {
		name        string
		raw         map[string]interface{}
		routes      map[string]string
		wantChanges string
		wantErr     string
	}{
		{
			name:        "against previous",
			raw:         map[string]interface{}{"router_id": 7, "version": 5},
			routes:      map[string]string{detail: configVersionDetailBody, diff: configVersionDiffBody},
			wantChanges: wantChanges,
		},
		{
			name:        "against a version",
			raw:         map[string]interface{}{"router_id": 7, "version": 5, "against": 2},
			routes:      map[string]string{detail: configVersionDetailBody, diff + "?against=2": configVersionDiffBody},
			wantChanges: wantChanges,
		},
		{
			name:        "no changes",
			raw:         map[string]interface{}{"router_id": 7, "version": 5},
			routes:      map[string]string{detail: configVersionDetailBody, diff: `{"code":200,"data":[]}`},
			wantChanges: `[]`,
		},
		{
			name:        "oldest stored version",
			raw:         map[string]interface{}{"router_id": 7, "version": 5},
			routes:      map[string]string{detail: configVersionDetailBody, diff: configAgainstGoneBody},
			wantChanges: `null`,
		},
		{
			name:    "missing version",
			raw:     map[string]interface{}{"router_id": 7, "version": 5},
			routes:  map[string]string{detail: configVersionGoneBody},
			wantErr: "Stored version does not exist.",
		},
		{
			name:    "missing against version",
			raw:     map[string]interface{}{"router_id": 7, "version": 5, "against": 2},
			routes:  map[string]string{detail: configVersionDetailBody, diff + "?against=2": configAgainstGoneBody},
			wantErr: "Stored comparison version does not exist.",
		},
		{
			name:    "diff server error",
			raw:     map[string]interface{}{"router_id": 7, "version": 5},
			routes:  map[string]string{detail: configVersionDetailBody, diff: `{"code":400,"message":"Your request is not valid.","errors":["This cloud router is not ready."]}`},
			wantErr: "not ready",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen []string
			clients := fakeConfigVersionServer(t, tc.routes, &seen)
			d := schema.TestResourceDataRaw(t, dataSourceCloudRoutingRouterConfigVersion().Schema, tc.raw)
			diags := dataSourceCloudRoutingRouterConfigVersionRead(context.Background(), d, clients)
			if tc.wantErr != "" {
				if !diags.HasError() || !strings.Contains(diags[0].Summary, tc.wantErr) {
					t.Fatalf("diags = %v, want an error containing %q", diags, tc.wantErr)
				}
				if d.Id() != "" {
					t.Fatalf("id = %q, want unset on error", d.Id())
				}
				return
			}
			if diags.HasError() {
				t.Fatalf("read: %v", diags)
			}
			if d.Get("created_on") != "2026-11-13T10:00:00.000Z" || d.Get("summary") != "Interface 4 created" {
				t.Fatalf("created_on/summary = %v / %v", d.Get("created_on"), d.Get("summary"))
			}
			if got := d.Get("config_json"); got != `{"interfaces":{"wireguard":{"wg0":{"port":"51820","private-key":"********"}}}}` {
				t.Fatalf("config_json = %s", got)
			}
			if got := d.Get("changes_json"); got != tc.wantChanges {
				t.Fatalf("changes_json = %s\nwant           %s", got, tc.wantChanges)
			}
			if d.Id() != "cloud-router-7-config-version-5" {
				t.Fatalf("id = %q", d.Id())
			}
		})
	}
}

// Secrets in a config version never reach state.
func TestCloudRoutingRouterConfigVersionKeepsSecretsOutOfState(t *testing.T) {
	secrets := []string{"svcTokenValue1", "exampleRootSecret2", "otherRootKey3", "bgpPlainPw42", "dhcpS3cretKey",
		"wpaPassPhrase77", "0123456789abcdef0123456789abcdef", "424242", "vpnSubtreeSecret", "ospfMd5Auth", "peerRemoteId5", "ovpnPrivData", "tacacsSecret1", "natPskOnly3"}
	config := `{
		"service":{"example-service":{"token":"svcTokenValue1"},
			"ntp":{"server":{"time.example.net":{}}},
			"dhcp-server":{"shared-network-name":{"lan":{"subnet":{"10.9.0.0/24":{"range":{"r":{"start":"10.9.0.10"}}}}}}},
			"dns":{"forwarding":{"listen-address":"10.9.0.1"}}},
		"example-root":{"credential":{"secret":"exampleRootSecret2"}},
		"other-root":{"store":{"key":"otherRootKey3"}},
		"interfaces":{"dummy":{"dum1":{"address":"10.9.0.1/24"}},"wireguard":{"wg0":{"port":"51820","private-key":"********"}},
			"wireless":{"wlan0":{"security":{"wpa":{"passphrase":"wpaPassPhrase77"}}}},
			"macsec":{"macsec0":{"security":{"mka":{"cak":"0123456789abcdef0123456789abcdef"}}}},
			"tunnel":{"tun0":{"parameters":{"ip":{"key":"424242"}}}},
			"openvpn":{"vtun0":{"tls":{"private":"ovpnPrivData"}}}},
		"protocols":{"bgp":{"system-as":"65001","neighbor":{"192.0.2.1":{"password":"bgpPlainPw42","remote-as":"65002"}}},
			"tacacs":{"server":{"s1":{"secret":"tacacsSecret1"}}}},
		"nat":{"psk":"natPskOnly3"},
		"vpn":{"ipsec":{"ike-group":{"ike":{"key-exchange":"ikev2"}},"authentication":{"psk":{"peer1":{"id":["198.51.100.7"]}}}}},
		"unknown-root":{"x":"y"}}`
	diff := `[
		{"op":"set","path":["service","example-service","token"],"value":"svcTokenValue1"},
		{"op":"set","path":["example-root","credential","secret"],"value":"exampleRootSecret2"},
		{"op":"set","path":["other-root","store","key"],"value":"otherRootKey3"},
		{"op":"set","path":["service"],"value":{"example-service":{"token":"svcTokenValue1"}}},
		{"op":"set","path":["protocols","bgp","neighbor","192.0.2.1","password"],"value":"bgpPlainPw42"},
		{"op":"set","path":["protocols","bgp","neighbor","192.0.2.1"],"value":{"password":"bgpPlainPw42","remote-as":"65002"}},
		{"op":"set","path":["service","dhcp-server","shared-network-name","lan","authoritative"],"value":{}},
		{"op":"set","path":["service","dhcp-server","failover","shared-key"],"value":"dhcpS3cretKey"},
		{"op":"set","path":["interfaces","dummy","dum1","address"],"value":["10.9.0.1/24"]},
		{"op":"delete","path":["interfaces","dummy","dum2"],"value":null},
		{"op":"set","path":["vpn"],"value":{"ipsec":{"site-to-site":{"peer":{"p1":{"authentication":{"mode":"pre-shared-secret","pre-shared-secret":"vpnSubtreeSecret","remote-id":"peerRemoteId5"},"remote-address":"203.0.113.9"}}}}}},
		{"op":"set","path":["protocols","ospf","area","0","network"],"value":{"authentication":{"md5":{"key-id":{"1":{"md5-key":"ospfMd5Auth"}}}}}}]`
	clients := fakeConfigVersionServer(t, map[string]string{
		"/cloud-routing/routers/7/config-versions/5":      `{"code":200,"data":{"version":5,"createdOn":"2026-11-13T10:00:00.000Z","summary":"Router 7 updated","config":` + config + `}}`,
		"/cloud-routing/routers/7/config-versions/5/diff": `{"code":200,"data":` + diff + `}`,
	}, new([]string))
	d := schema.TestResourceDataRaw(t, dataSourceCloudRoutingRouterConfigVersion().Schema, map[string]interface{}{"router_id": 7, "version": 5})
	if diags := dataSourceCloudRoutingRouterConfigVersionRead(context.Background(), d, clients); diags.HasError() {
		t.Fatalf("read: %v", diags)
	}
	state, err := json.Marshal(d.State())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(state), "198.51.100.7") {
		t.Errorf("state contains the value under psk")
	}
	for _, kept := range []string{"65001", "10.9.0.1/24", "time.example.net", "remote-as"} {
		if !strings.Contains(string(state), kept) {
			t.Fatalf("state lacks %q:\n%s", kept, state)
		}
	}
	for _, secret := range secrets {
		if strings.Contains(string(state), secret) {
			t.Errorf("state contains secret %q:\n%s", secret, state)
		}
	}

	wantConfig := `{"interfaces":{"dummy":{"dum1":{"address":"10.9.0.1/24"}},"macsec":{"macsec0":{"security":{"mka":{"cak":"********"}}}},` +
		`"openvpn":{"vtun0":{"tls":{"private":"********"}}},"tunnel":{"tun0":{"parameters":{"ip":{"key":"********"}}}},` +
		`"wireguard":{"wg0":{"port":"51820","private-key":"********"}},"wireless":{"wlan0":{"security":{"wpa":{"passphrase":"********"}}}}},` +
		`"nat":{"psk":"********"},` +
		`"protocols":{"bgp":{"neighbor":{"192.0.2.1":{"password":"********","remote-as":"65002"}},"system-as":"65001"},"tacacs":{"server":{"s1":{"secret":"********"}}}},` +
		`"service":{"dhcp-server":{"shared-network-name":{"lan":{"subnet":{"10.9.0.0/24":{"range":{"r":{"start":"10.9.0.10"}}}}}}},"ntp":{"server":{"time.example.net":{}}}},` +
		`"vpn":{"ipsec":{"authentication":{"psk":{"peer1":{"id":["********"]}}},"ike-group":{"ike":{"key-exchange":"********"}}}}}`
	if got := d.Get("config_json"); got != wantConfig {
		t.Errorf("config_json = %s\nwant          %s", got, wantConfig)
	}
	wantChanges := `[{"op":"set","path":["protocols","bgp","neighbor","192.0.2.1","password"],"value":"********"},` +
		`{"op":"set","path":["protocols","bgp","neighbor","192.0.2.1"],"value":{"password":"********","remote-as":"65002"}},` +
		`{"op":"set","path":["service","dhcp-server","shared-network-name","lan","authoritative"],"value":{}},` +
		`{"op":"set","path":["service","dhcp-server","failover","shared-key"],"value":"********"},` +
		`{"op":"set","path":["interfaces","dummy","dum1","address"],"value":["10.9.0.1/24"]},` +
		`{"op":"delete","path":["interfaces","dummy","dum2"],"value":null},` +
		`{"op":"set","path":["vpn"],"value":{"ipsec":{"site-to-site":{"peer":{"p1":{"authentication":{"mode":"********","pre-shared-secret":"********","remote-id":"********"},"remote-address":"203.0.113.9"}}}}}},` +
		`{"op":"set","path":["protocols","ospf","area","0","network"],"value":{"authentication":{"md5":{"key-id":{"1":{"md5-key":"********"}}}}}}]`
	if got := d.Get("changes_json"); got != wantChanges {
		t.Errorf("changes_json = %s\nwant           %s", got, wantChanges)
	}
}
