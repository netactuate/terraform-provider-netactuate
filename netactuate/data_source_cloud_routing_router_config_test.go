package netactuate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/netactuate/gona/gona"
)

// routerConfigFake answers every request with one status and body and records each request.
type routerConfigFake struct {
	requests []string
}

func (f *routerConfigFake) clients(t *testing.T, status int, body string) *ProviderClients {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		q.Del("key")
		req := r.Method + " " + r.URL.Path
		if len(q) > 0 {
			req += "?" + q.Encode()
		}
		f.requests = append(f.requests, req)
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &ProviderClients{V3: gona.NewV3Client("k", srv.URL)}
}

func readRouterConfigDataSource(t *testing.T, r *schema.Resource, raw map[string]interface{}, status int, body string) (*schema.ResourceData, diag.Diagnostics, []string) {
	t.Helper()
	fake := &routerConfigFake{}
	clients := fake.clients(t, status, body)
	d := schema.TestResourceDataRaw(t, r.Schema, raw)
	diags := r.ReadContext(context.Background(), d, clients)
	return d, diags, fake.requests
}

func routerConfigState(t *testing.T, d *schema.ResourceData) string {
	t.Helper()
	state, err := json.Marshal(d.State())
	if err != nil {
		t.Fatal(err)
	}
	return string(state)
}

func firstItem(t *testing.T, d *schema.ResourceData, key string, n int) map[string]interface{} {
	t.Helper()
	items := d.Get(key).([]interface{})
	if len(items) != n {
		t.Fatalf("%s = %v, want %d items", key, items, n)
	}
	return items[0].(map[string]interface{})
}

func checkNoNATRuleFields(t *testing.T, item map[string]interface{}) {
	t.Helper()
	for _, k := range []string{"name", "priority_location", "priority_after_snat_rule_id", "priority_after_dnat_rule_id"} {
		if _, ok := item[k]; ok {
			t.Errorf("NAT rule exposes %s", k)
		}
	}
}

func checkFields(t *testing.T, label string, got, want map[string]interface{}) {
	t.Helper()
	for k, v := range want {
		if !reflect.DeepEqual(got[k], v) {
			t.Errorf("%s %s = %#v, want %#v", label, k, got[k], v)
		}
	}
}

type routerConfigCase struct {
	name     string
	resource func() *schema.Resource
	raw      map[string]interface{}
	request  string
	body     string
	id       string
	secrets  []string
	kept     []string
	check    func(t *testing.T, d *schema.ResourceData)
}

var routerConfigCases = []routerConfigCase{
	{
		name:     "netactuate_cloud_routing_router_vrf_ipsec_peers",
		resource: dataSourceCloudRoutingRouterVRFIPSecPeers,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/ipSec/peers",
		body: `{"code":200,"data":[{"ipSecPeerId":5,"name":"aws","description":null,"remoteId":"203.0.113.9","pskSecret":"ipsecPskPlain1",
			"doInitiateConnection":false,"peerAddress":"203.0.113.9","localId":"198.51.100.7","overlayNetwork":{"ipv4":"169.254.10.1/30","ipv6":null}}]}`,
		id:      "cloud-router-7-vrf-3-ipsec-peers",
		secrets: []string{"ipsecPskPlain1", "psk"},
		kept:    []string{"169.254.10.1/30"},
		check: func(t *testing.T, d *schema.ResourceData) {
			checkFields(t, "peer", firstItem(t, d, "ipsec_peers", 1), map[string]interface{}{
				"ipsec_peer_id": 5, "name": "aws", "description": "", "remote_id": "203.0.113.9", "local_id": "198.51.100.7",
				"do_initiate_connection": false, "peer_address": "203.0.113.9", "overlay_ipv4": "169.254.10.1/30", "overlay_ipv6": "",
			})
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_static_routes",
		resource: dataSourceCloudRoutingRouterVRFStaticRoutes,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/static-routes",
		body: `{"code":200,"data":[{"staticRouteId":11,"network":"10.20.0.0/16","via":{"nextHop":"10.0.0.1"},"description":"lan","distance":20,"name":null},
			{"staticRouteId":12,"network":"10.30.0.0/16","via":{"interface":{"ipSecPeerId":5,"description":null,"name":"aws"}},"distance":null,"name":null,"description":null},
			{"staticRouteId":13,"network":"10.40.0.0/16","via":{"tunnel":{"tunnelId":8,"description":null,"name":"gre1"}},"distance":null,"name":null,"description":null},
			{"staticRouteId":14,"network":"10.50.0.0/16","via":{"interface":{"interfaceId":4,"description":null,"name":"wg-a"}},"distance":null,"name":null,"description":null}]}`,
		id: "cloud-router-7-vrf-3-static-routes",
		check: func(t *testing.T, d *schema.ResourceData) {
			checkFields(t, "route 11", firstItem(t, d, "static_routes", 4), map[string]interface{}{
				"route_id": 11, "network": "10.20.0.0/16", "description": "lan", "distance": 20, "next_hop": "10.0.0.1",
				"interface_id": 0, "tunnel_id": 0, "ipsec_peer_id": 0,
			})
			routes := d.Get("static_routes").([]interface{})
			checkFields(t, "route 12", routes[1].(map[string]interface{}), map[string]interface{}{
				"route_id": 12, "distance": 0, "next_hop": "", "description": "", "interface_id": 0, "tunnel_id": 0, "ipsec_peer_id": 5,
			})
			checkFields(t, "route 13", routes[2].(map[string]interface{}), map[string]interface{}{
				"route_id": 13, "next_hop": "", "interface_id": 0, "tunnel_id": 8, "ipsec_peer_id": 0,
			})
			checkFields(t, "route 14", routes[3].(map[string]interface{}), map[string]interface{}{
				"route_id": 14, "next_hop": "", "interface_id": 4, "tunnel_id": 0, "ipsec_peer_id": 0,
			})
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_interface_wireguard_peers",
		resource: dataSourceCloudRoutingRouterVRFInterfaceWireguardPeers,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3, "interface_id": 4},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/interfaces/4/wireguard-peers",
		body: `{"code":200,"data":[{"wireguardPeerId":9,"allowedIps":[{"network":"10.9.0.2/32"},{"network":"10.9.1.0/24"}],
			"publicKey":"peerPublicKeyAAAA=","privateKey":"wgPrivateKeyPlain=","preSharedKey":"wgPresharedPlain=",
			"remote":{"address":"2001:db8::9","port":"51820"},"name":"laptop","description":"dev","persistentKeepalive":25},
			{"wireguardPeerId":10,"allowedIps":[],"publicKey":"peer2=","privateKey":"","preSharedKey":null,"remote":null,"name":null,"description":null,"persistentKeepalive":null}]}`,
		id:      "cloud-router-7-vrf-3-interface-4-wireguard-peers",
		secrets: []string{"wgPrivateKeyPlain=", "wgPresharedPlain=", "private_key", "pre_shared_key"},
		kept:    []string{"peerPublicKeyAAAA="},
		check: func(t *testing.T, d *schema.ResourceData) {
			checkFields(t, "peer 9", firstItem(t, d, "wireguard_peers", 2), map[string]interface{}{
				"wireguard_peer_id": 9, "name": "laptop", "description": "dev", "public_key": "peerPublicKeyAAAA=",
				"remote": "[2001:db8::9]:51820", "persistent_keepalive": 25,
				"allowed_ips": []interface{}{map[string]interface{}{"network": "10.9.0.2/32"}, map[string]interface{}{"network": "10.9.1.0/24"}},
			})
			checkFields(t, "peer 10", d.Get("wireguard_peers").([]interface{})[1].(map[string]interface{}), map[string]interface{}{
				"name": "", "remote": "", "persistent_keepalive": 0, "allowed_ips": []interface{}{},
			})
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_firewall_rulesets",
		resource: dataSourceCloudRoutingRouterVRFFirewallRulesets,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/firewall/rulesets",
		body: `{"code":200,"data":[{"rulesetId":2,"name":"edge","description":null,"defaultAction":"drop","bindings":[],
			"rules":[{"number":10,"action":"accept","protocol":"tcp","destination":{"address":"10.0.0.0/24","port":"22"},"state":["established","related"],"log":true,"description":"ssh"},
			{"number":20,"action":"drop"}]}]}`,
		id: "cloud-router-7-vrf-3-firewall-rulesets",
		check: func(t *testing.T, d *schema.ResourceData) {
			ruleset := firstItem(t, d, "rulesets", 1)
			checkFields(t, "ruleset", ruleset, map[string]interface{}{"ruleset_id": 2, "name": "edge", "description": "", "default_action": "drop"})
			rules := ruleset["rule"].([]interface{})
			if len(rules) != 2 {
				t.Fatalf("rules = %v", rules)
			}
			checkFields(t, "rule 10", rules[0].(map[string]interface{}), map[string]interface{}{
				"number": 10, "action": "accept", "protocol": "tcp", "source_address": "", "source_port": "",
				"destination_address": "10.0.0.0/24", "destination_port": "22", "state": []interface{}{"established", "related"},
				"log": true, "description": "ssh",
			})
			checkFields(t, "rule 20", rules[1].(map[string]interface{}), map[string]interface{}{"number": 20, "action": "drop", "protocol": "", "log": false})
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_firewall_bindings",
		resource: dataSourceCloudRoutingRouterVRFFirewallBindings,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/firewall/bindings",
		body:     `{"code":200,"data":[{"bindingId":6,"rulesetId":2,"interfaceId":null,"tunnelId":8,"direction":"in","interfaceName":"tun8","number":1,"chain":"input"}]}`,
		id:       "cloud-router-7-vrf-3-firewall-bindings",
		check: func(t *testing.T, d *schema.ResourceData) {
			checkFields(t, "binding", firstItem(t, d, "bindings", 1), map[string]interface{}{
				"binding_id": 6, "ruleset_id": 2, "interface_id": 0, "tunnel_id": 8, "direction": "in",
				"interface_name": "tun8", "chain": "input",
			})
			if _, ok := firstItem(t, d, "bindings", 1)["number"]; ok {
				t.Errorf("bindings expose number, an internal VyOS slot")
			}
		},
	},
	{
		name:     "netactuate_cloud_routing_router_ipsec",
		resource: dataSourceCloudRoutingRouterIPSec,
		raw:      map[string]interface{}{"router_id": 7},
		request:  "GET /cloud-routing/routers/7/config/ipSec",
		body: `{"code":200,"data":{"ikeGroup":{"doAutoRenegotiation":false,"keyExchangeVersion":2,"lifetimeSeconds":28800,"dhGroupNumber":14,
			"encryption":"aes256","hash":"sha256","prf":"prfsha256","deadPeerDetection":{"action":"restart","interval":30,"timeout":120}},
			"espGroup":{"lifetimeSeconds":3600,"encryption":"aes256gcm128","hash":"sha256"}}}`,
		id: "cloud-router-7-ipsec",
		check: func(t *testing.T, d *schema.ResourceData) {
			want := map[string]interface{}{
				"configured": true, "ike_do_auto_renegotiation": false, "ike_key_exchange_version": 2, "ike_lifetime_seconds": 28800, "ike_dh_group_number": 14,
				"ike_encryption": "aes256", "ike_hash": "sha256", "ike_prf": "prfsha256", "ike_dead_peer_detection_action": "restart",
				"ike_dead_peer_detection_interval": 30, "ike_dead_peer_detection_timeout": 120,
				"esp_lifetime_seconds": 3600, "esp_encryption": "aes256gcm128", "esp_hash": "sha256",
			}
			for k, v := range want {
				if d.Get(k) != v {
					t.Errorf("%s = %v, want %v", k, d.Get(k), v)
				}
			}
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_snat_rules",
		resource: dataSourceCloudRoutingRouterVRFSNATRules,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/snat-rules",
		body: `{"code":200,"data":[{"snatRuleId":21,"ipVersion":0,"protocol":"TCP","name":"out","description":"egress",
			"match":{"isPublicInterface":true,"network":"10.0.0.0/24","port":{"start":1000,"end":2000}},
			"translation":{"network":"198.51.100.7/32","port":null},"priority":{"location":"after","afterSnatRuleId":20}}]}`,
		id: "cloud-router-7-vrf-3-snat-rules",
		check: func(t *testing.T, d *schema.ResourceData) {
			checkFields(t, "snat", firstItem(t, d, "snat_rules", 1), map[string]interface{}{
				"snat_rule_id": 21, "ip_version": 4, "protocol": "TCP", "description": "egress",
				"match_interface_id": 0, "match_tunnel_id": 0, "match_ipsec_peer_id": 0, "match_public_interface": true,
				"match_network": "10.0.0.0/24", "match_port_start": 1000, "match_port_end": 2000,
				"translation_network": "198.51.100.7/32", "translation_port_start": 0, "translation_port_end": 0,
			})
			checkNoNATRuleFields(t, firstItem(t, d, "snat_rules", 1))
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_dnat_rules",
		resource: dataSourceCloudRoutingRouterVRFDNATRules,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/dnat-rules",
		body: `{"code":200,"data":[{"dnatRuleId":31,"ipVersion":6,"protocol":"UDP","name":"in","description":"",
			"match":{"interfaceId":4,"network":"2001:db8::1/128","port":{"start":53,"end":53}},
			"translation":{"network":"2001:db8:1::5/128","port":{"start":5353,"end":5353}},"priority":null}]}`,
		id: "cloud-router-7-vrf-3-dnat-rules",
		check: func(t *testing.T, d *schema.ResourceData) {
			checkFields(t, "dnat", firstItem(t, d, "dnat_rules", 1), map[string]interface{}{
				"dnat_rule_id": 31, "ip_version": 6, "protocol": "UDP", "match_interface_id": 4,
				"match_public_interface": false, "match_network": "2001:db8::1/128", "match_port_start": 53, "match_port_end": 53,
				"translation_network": "2001:db8:1::5/128", "translation_port_start": 5353, "translation_port_end": 5353,
			})
			checkNoNATRuleFields(t, firstItem(t, d, "dnat_rules", 1))
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_vrrp_groups",
		resource: dataSourceCloudRoutingRouterVRFVRRPGroups,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/vrrp-groups",
		body: `{"code":200,"data":[{"vrrpGroupId":3,"name":null,"interfaceId":4,"vrid":51,"priority":150,"virtualAddresses":["10.0.0.254/24"],
			"preempt":true,"advertiseIntervalSeconds":1,"authentication":"vrrpAuthPlain"}]}`,
		id:      "cloud-router-7-vrf-3-vrrp-groups",
		secrets: []string{"vrrpAuthPlain", "authentication"},
		kept:    []string{"10.0.0.254/24"},
		check: func(t *testing.T, d *schema.ResourceData) {
			checkFields(t, "group", firstItem(t, d, "vrrp_groups", 1), map[string]interface{}{
				"vrrp_group_id": 3, "name": "", "interface_id": 4, "vrid": 51, "priority": 150,
				"virtual_addresses": []interface{}{"10.0.0.254/24"}, "preempt": true, "advertise_interval_seconds": 1,
			})
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_vlan_attachments",
		resource: dataSourceCloudRoutingRouterVRFVLANAttachments,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/attachments",
		body: `{"code":200,"data":[{"attachmentId":14,"cloudRouter_id":7,"vrfId":3,"kind":"vlan","name":"lan","ipv4Cidr":"10.50.0.1/24",
			"mac":null,"attachMode":null,"interfaceId":null,"state":"failed","failureReason":"VLAN not at this location",
			"requestedOn":"2026-11-20T00:00:00.000Z","attachedOn":null,"failedOn":"2026-11-20T00:02:00.000Z","detachRequestedOn":null,
			"detachedOn":null,"deletedOn":null,"stateUpdatedOn":"2026-11-20T00:02:00.000Z"},
			{"attachmentId":15,"cloudRouter_id":7,"vrfId":3,"kind":"vlan","name":"wan","ipv4Cidr":"10.60.0.1/24",
			"mac":"aa:bb:cc:dd:ee:ff","attachMode":"live","interfaceId":12,"state":"detached","failureReason":null,
			"requestedOn":"2026-11-20T00:00:00.000Z","attachedOn":"2026-11-20T00:01:00.000Z","failedOn":null,
			"detachRequestedOn":"2026-11-21T00:00:00.000Z","detachedOn":"2026-11-21T00:01:00.000Z","deletedOn":null,"stateUpdatedOn":"2026-11-21T00:01:00.000Z"}]}`,
		id: "cloud-router-7-vrf-3-vlan-attachments",
		check: func(t *testing.T, d *schema.ResourceData) {
			checkFields(t, "attachment 14", firstItem(t, d, "vlan_attachments", 2), map[string]interface{}{
				"attachment_id": 14, "kind": "vlan", "name": "lan", "ipv4_cidr": "10.50.0.1/24", "state": "failed",
				"failure_reason": "VLAN not at this location", "mac": "", "attach_mode": "", "interface_id": 0,
				"requested_on": "2026-11-20T00:00:00.000Z", "attached_on": "", "failed_on": "2026-11-20T00:02:00.000Z",
				"detach_requested_on": "", "detached_on": "", "state_updated_on": "2026-11-20T00:02:00.000Z",
			})
			checkFields(t, "attachment 15", d.Get("vlan_attachments").([]interface{})[1].(map[string]interface{}), map[string]interface{}{
				"attachment_id": 15, "state": "detached", "mac": "aa:bb:cc:dd:ee:ff", "attach_mode": "live", "interface_id": 12,
				"requested_on": "2026-11-20T00:00:00.000Z", "attached_on": "2026-11-20T00:01:00.000Z", "failed_on": "",
				"detach_requested_on": "2026-11-21T00:00:00.000Z", "detached_on": "2026-11-21T00:01:00.000Z",
				"state_updated_on": "2026-11-21T00:01:00.000Z",
			})
		},
	},
	{
		name:     "netactuate_cloud_routing_router_prefix_lists",
		resource: dataSourceCloudRoutingRouterPrefixLists,
		raw:      map[string]interface{}{"router_id": 7},
		request:  "GET /cloud-routing/routers/7/config/prefix-lists",
		body: `{"code":200,"data":[{"prefixListId":8,"name":"customers","ipVersion":4,"description":"in",
			"rules":[{"action":"permit","prefix":"10.0.0.0/8"},{"action":"deny","prefix":"0.0.0.0/0"}]}]}`,
		id: "cloud-router-7-prefix-lists",
		check: func(t *testing.T, d *schema.ResourceData) {
			checkFields(t, "prefix list", firstItem(t, d, "prefix_lists", 1), map[string]interface{}{
				"prefix_list_id": 8, "name": "customers", "ip_version": 4, "description": "in",
				"rule": []interface{}{
					map[string]interface{}{"action": "permit", "prefix": "10.0.0.0/8"},
					map[string]interface{}{"action": "deny", "prefix": "0.0.0.0/0"},
				},
			})
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_bgp",
		resource: dataSourceCloudRoutingRouterVRFBGP,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/bgp",
		body: `{"code":200,"data":{"localAsn":"65001","bgpRouterId":"10.255.0.7","networks":[{"subnet":"10.0.0.0/24"}],
			"neighbors":[{"neighborId":1,"name":"isp","address":"192.0.2.1","asn":{"remote":65002},"md5Secret":"bgpMd5Plain"}]}}`,
		id:      "cloud-router-7-vrf-3-bgp",
		secrets: []string{"bgpMd5Plain", "192.0.2.1"},
		kept:    []string{"65001"},
		check: func(t *testing.T, d *schema.ResourceData) {
			if d.Get("local_asn") != "65001" || d.Get("bgp_router_id") != "10.255.0.7" ||
				!reflect.DeepEqual(d.Get("networks"), []interface{}{map[string]interface{}{"subnet": "10.0.0.0/24"}}) {
				t.Fatalf("state = %v", d.State())
			}
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_ospf",
		resource: dataSourceCloudRoutingRouterVRFOSPF,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/ospf",
		body: `{"code":200,"data":{"enabled":true,"ospfRouterId":"10.255.0.7","areas":[{"areaId":0,"networks":[{"network":{"cidr":"10.0.0.0/24"}},{"network":"10.1.0.0/24"}]}],
			"interfaces":[{"area":"0.0.0.0","type":"point-to-point","cost":10,"hello":10,"dead":40,"passive":false,"tunnelId":8}]}}`,
		id: "cloud-router-7-vrf-3-ospf",
		check: func(t *testing.T, d *schema.ResourceData) {
			if d.Get("enabled") != true || d.Get("ospf_router_id") != "10.255.0.7" {
				t.Fatalf("state = %v", d.State())
			}
			checkFields(t, "area", firstItem(t, d, "area", 1), map[string]interface{}{
				"area_id": "0", "networks": []interface{}{"10.0.0.0/24", "10.1.0.0/24"},
			})
			checkFields(t, "interface", firstItem(t, d, "interface", 1), map[string]interface{}{
				"interface_id": 0, "tunnel_id": 8, "area": "0.0.0.0", "network_type": "point-to-point",
				"cost": 10, "hello_interval": 10, "dead_interval": 40, "passive": false,
			})
		},
	},
	{
		name:     "netactuate_cloud_routing_router_ntp",
		resource: dataSourceCloudRoutingRouterNTP,
		raw:      map[string]interface{}{"router_id": 7},
		request:  "GET /cloud-routing/routers/7/config/services/ntp",
		body:     `{"code":200,"data":{"enabled":true,"interfaceId":null,"upstreams":[{"domain":"time.example.net"}]}}`,
		id:       "cloud-router-7-ntp",
		check: func(t *testing.T, d *schema.ResourceData) {
			if d.Get("enabled") != true || d.Get("interface_id") != 0 ||
				!reflect.DeepEqual(d.Get("upstreams"), []interface{}{map[string]interface{}{"domain": "time.example.net"}}) {
				t.Fatalf("state = %v", d.State())
			}
		},
	},
	{
		name:     "netactuate_cloud_routing_router_vrf_dhcp",
		resource: dataSourceCloudRoutingRouterVRFDHCP,
		raw:      map[string]interface{}{"router_id": 7, "vrf_id": 3},
		request:  "GET /cloud-routing/routers/7/config/vrfs/3/services/dhcp",
		body: `{"code":200,"data":{"enabled":true,"interfaceId":4,"subnet":"10.0.0.0/24","defaultRouterAddress":"10.0.0.1","clientDomainName":"lan",
			"leaseTimeout":86400,"doPingCheck":true,"range":{"firstAddress":"10.0.0.100","lastAddress":"10.0.0.200"},
			"domainNameServers":[{"address":"1.1.1.1"}],"ntpServers":[],"staticRoutes":[{"network":"10.9.0.0/16","nextHop":"10.0.0.2"}]}}`,
		id: "cloud-router-7-vrf-3-dhcp",
		check: func(t *testing.T, d *schema.ResourceData) {
			want := map[string]interface{}{
				"enabled": true, "interface_id": 4, "subnet": "10.0.0.0/24", "default_router_address": "10.0.0.1", "client_domain_name": "lan",
				"lease_timeout": 86400, "do_ping_check": true,
				"range":               []interface{}{map[string]interface{}{"first_address": "10.0.0.100", "last_address": "10.0.0.200"}},
				"domain_name_servers": []interface{}{map[string]interface{}{"address": "1.1.1.1"}},
				"ntp_servers":         []interface{}{},
				"static_routes":       []interface{}{map[string]interface{}{"network": "10.9.0.0/16", "next_hop": "10.0.0.2"}},
			}
			for k, v := range want {
				if !reflect.DeepEqual(d.Get(k), v) {
					t.Errorf("%s = %#v, want %#v", k, d.Get(k), v)
				}
			}
		},
	},
}

func TestCloudRoutingRouterConfigDataSourcesRead(t *testing.T) {
	for _, tc := range routerConfigCases {
		t.Run(tc.name, func(t *testing.T) {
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
			for _, secret := range tc.secrets {
				if strings.Contains(state, secret) {
					t.Errorf("state contains %q:\n%s", secret, state)
				}
			}
		})
	}
}

// API errors, not-found included, fail the read.
func TestCloudRoutingRouterConfigDataSourcesReturnErrors(t *testing.T) {
	responses := []struct {
		name   string
		status int
		body   string
	}{
		{"not found", http.StatusNotFound, `{"code":404,"message":"Not found."}`},
		{"server error", http.StatusInternalServerError, `{"code":500,"message":"Internal error."}`},
	}
	for _, tc := range routerConfigCases {
		for _, resp := range responses {
			t.Run(tc.name+"/"+resp.name, func(t *testing.T) {
				d, diags, requests := readRouterConfigDataSource(t, tc.resource(), tc.raw, resp.status, resp.body)
				if !diags.HasError() {
					t.Fatalf("read succeeded on %d, want an error; state %v", resp.status, d.State())
				}
				if d.Id() != "" {
					t.Errorf("id = %q after an error, want empty", d.Id())
				}
				if len(requests) == 0 || requests[0] != tc.request {
					t.Errorf("requests = %v, want %s first", requests, tc.request)
				}
			})
		}
	}
}

// No secret field is in any of these schemas.
func TestCloudRoutingRouterConfigDataSourcesHaveNoSecretFields(t *testing.T) {
	forbidden := []string{"psk", "secret", "private_key", "pre_shared_key", "preshared", "authentication", "password", "md5"}
	var walk func(path string, m map[string]*schema.Schema)
	walk = func(path string, m map[string]*schema.Schema) {
		for name, s := range m {
			for _, f := range forbidden {
				if strings.Contains(name, f) {
					t.Errorf("%s.%s looks like a secret field", path, name)
				}
			}
			if s.Sensitive {
				t.Errorf("%s.%s is Sensitive; secrets are left out instead", path, name)
			}
			if r, ok := s.Elem.(*schema.Resource); ok {
				walk(path+"."+name, r.Schema)
			}
		}
	}
	for _, tc := range routerConfigCases {
		walk(tc.name, tc.resource().Schema)
	}
}

// A router with no IPsec configuration reads as configured = false.
func TestCloudRoutingRouterIPSecDataSourceNotConfigured(t *testing.T) {
	d, diags, _ := readRouterConfigDataSource(t, dataSourceCloudRoutingRouterIPSec(), map[string]interface{}{"router_id": 7}, http.StatusOK, `{"code":200,"data":null}`)
	if diags.HasError() {
		t.Fatalf("read: %v", diags)
	}
	want := map[string]interface{}{
		"configured": false, "ike_do_auto_renegotiation": false, "ike_key_exchange_version": 0, "ike_encryption": "",
		"ike_dead_peer_detection_action": "", "ike_dead_peer_detection_interval": 0, "ike_dead_peer_detection_timeout": 0,
		"esp_lifetime_seconds": 0, "esp_encryption": "",
	}
	for k, v := range want {
		if d.Get(k) != v {
			t.Errorf("%s = %v, want %v", k, d.Get(k), v)
		}
	}
	if d.Id() != "cloud-router-7-ipsec" {
		t.Errorf("id = %q", d.Id())
	}
}
