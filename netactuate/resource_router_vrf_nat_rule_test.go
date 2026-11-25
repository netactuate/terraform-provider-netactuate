package netactuate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

type natRuleKind struct {
	name     string
	resource func() *schema.Resource
	path     string
	idKey    string
	create   func(context.Context, *schema.ResourceData, interface{}) diag.Diagnostics
	read     func(context.Context, *schema.ResourceData, interface{}) diag.Diagnostics
	importer func(context.Context, *schema.ResourceData, interface{}) ([]*schema.ResourceData, error)
}

var natRuleKinds = []natRuleKind{
	{
		name: "snat", resource: resourceRouterVRFSNATRule, path: "snat-rules", idKey: "snatRuleId",
		create:   resourceRouterVRFSNATRuleCreate,
		read:     resourceRouterVRFSNATRuleRead,
		importer: resourceRouterVRFSNATRuleImport,
	},
	{
		name: "dnat", resource: resourceRouterVRFDNATRule, path: "dnat-rules", idKey: "dnatRuleId",
		create:   resourceRouterVRFDNATRuleCreate,
		read:     resourceRouterVRFDNATRuleRead,
		importer: resourceRouterVRFDNATRuleImport,
	},
}

func fakeNATServer(t *testing.T, routerID int, kind natRuleKind, list string, posted chan<- []byte) *httptest.Server {
	path := fmt.Sprintf("/cloud-routing/routers/%d/config/vrfs/7/%s", routerID, kind.path)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			w.Write([]byte(`{"code":200,"data":` + list + `}`))
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			posted <- body
			w.Write([]byte(`{"code":200,"data":{"` + kind.idKey + `":3}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func natRuleConfig(routerID int, extra map[string]interface{}) map[string]interface{} {
	raw := map[string]interface{}{
		"router_id":           routerID,
		"vrf_id":              7,
		"ip_version":          4,
		"protocol":            "TCP",
		"match_network":       "10.0.0.0/24",
		"translation_network": "192.0.2.1/32",
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

// Create sends only the configured match target.
func TestRouterNATCreateSendsOneMatchTarget(t *testing.T) {
	routerID := 996401
	for _, kind := range natRuleKinds {
		for _, c := range []struct {
			config map[string]interface{}
			want   string
		}{
			{map[string]interface{}{"match_interface_id": 12}, `{"interfaceId":12,"network":"10.0.0.0/24"}`},
			{map[string]interface{}{"match_tunnel_id": 4, "protocol": "ALL"}, `{"tunnelId":4,"network":"10.0.0.0/24"}`},
			{map[string]interface{}{"match_ipsec_peer_id": 9}, `{"ipSecPeerId":9,"network":"10.0.0.0/24"}`},
			{map[string]interface{}{"match_public_interface": true, "match_port_start": 80, "translation_port_start": 8080, "translation_port_end": 8081}, `{"isPublicInterface":true,"network":"10.0.0.0/24","port":{"start":80}}`},
		} {
			posted := make(chan []byte, 1)
			srv := fakeNATServer(t, routerID, kind, `[]`, posted)
			clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}
			d := schema.TestResourceDataRaw(t, kind.resource().Schema, natRuleConfig(routerID, c.config))

			go kind.create(context.Background(), d, clients)

			var body struct {
				Match       json.RawMessage `json:"match"`
				Translation json.RawMessage `json:"translation"`
			}
			if err := json.Unmarshal(waitForPost(t, posted), &body); err != nil {
				t.Fatal(err)
			}
			if string(body.Match) != c.want {
				t.Errorf("%s: match = %s\nwant      %s", kind.name, body.Match, c.want)
			}
			if c.config["translation_port_start"] == nil && strings.Contains(string(body.Translation), "port") {
				t.Errorf("%s: translation = %s, want no port", kind.name, body.Translation)
			}
			routerID++
		}
	}
}

const natRuleListAPI = `[
{"%[1]s":1,"ipVersion":4,"protocol":"TCP","name":null,"description":"if","match":{"interfaceId":12,"tunnelId":null,"ipSecPeerId":null,"isPublicInterface":false,"network":"10.0.0.0/24","port":null},"translation":{"network":"192.0.2.1/32","port":null}},
{"%[1]s":2,"ipVersion":4,"protocol":"ALL","name":null,"description":"tun","match":{"interfaceId":null,"tunnelId":4,"ipSecPeerId":null,"isPublicInterface":false,"network":"10.0.0.0/24","port":null},"translation":{"network":"192.0.2.1/32","port":null}},
{"%[1]s":3,"ipVersion":4,"protocol":"UDP","name":null,"description":"peer","match":{"interfaceId":null,"tunnelId":null,"ipSecPeerId":9,"isPublicInterface":false,"network":"10.0.0.0/24","port":null},"translation":{"network":"192.0.2.1/32","port":null}},
{"%[1]s":4,"ipVersion":4,"protocol":"ICMP","name":null,"description":"pub","match":{"interfaceId":null,"tunnelId":null,"ipSecPeerId":null,"isPublicInterface":true,"network":"10.0.0.0/24","port":null},"translation":{"network":"192.0.2.1/32","port":null}}
]`

func TestRouterNATImportReadsEachMatchTarget(t *testing.T) {
	for _, kind := range natRuleKinds {
		srv := fakeNATServer(t, 996420, kind, fmt.Sprintf(natRuleListAPI, kind.idKey), nil)
		clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}
		for ruleID, want := range map[int]map[string]interface{}{
			1: {"match_interface_id": 12, "match_tunnel_id": 0, "match_ipsec_peer_id": 0, "match_public_interface": false, "protocol": "TCP"},
			2: {"match_interface_id": 0, "match_tunnel_id": 4, "match_ipsec_peer_id": 0, "match_public_interface": false, "protocol": "ALL"},
			3: {"match_interface_id": 0, "match_tunnel_id": 0, "match_ipsec_peer_id": 9, "match_public_interface": false, "protocol": "UDP"},
			4: {"match_interface_id": 0, "match_tunnel_id": 0, "match_ipsec_peer_id": 0, "match_public_interface": true, "protocol": "ICMP"},
		} {
			d := kind.resource().Data(nil)
			d.SetId(fmt.Sprintf("996420/7/%d", ruleID))
			if _, err := kind.importer(context.Background(), d, clients); err != nil {
				t.Fatal(err)
			}
			if diags := kind.read(context.Background(), d, clients); diags.HasError() {
				t.Fatal(diags)
			}
			if d.Id() == "" {
				t.Fatalf("%s rule %d: removed from state", kind.name, ruleID)
			}
			for key, v := range want {
				if got := d.Get(key); got != v {
					t.Errorf("%s rule %d: %s = %v, want %v", kind.name, ruleID, key, got, v)
				}
			}
			if got := d.Get("match_network"); got != "10.0.0.0/24" {
				t.Errorf("%s rule %d: match_network = %v", kind.name, ruleID, got)
			}
		}
	}
}

func natRuleState(kind natRuleKind, extra map[string]string) map[string]string {
	attrs := map[string]string{
		"id":                   "110/7/3",
		"router_id":            "110",
		"vrf_id":               "7",
		kind.name + "_rule_id": "3",
		"ip_version":           "4",
		"ip_version_computed":  "4",
		"protocol":             "TCP",
		"description":          "",
		"match_interface_id":   "12",
		"match_network":        "10.0.0.0/24",
		"translation_network":  "192.0.2.1/32",
	}
	for k, v := range extra {
		attrs[k] = v
	}
	return attrs
}

func TestRouterNATExistingStatePlansEmpty(t *testing.T) {
	for _, kind := range natRuleKinds {
		for _, c := range []struct {
			name   string
			state  map[string]string
			config map[string]interface{}
		}{
			{"v0.4.11 interface rule", natRuleState(kind, nil), map[string]interface{}{"match_interface_id": 12}},
			{"interface rule after Read", natRuleState(kind, map[string]string{"match_tunnel_id": "0", "match_ipsec_peer_id": "0", "match_public_interface": "false"}), map[string]interface{}{"match_interface_id": 12}},
			{"imported tunnel rule", natRuleState(kind, map[string]string{"match_interface_id": "0", "match_tunnel_id": "4", "match_ipsec_peer_id": "0", "match_public_interface": "false", "protocol": "ALL"}), map[string]interface{}{"match_tunnel_id": 4, "protocol": "ALL"}},
			{"imported public rule", natRuleState(kind, map[string]string{"match_interface_id": "0", "match_tunnel_id": "0", "match_ipsec_peer_id": "0", "match_public_interface": "true"}), map[string]interface{}{"match_public_interface": true}},
		} {
			diff, _ := rawDiffAndData(t, kind.resource(), c.state, natRuleConfig(110, c.config))
			if diff != nil && (diff.RequiresNew() || len(diff.Attributes) > 0) {
				t.Errorf("%s %s: expected an empty diff, got RequiresNew=%v attrs=%v", kind.name, c.name, diff.RequiresNew(), diff.Attributes)
			}
		}
	}
}

func TestRouterNATValidation(t *testing.T) {
	for _, kind := range natRuleKinds {
		r := kind.resource()
		for _, c := range []struct {
			name   string
			config map[string]interface{}
			ok     bool
		}{
			{"interface", map[string]interface{}{"match_interface_id": 12}, true},
			{"public", map[string]interface{}{"match_public_interface": true, "protocol": "ALL"}, true},
			{"no target", nil, false},
			{"two targets", map[string]interface{}{"match_interface_id": 12, "match_tunnel_id": 4}, false},
			{"public false", map[string]interface{}{"match_public_interface": false}, false},
			{"ipv6", map[string]interface{}{"match_interface_id": 12, "ip_version": 6}, false},
			{"unknown protocol", map[string]interface{}{"match_interface_id": 12, "protocol": "GRE"}, false},
		} {
			diags := r.Validate(terraform.NewResourceConfigRaw(natRuleConfig(110, c.config)))
			if diags.HasError() == c.ok {
				t.Errorf("%s %s: errors = %v, want ok=%v", kind.name, c.name, diags, c.ok)
			}
		}

		for _, protocol := range []string{"ICMP", "ALL"} {
			_, err := r.Diff(context.Background(), &terraform.InstanceState{}, terraform.NewResourceConfigRaw(natRuleConfig(110, map[string]interface{}{
				"match_interface_id": 12, "protocol": protocol, "match_port_start": 80,
			})), &ProviderClients{})
			if err == nil || !strings.Contains(err.Error(), "cannot be set when protocol is "+protocol) {
				t.Errorf("%s %s with a port: err = %v", kind.name, protocol, err)
			}
		}
	}
}
