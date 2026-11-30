package netactuate

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

const linkDeleteImpactBody = `{"code":200,"data":{
	"dependents":{
		"bgpNeighbors":[{"id":41,"address":"169.254.10.2","name":"aws-a","label":"BGP neighbor 169.254.10.2"},
			{"id":null,"address":"169.254.10.6","name":null,"label":"BGP neighbor 169.254.10.6"}],
		"staticRoutes":[{"id":"12","network":"10.20.0.0/16","label":"Static route 10.20.0.0/16"}],
		"natRules":[{"id":31,"kind":"snat","label":"Source NAT rule 31"}]},
	"blockedBy":["Configuration protocols ospf interface tun3"]}}`

var routerDeleteImpactCases = []routerConfigCase{
	{
		name:     "netactuate_cloud_routing_router_vrf_link_delete_impact",
		resource: dataSourceCloudRoutingRouterVRFLinkDeleteImpact,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3, "tunnel_id": 8},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/tunnels/8/delete-impact",
		body:     linkDeleteImpactBody,
		id:       "cloud-router-7-vrf-3-tunnel-8-delete-impact",
		kept:     []string{"10.20.0.0/16"},
		check: func(t *testing.T, d *schema.ResourceData) {
			neighbors := d.Get("bgp_neighbors").([]interface{})
			if len(neighbors) != 2 {
				t.Fatalf("bgp_neighbors = %v, want 2", neighbors)
			}
			checkFields(t, "neighbor", neighbors[0].(map[string]interface{}), map[string]interface{}{
				"id": "41", "address": "169.254.10.2", "name": "aws-a", "label": "BGP neighbor 169.254.10.2",
			})
			checkFields(t, "neighbor", neighbors[1].(map[string]interface{}), map[string]interface{}{
				"id": "", "address": "169.254.10.6", "name": "", "label": "BGP neighbor 169.254.10.6",
			})
			checkFields(t, "route", firstItem(t, d, "static_routes", 1), map[string]interface{}{
				"id": "12", "network": "10.20.0.0/16", "label": "Static route 10.20.0.0/16",
			})
			checkFields(t, "nat rule", firstItem(t, d, "nat_rules", 1), map[string]interface{}{
				"id": "31", "kind": "snat", "label": "Source NAT rule 31",
			})
			blocked := d.Get("blocked_by").([]interface{})
			if len(blocked) != 1 || blocked[0] != "Configuration protocols ospf interface tun3" {
				t.Errorf("blocked_by = %v", blocked)
			}
			if d.Get("deletable").(bool) {
				t.Error("deletable = true with dependents")
			}
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_link_delete_impact",
		resource: dataSourceCloudRoutingRouterVRFLinkDeleteImpact,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3, "ipsec_peer_id": 5},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/ipSec/peers/5/delete-impact",
		body:     `{"code":200,"data":{"dependents":{"bgpNeighbors":[],"staticRoutes":[],"natRules":[]},"blockedBy":[]}}`,
		id:       "cloud-router-7-vrf-3-ipsec-peer-5-delete-impact",
		check: func(t *testing.T, d *schema.ResourceData) {
			for _, k := range []string{"bgp_neighbors", "static_routes", "nat_rules", "blocked_by"} {
				if n := len(d.Get(k).([]interface{})); n != 0 {
					t.Errorf("%s has %d items, want 0", k, n)
				}
			}
			if !d.Get("deletable").(bool) {
				t.Error("deletable = false with nothing listed")
			}
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_link_delete_impact",
		resource: dataSourceCloudRoutingRouterVRFLinkDeleteImpact,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3, "interface_id": 4},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/interfaces/4/delete-impact",
		body:     `{"code":200,"data":{"dependents":{"bgpNeighbors":[],"staticRoutes":[],"natRules":[]},"blockedBy":["Configuration service dhcp-server"]}}`,
		id:       "cloud-router-7-vrf-3-interface-4-delete-impact",
		kept:     []string{"Configuration service dhcp-server"},
		check: func(t *testing.T, d *schema.ResourceData) {
			if d.Get("deletable").(bool) {
				t.Error("deletable = true while blocked")
			}
		},
	},
	{
		name:     "netactuate_cloud_routing_router_delete_impact",
		resource: dataSourceCloudRoutingRouterDeleteImpact,
		raw:      map[string]interface{}{"router_id": 7},
		request:  "GET /cloud-routing/routers/7/delete-impact",
		body: `{"code":200,"data":{"remoteHalves":[{"routerId":9,"name":"edge-b","label":"Cloud Router edge-b","objects":[
			{"kind":"tunnel","id":8,"name":"to-a","label":"Tunnel to-a"},
			{"kind":"bgp-neighbor","id":41,"name":"169.254.10.2","label":"BGP neighbor 169.254.10.2"},
			{"kind":"static-route","id":12,"name":"10.20.0.0/16","label":"Static route 10.20.0.0/16"},
			{"kind":"wireguard-peer","id":null,"name":null,"label":"WireGuard peer null"}]},
			{"routerId":11,"name":null,"label":"Cloud Router 11","objects":[{"kind":"ipsec","id":3,"name":null,"label":"IPsec peer 3"}]}]}}`,
		id:   "cloud-router-7-delete-impact",
		kept: []string{"edge-b"},
		check: func(t *testing.T, d *schema.ResourceData) {
			halves := d.Get("remote_halves").([]interface{})
			if len(halves) != 2 {
				t.Fatalf("remote_halves = %v, want 2", halves)
			}
			first := halves[0].(map[string]interface{})
			checkFields(t, "half", first, map[string]interface{}{"router_id": 9, "name": "edge-b", "label": "Cloud Router edge-b"})
			objects := first["objects"].([]interface{})
			if len(objects) != 4 {
				t.Fatalf("objects = %v, want 4", objects)
			}
			checkFields(t, "object", objects[0].(map[string]interface{}), map[string]interface{}{"kind": "tunnel", "id": "8", "name": "to-a", "label": "Tunnel to-a"})
			checkFields(t, "object", objects[1].(map[string]interface{}), map[string]interface{}{"kind": "bgp-neighbor", "id": "41", "name": "169.254.10.2"})
			checkFields(t, "object", objects[3].(map[string]interface{}), map[string]interface{}{"kind": "wireguard-peer", "id": "", "name": ""})
			checkFields(t, "half", halves[1].(map[string]interface{}), map[string]interface{}{"router_id": 11, "name": "", "label": "Cloud Router 11"})
		},
	},
	{
		name:     "netactuate_cloud_routing_router_delete_impact",
		resource: dataSourceCloudRoutingRouterDeleteImpact,
		raw:      map[string]interface{}{"router_id": 7},
		request:  "GET /cloud-routing/routers/7/delete-impact",
		body:     `{"code":200,"data":{"remoteHalves":[]}}`,
		id:       "cloud-router-7-delete-impact",
		check: func(t *testing.T, d *schema.ResourceData) {
			if n := len(d.Get("remote_halves").([]interface{})); n != 0 {
				t.Errorf("remote_halves has %d items, want 0", n)
			}
		},
	},
}

func TestCloudRoutingRouterDeleteImpactDataSourcesRead(t *testing.T) {
	for _, tc := range routerDeleteImpactCases {
		t.Run(tc.id, func(t *testing.T) {
			if Provider().DataSourcesMap[tc.name] == nil {
				t.Fatalf("%s is not registered", tc.name)
			}
			d, diags, requests := readRouterConfigDataSource(t, tc.resource(), tc.raw, http.StatusOK, tc.body)
			if diags.HasError() {
				t.Fatalf("read: %v", diags)
			}
			if len(requests) != 1 || requests[0] != tc.request {
				t.Fatalf("requests = %v, want [%s]", requests, tc.request)
			}
			if d.Id() != tc.id {
				t.Errorf("id = %q, want %q", d.Id(), tc.id)
			}
			tc.check(t, d)
			state := routerConfigState(t, d)
			for _, kept := range tc.kept {
				if !strings.Contains(state, kept) {
					t.Fatalf("state lacks %q:\n%s", kept, state)
				}
			}
		})
	}
}

// API errors fail the read.
func TestCloudRoutingRouterDeleteImpactDataSourcesReturnErrors(t *testing.T) {
	responses := []struct {
		name   string
		status int
		body   string
	}{
		{"not found", http.StatusNotFound, `{"code":404,"message":"Not found."}`},
		{"server error", http.StatusInternalServerError, `{"code":500,"message":"Internal error."}`},
		{"unavailable", http.StatusServiceUnavailable, `{"code":503,"message":"Your other cloud routers could not be read right now. Please retry."}`},
	}
	for _, tc := range routerDeleteImpactCases {
		for _, resp := range responses {
			t.Run(tc.id+"/"+resp.name, func(t *testing.T) {
				d, diags, requests := readRouterConfigDataSource(t, tc.resource(), tc.raw, resp.status, resp.body)
				if !diags.HasError() {
					t.Fatalf("read succeeded on %d, want an error; state %v", resp.status, d.State())
				}
				if d.Id() != "" {
					t.Errorf("id = %q after an error, want empty", d.Id())
				}
				if len(requests) != 1 || requests[0] != tc.request {
					t.Errorf("requests = %v, want [%s]", requests, tc.request)
				}
			})
		}
	}
}

func TestCloudRoutingRouterVRFLinkDeleteImpactExactlyOneLink(t *testing.T) {
	r := dataSourceCloudRoutingRouterVRFLinkDeleteImpact()
	for _, tc := range []struct {
		name string
		raw  map[string]interface{}
		ok   bool
	}{
		{"none", map[string]interface{}{"router_id": 7, "vrf_id": 3}, false},
		{"tunnel", map[string]interface{}{"router_id": 7, "vrf_id": 3, "tunnel_id": 8}, true},
		{"ipsec peer", map[string]interface{}{"router_id": 7, "vrf_id": 3, "ipsec_peer_id": 5}, true},
		{"interface", map[string]interface{}{"router_id": 7, "vrf_id": 3, "interface_id": 4}, true},
		{"tunnel and interface", map[string]interface{}{"router_id": 7, "vrf_id": 3, "tunnel_id": 8, "interface_id": 4}, false},
		{"all three", map[string]interface{}{"router_id": 7, "vrf_id": 3, "tunnel_id": 8, "ipsec_peer_id": 5, "interface_id": 4}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diags := r.Validate(terraform.NewResourceConfigRaw(tc.raw))
			if diags.HasError() == tc.ok {
				t.Errorf("validate = %v, want ok %v", diags, tc.ok)
			}
		})
	}
}

func TestCloudRoutingRouterImpactAndShowDataSourcesHaveNoSecretFields(t *testing.T) {
	forbidden := []string{"psk", "secret", "private_key", "pre_shared_key", "preshared", "authentication", "password", "md5", "key"}
	var walk func(path string, m map[string]*schema.Schema)
	walk = func(path string, m map[string]*schema.Schema) {
		for name, s := range m {
			for _, f := range forbidden {
				if strings.Contains(name, f) {
					t.Errorf("%s.%s looks like a secret field", path, name)
				}
			}
			if s.Sensitive {
				t.Errorf("%s.%s is Sensitive", path, name)
			}
			if r, ok := s.Elem.(*schema.Resource); ok {
				walk(path+"."+name, r.Schema)
			}
		}
	}
	walk("link_delete_impact", dataSourceCloudRoutingRouterVRFLinkDeleteImpact().Schema)
	walk("router_delete_impact", dataSourceCloudRoutingRouterDeleteImpact().Schema)
	walk("vrf_show", dataSourceCloudRoutingRouterVRFShow().Schema)
}
