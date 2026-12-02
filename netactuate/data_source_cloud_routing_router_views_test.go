package netactuate

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// readCloudRoutingDataSource runs one read against a fake that answers only the given request.
func readCloudRoutingDataSource(t *testing.T, r *schema.Resource, raw map[string]interface{}, request, body string) *schema.ResourceData {
	t.Helper()
	var seen []string
	clients := fakeConfigVersionServer(t, map[string]string{request: body}, &seen)
	d := schema.TestResourceDataRaw(t, r.Schema, raw)
	var diags diag.Diagnostics
	if r.ReadContext != nil {
		diags = r.ReadContext(context.Background(), d, clients)
	}
	if diags.HasError() {
		t.Fatalf("read: %v", diags)
	}
	if len(seen) != 1 || seen[0] != request {
		t.Fatalf("requests = %v, want [%s]", seen, request)
	}
	return d
}

func TestCloudRoutingConstantsDataSourceRead(t *testing.T) {
	d := readCloudRoutingDataSource(t, dataSourceCloudRoutingConstants(), map[string]interface{}{}, "/cloud-routing/constants",
		`{"code":200,"data":{"labels":{"connectionKinds":{"gre":"GRE tunnels"},"configState":{"converged":"Up to date"},
		"legKind":{"ipsec-peer":"IPsec peer"},"ownedBy":{"you":"You"}},
		"templates":{"basis":{"bgp.ok":"{established} of {configured} up"},"evidence":{"wg.none":"WireGuard handshake not seen."},
		"tooltip":{"leg.view":"{family} {state} at {time}"}},"fallbacks":{"notReported":"Not reported"}}}`)
	get := func(attr, key string) interface{} { return d.Get(attr).(map[string]interface{})[key] }
	if get("connection_kind_labels", "gre") != "GRE tunnels" || get("leg_kind_labels", "ipsec-peer") != "IPsec peer" ||
		get("basis_templates", "bgp.ok") != "{established} of {configured} up" || get("tooltip_templates", "leg.view") != "{family} {state} at {time}" ||
		get("fallbacks", "notReported") != "Not reported" || d.Id() != "cloud-routing-constants" {
		t.Fatalf("state = %v", d.State())
	}
}

func TestCloudRoutingRouterSummariesDataSourceRead(t *testing.T) {
	body := `{"code":200,"data":[{"routerId":7,"name":"r7","description":null,"status":"online","ipv4Address":"198.51.100.7",
		"hasDefaultVrf":true,"meshId":22,"canJoinMagicMesh":false,"location":{"id":3,"name":"LAX","flag":"us"},
		"dates":{"ready":"2026-11-01T00:00:00.000Z","created":"2026-10-31T00:00:00.000Z"},
		"connectionKinds":{"attachments":1,"gre":2,"ipsec":0,"bgp":3,"static":1,"wireguard":4,"mesh":2},"meshes":[],
		"vrfCount":1,"legs":{"total":13,"up":null,"down":null,"unmeasured":13},"bgp":{"configured":5,"established":4},"changed":"2026-11-20T00:00:00.000Z",
		"health":{"reach":{"state":"measured","basisCode":"reach.ok"},"config":{"state":"measured","basisCode":"config.ok"},
		"bgp":{"state":"finding","basisCode":"bgp.ok","basisParams":{"established":4,"configured":5}},
		"tunnels":{"state":"not_instrumented","basisCode":"tunnels.not_measured"},"attach":{"state":"not_instrumented","basisCode":"attach.not_measured"}},
		"meta":{"degraded":false,"live":"ready"}},
		{"routerId":9,"name":"r9","status":"offline","meshId":null,"location":{"id":3,"name":"LAX"},"dates":{"ready":null,"created":"2026-11-02T00:00:00.000Z"},
		"connectionKinds":null,"vrfCount":null,"legs":null,"bgp":{"configured":null,"established":null},"changed":null,
		"health":{"config":{"state":"not_instrumented","basisCode":"config.fail"}},"meta":{"degraded":true,"live":"pending"}}],
		"meta":{"total":2,"offset":0,"limit":100}}`
	d := readCloudRoutingDataSource(t, dataSourceCloudRoutingRouterSummaries(), map[string]interface{}{"router_ids": []interface{}{7, 9}},
		"/cloud-routing/routers/summary?ids=7%2C9&limit=100", body)
	routers := d.Get("routers").([]interface{})
	if len(routers) != 2 || d.Id() != "cloud-router-summaries-7-9" {
		t.Fatalf("routers = %v, id %q", routers, d.Id())
	}
	r7 := routers[0].(map[string]interface{})
	want := map[string]interface{}{
		"router_id": 7, "status": "online", "description": "", "mesh_id": 22, "location_name": "LAX", "ready_on": "2026-11-01T00:00:00.000Z",
		"config_counted": true, "vrf_count": 1, "legs_total": 13, "gre_tunnel_count": 2, "wireguard_peer_count": 4, "mesh_session_count": 2,
		"bgp_configured": 5, "bgp_established": 4, "health_bgp": "finding", "health_bgp_code": "bgp.ok", "degraded": false, "live_pending": false,
	}
	for k, v := range want {
		if r7[k] != v {
			t.Errorf("router 7 %s = %v, want %v", k, r7[k], v)
		}
	}
	r9 := routers[1].(map[string]interface{})
	if r9["config_counted"] != false || r9["mesh_id"] != 0 || r9["legs_total"] != 0 || r9["ready_on"] != "" ||
		r9["health_config_code"] != "config.fail" || r9["live_pending"] != true || r9["degraded"] != true {
		t.Fatalf("router 9 = %v", r9)
	}
}

func TestCloudRoutingRouterSummariesValidation(t *testing.T) {
	ids := func(n int) []interface{} {
		out := make([]interface{}, n)
		for i := range out {
			out[i] = i + 1
		}
		return out
	}
	cases := []struct {
		name    string
		raw     map[string]interface{}
		wantErr bool
	}{
		{"unset", map[string]interface{}{}, true},
		{"empty", map[string]interface{}{"router_ids": []interface{}{}}, true},
		{"one", map[string]interface{}{"router_ids": ids(1)}, false},
		{"100", map[string]interface{}{"router_ids": ids(100)}, false},
		{"101", map[string]interface{}{"router_ids": ids(101)}, true},
		{"zero id", map[string]interface{}{"router_ids": []interface{}{0}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diags := dataSourceCloudRoutingRouterSummaries().Validate(terraform.NewResourceConfigRaw(tc.raw))
			if diags.HasError() != tc.wantErr {
				t.Fatalf("diags = %v, wantErr %v", diags, tc.wantErr)
			}
		})
	}
}

func TestCloudRoutingRouterEventsDataSourceRead(t *testing.T) {
	body := `{"code":200,"data":[{"eventId":41,"occurredOn":"2026-11-20T10:00:00.000Z","type":"config.created","severity":"info",
		"subjectKind":"interfaceId","subjectId":12,"vrfId":8,"summary":"Interface 12 created","configVersion":5},
		{"eventId":40,"occurredOn":"2026-11-20T09:00:00.000Z","type":"config.updated","severity":"info","subjectKind":null,"subjectId":null,
		"vrfId":null,"summary":"Router 7 updated","configVersion":null}]}`
	cases := []struct {
		name    string
		raw     map[string]interface{}
		request string
	}{
		{"no paging", map[string]interface{}{"router_id": 7}, "/cloud-routing/routers/7/events"},
		{"limit and before", map[string]interface{}{"router_id": 7, "limit": 2, "before": 42}, "/cloud-routing/routers/7/events?before=42&limit=2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := readCloudRoutingDataSource(t, dataSourceCloudRoutingRouterEvents(), tc.raw, tc.request, body)
			events := d.Get("events").([]interface{})
			if len(events) != 2 || d.Id() != "cloud-router-7-events" {
				t.Fatalf("events = %v", events)
			}
			first := events[0].(map[string]interface{})
			if first["event_id"] != 41 || first["subject_kind"] != "interfaceId" || first["subject_id"] != "12" || first["vrf_id"] != 8 ||
				first["config_version"] != 5 || first["summary"] != "Interface 12 created" {
				t.Fatalf("first = %v", first)
			}
			second := events[1].(map[string]interface{})
			if second["subject_kind"] != "" || second["subject_id"] != "" || second["vrf_id"] != 0 || second["config_version"] != 0 {
				t.Fatalf("second = %v", second)
			}
		})
	}
}

func TestCloudRoutingRouterEventsValidation(t *testing.T) {
	cases := []struct {
		name    string
		raw     map[string]interface{}
		wantErr bool
	}{
		{"limit 200", map[string]interface{}{"router_id": 7, "limit": 200}, false},
		{"limit 0", map[string]interface{}{"router_id": 7, "limit": 0}, true},
		{"limit 201", map[string]interface{}{"router_id": 7, "limit": 201}, true},
		{"before 0", map[string]interface{}{"router_id": 7, "before": 0}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diags := dataSourceCloudRoutingRouterEvents().Validate(terraform.NewResourceConfigRaw(tc.raw))
			if diags.HasError() != tc.wantErr {
				t.Fatalf("diags = %v, wantErr %v", diags, tc.wantErr)
			}
		})
	}
}

func TestCloudRoutingRouterMeshesDataSourceRead(t *testing.T) {
	d := readCloudRoutingDataSource(t, dataSourceCloudRoutingRouterMeshes(), map[string]interface{}{"router_id": 7}, "/cloud-routing/routers/7/meshes",
		`{"code":200,"data":[{"meshId":22,"name":"core","routerId":7,"routerName":"r7","pop":"LAX","configState":"converging","address":"10.255.0.7"}]}`)
	meshes := d.Get("meshes").([]interface{})
	if len(meshes) != 1 || d.Id() != "cloud-router-7-meshes" {
		t.Fatalf("meshes = %v", meshes)
	}
	mesh := meshes[0].(map[string]interface{})
	if mesh["mesh_id"] != 22 || mesh["name"] != "core" || mesh["pop"] != "LAX" || mesh["config_state"] != "converging" || mesh["address"] != "10.255.0.7" {
		t.Fatalf("mesh = %v", mesh)
	}
}

func TestCloudRoutingRouterMeshImpactDataSourceRead(t *testing.T) {
	d := readCloudRoutingDataSource(t, dataSourceCloudRoutingRouterMeshImpact(), map[string]interface{}{"router_id": 7}, "/cloud-routing/routers/7/mesh-impact",
		`{"code":200,"data":{"allowed":false,"currentAsn":4200000000,"meshAsn":65432,"routerIdChange":{"from":null,"to":"10.255.0.7"},
		"customerNeighbors":2,"redistributeStatic":true,"reason":"Move customer BGP to another VRF."}}`)
	if d.Get("allowed") != false || d.Get("reason") != "Move customer BGP to another VRF." || fmt.Sprint(d.Get("current_asn")) != "4200000000" ||
		d.Get("mesh_asn") != 65432 || d.Get("router_id_from") != "" || d.Get("router_id_to") != "10.255.0.7" ||
		d.Get("customer_neighbors") != 2 || d.Get("redistribute_static") != true || d.Id() != "cloud-router-7-mesh-impact" {
		t.Fatalf("state = %v", d.State())
	}
}

func TestCloudRoutingRouterPeerCandidatesDataSourceRead(t *testing.T) {
	d := readCloudRoutingDataSource(t, dataSourceCloudRoutingRouterPeerCandidates(), map[string]interface{}{"router_id": 7}, "/cloud-routing/routers/7/peer-candidates",
		`{"code":200,"data":[{"routerId":9,"name":"r9","ipv4Address":"198.51.100.9","addresses":["10.0.0.2","2001:db8::2"]},
		{"routerId":11,"name":"r11","ipv4Address":null,"addresses":[]}]}`)
	candidates := d.Get("candidates").([]interface{})
	if len(candidates) != 2 {
		t.Fatalf("candidates = %v", candidates)
	}
	first := candidates[0].(map[string]interface{})
	addresses := first["addresses"].([]interface{})
	if first["router_id"] != 9 || first["ipv4_address"] != "198.51.100.9" || len(addresses) != 2 || addresses[1] != "2001:db8::2" {
		t.Fatalf("first = %v", first)
	}
	if second := candidates[1].(map[string]interface{}); second["ipv4_address"] != "" || len(second["addresses"].([]interface{})) != 0 {
		t.Fatalf("second = %v", second)
	}
}

func TestCloudRoutingRouterAttachableVLANsDataSourceRead(t *testing.T) {
	d := readCloudRoutingDataSource(t, dataSourceCloudRoutingRouterAttachableVLANs(), map[string]interface{}{"router_id": 7}, "/cloud-routing/routers/7/attachable-targets",
		`{"code":200,"data":{"vlan":{"available":true,"targets":[{"customerVlanId":41,"name":"backend","vlanTag":1041},{"customerVlanId":42,"name":null,"vlanTag":1042}]},
		"physical-port":{"available":false,"targets":[]},"vpc":{"available":false,"targets":[]},"mesh-endpoint":{"available":false,"targets":[]}}}`)
	vlans := d.Get("vlans").([]interface{})
	if len(vlans) != 2 || d.Id() != "cloud-router-7-attachable-vlans" {
		t.Fatalf("vlans = %v", vlans)
	}
	first := vlans[0].(map[string]interface{})
	if first["customer_vlan_id"] != 41 || first["name"] != "backend" || first["vlan_tag"] != 1041 || vlans[1].(map[string]interface{})["name"] != "" {
		t.Fatalf("vlans = %v", vlans)
	}
}

const routingLegsBody = `{"code":200,"data":[
	{"legId":"bgp-neighbor:55","kind":"bgp-neighbor","vrfId":8,"near":{"label":"peer-a","detail":"bgp-neighbor","ownedBy":"you"},
	"far":{"label":"peer-a","detail":"bgp-neighbor","address":"10.0.0.1","via":"gre-a","asn":64513},
	"config":{"objectId":55,"endpoint":"/cloud-routing/routers/7/config/vrfs/8/bgp/neighbors/55","adminDown":false},
	"live":{"rawState":"Established","state":"measured","sessionState":"Established","evidenceCode":"leg.view","verdict":{"level":"pass"},
		"since":"2026-11-24T09:00:00.000Z","prefixes":{"received":12,"sent":3},"mbps":null},
	"underlying":{"kind":"tunnel","id":31,"name":"gre-a","state":"measured"},
	"freshness":{"configReadAt":"2026-11-24T10:00:00.000Z","liveReadAt":"2026-11-24T10:00:01.000Z"}},
	{"legId":"interface:12","kind":"interface","vrfId":8,"near":{"label":"lan","detail":"dummy","interfaceId":12,"deviceName":"dum12","ownedBy":"you"},
	"far":{"label":"lan","detail":"interface"},"config":{"objectId":12,"endpoint":"/x","adminDown":true},
	"live":{"rawState":null,"state":"not_instrumented","mbps":null},"freshness":{"configReadAt":"2026-11-24T10:00:00.000Z","liveReadAt":null}}],
	"meta":{"freshness":{},"window":"1h","health":{"state":"up","down":0,"unmeasured":0},"routerName":"r7","liveUnreachable":false}}`

func TestCloudRoutingRouterRoutingLegsDataSourceRead(t *testing.T) {
	cases := []struct {
		name    string
		raw     map[string]interface{}
		request string
		id      string
	}{
		{"live", map[string]interface{}{"router_id": 7, "vrf_id": 8}, "/cloud-routing/routers/7/view/routing/8/legs", "cloud-router-7-vrf-8-legs"},
		{"saved only, one leg", map[string]interface{}{"router_id": 7, "vrf_id": 8, "live": false, "leg_id": "bgp-neighbor:55"},
			"/cloud-routing/routers/7/view/routing/8/legs?legId=bgp-neighbor%3A55&live=false", "cloud-router-7-vrf-8-legs-bgp-neighbor:55"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := readCloudRoutingDataSource(t, dataSourceCloudRoutingRouterRoutingLegs(), tc.raw, tc.request, routingLegsBody)
			if d.Id() != tc.id || d.Get("health_state") != "up" || d.Get("live_unreachable") != false {
				t.Fatalf("id %q state %v", d.Id(), d.State())
			}
			legs := d.Get("legs").([]interface{})
			if len(legs) != 2 {
				t.Fatalf("legs = %v", legs)
			}
			bgp := legs[0].(map[string]interface{})
			want := map[string]interface{}{
				"leg_id": "bgp-neighbor:55", "kind": "bgp-neighbor", "object_id": "55", "near_interface_id": "", "far_address": "10.0.0.1",
				"far_via": "gre-a", "far_asn": 64513, "live_state": "measured", "session_state": "Established", "evidence_code": "leg.view",
				"since": "2026-11-24T09:00:00.000Z", "prefixes_received": 12, "prefixes_sent": 3, "underlying_kind": "tunnel",
				"underlying_id": "31", "underlying_name": "gre-a", "underlying_state": "measured", "live_read_at": "2026-11-24T10:00:01.000Z",
			}
			for k, v := range want {
				if bgp[k] != v {
					t.Errorf("bgp leg %s = %v, want %v", k, bgp[k], v)
				}
			}
			iface := legs[1].(map[string]interface{})
			if iface["near_interface_id"] != "12" || iface["near_device_name"] != "dum12" || iface["admin_down"] != true ||
				iface["far_asn"] != 0 || iface["underlying_kind"] != "" || iface["session_state"] != "" || iface["live_read_at"] != "" {
				t.Fatalf("interface leg = %v", iface)
			}
		})
	}
}

func TestCloudRoutingRouterRoutingLiveDataSourceRead(t *testing.T) {
	body := `{"code":200,"data":{
		"routing":[{"name":"routes","ipVersion":6,"data":[]},{"name":"ospf-neighbors","ipVersion":4,"state":"not_instrumented","reason":"OSPF neighbors are unavailable.","data":null},
			{"name":"routes","ipVersion":4,"data":[{"prefix":"10.0.0.0/24","protocol":"static"}]}],
		"overview":{"counters":{"tunnels":1},"bgp":{"enabled":true,"asn":64512}},
		"ipsec":{"peers":[{"ipSecPeerId":5,"state":"CONNECTING"},{"ipSecPeerId":3,"initiator-spi":"c1","responder-spi":"d2","state":"ESTABLISHED"}]}},
		"meta":{"readAt":"2026-11-24T10:00:00.000Z","stale":false,"freshness":{
			"/cloud-routing/routers/7/view/routing/8":{"readAt":"2026-11-24T10:00:00.000Z","state":"current"},
			"/cloud-routing/routers/7/view/routing/8/overview":{"readAt":"2026-11-24T10:00:00.000Z","state":"current"},
			"/cloud-routing/routers/7/view/ipSec/peers":{"readAt":null,"state":"unreachable"}}}}`
	d := readCloudRoutingDataSource(t, dataSourceCloudRoutingRouterRoutingLive(),
		map[string]interface{}{"router_id": 7, "vrf_id": 8, "views": []interface{}{"routes:4", "routes:6", "ospf-neighbors:4"}},
		"/cloud-routing/routers/7/view/routing/8/live?views=routes%3A4%2Croutes%3A6%2Cospf-neighbors%3A4", body)
	if d.Get("read_at") != "2026-11-24T10:00:00.000Z" || d.Get("stale") != false || d.Id() != "cloud-router-7-vrf-8-routing-live" ||
		d.Get("overview_json") != `{"bgp":{"asn":64512,"enabled":true},"counters":{"tunnels":1}}` {
		t.Fatalf("state = %v", d.State())
	}
	sources := d.Get("sources").([]interface{})
	if len(sources) != 3 || sources[0].(map[string]interface{})["source"] != "ipsec" || sources[0].(map[string]interface{})["state"] != "unreachable" ||
		sources[0].(map[string]interface{})["read_at"] != "" || sources[1].(map[string]interface{})["source"] != "overview" ||
		sources[2].(map[string]interface{})["source"] != "routing" {
		t.Fatalf("sources = %v", sources)
	}
	views := d.Get("routing_views").([]interface{})
	order := []string{"ospf-neighbors/4", "routes/4", "routes/6"}
	if len(views) != 3 {
		t.Fatalf("views = %v", views)
	}
	for i, view := range views {
		v := view.(map[string]interface{})
		if got := v["name"].(string) + "/" + map[int]string{4: "4", 6: "6"}[v["ip_version"].(int)]; got != order[i] {
			t.Errorf("view %d = %s, want %s", i, got, order[i])
		}
	}
	if v := views[0].(map[string]interface{}); v["state"] != "not_instrumented" || v["reason"] != "OSPF neighbors are unavailable." || v["data_json"] != "null" {
		t.Fatalf("ospf view = %v", v)
	}
	if v := views[1].(map[string]interface{}); v["data_json"] != `[{"prefix":"10.0.0.0/24","protocol":"static"}]` || v["state"] != "" {
		t.Fatalf("routes view = %v", v)
	}
	peers := d.Get("ipsec_peers").([]interface{})
	if len(peers) != 2 || peers[0].(map[string]interface{})["ipsec_peer_id"] != 3 || peers[0].(map[string]interface{})["initiator_spi"] != "c1" {
		t.Fatalf("peers = %v", peers)
	}
}

// Sources that return null leave their attributes empty.
func TestCloudRoutingRouterRoutingLiveNullSources(t *testing.T) {
	d := readCloudRoutingDataSource(t, dataSourceCloudRoutingRouterRoutingLive(), map[string]interface{}{"router_id": 7, "vrf_id": 8},
		"/cloud-routing/routers/7/view/routing/8/live",
		`{"code":200,"data":{"routing":null,"overview":null,"ipsec":null},"meta":{"readAt":"2026-11-24T10:00:00.000Z","stale":true,"freshness":{}}}`)
	if d.Get("stale") != true || d.Get("overview_json") != "null" || len(d.Get("routing_views").([]interface{})) != 0 ||
		len(d.Get("ipsec_peers").([]interface{})) != 0 {
		t.Fatalf("state = %v", d.State())
	}
}

func TestCloudRoutingRouterRoutingLiveValidation(t *testing.T) {
	cases := []struct {
		view    string
		wantErr bool
	}{
		{"interfaces:4", false},
		{"routes:6", false},
		{"bgp-neighbors:6", false},
		{"bgp-summary:4", false},
		{"interfaces:6", true},
		{"wireguard:6", true},
		{"routes", true},
		{"bgp-received-routes:4", true},
	}
	for _, tc := range cases {
		t.Run(tc.view, func(t *testing.T) {
			diags := dataSourceCloudRoutingRouterRoutingLive().Validate(terraform.NewResourceConfigRaw(map[string]interface{}{
				"router_id": 7, "vrf_id": 8, "views": []interface{}{tc.view},
			}))
			if diags.HasError() != tc.wantErr {
				t.Fatalf("diags = %v, wantErr %v", diags, tc.wantErr)
			}
		})
	}
	diags := dataSourceCloudRoutingRouterRoutingLegs().Validate(terraform.NewResourceConfigRaw(map[string]interface{}{"router_id": 7, "vrf_id": 8, "leg_id": "12"}))
	if !diags.HasError() {
		t.Fatal("leg_id without a kind: want an error")
	}
}

func TestCloudRoutingRouterIPSecPeerStatesDataSourceRead(t *testing.T) {
	d := readCloudRoutingDataSource(t, dataSourceCloudRoutingRouterIPSecPeerStates(), map[string]interface{}{"router_id": 7}, "/cloud-routing/routers/7/view/ipSec/peers",
		`{"code":200,"data":{"peers":[{"ipSecPeerId":9,"initiator-spi":"a1","responder-spi":"b2","state":"ESTABLISHED"},{"ipSecPeerId":3,"state":"CONNECTING"}]}}`)
	peers := d.Get("peers").([]interface{})
	if len(peers) != 2 || d.Id() != "cloud-router-7-ipsec-peer-states" {
		t.Fatalf("peers = %v", peers)
	}
	first, second := peers[0].(map[string]interface{}), peers[1].(map[string]interface{})
	if first["ipsec_peer_id"] != 3 || first["state"] != "CONNECTING" || first["initiator_spi"] != "" ||
		second["ipsec_peer_id"] != 9 || second["responder_spi"] != "b2" {
		t.Fatalf("peers = %v", peers)
	}
}

func TestCloudRoutingRouterFirewallCountersDataSourceRead(t *testing.T) {
	d := readCloudRoutingDataSource(t, dataSourceCloudRoutingRouterFirewallCounters(), map[string]interface{}{"router_id": 7}, "/cloud-routing/routers/7/view/firewall",
		`{"code":200,"data":{"data":[{"family":"ipv4","chain":"name","ruleset":"cst4","rules":[
			{"rule":10,"action":"accept","protocol":"tcp","packets":12,"bytes":5000000000},{"rule":"default","action":"drop","protocol":"all","packets":0,"bytes":0}],
			"rulesetId":4,"name":"web"},{"family":"ipv4","chain":"forward","ruleset":"filter","rules":[]}],"partial":true}}`)
	if d.Get("partial") != true || d.Id() != "cloud-router-7-firewall-counters" {
		t.Fatalf("state = %v", d.State())
	}
	rulesets := d.Get("rulesets").([]interface{})
	if len(rulesets) != 2 {
		t.Fatalf("rulesets = %v", rulesets)
	}
	web := rulesets[0].(map[string]interface{})
	rules := web["rules"].([]interface{})
	if web["ruleset_id"] != 4 || web["name"] != "web" || web["chain"] != "name" || len(rules) != 2 {
		t.Fatalf("web = %v", web)
	}
	if r := rules[0].(map[string]interface{}); r["rule"] != "10" || fmt.Sprint(r["bytes"]) != "5000000000" || r["packets"] != 12 {
		t.Fatalf("rule 10 = %v", r)
	}
	if r := rules[1].(map[string]interface{}); r["rule"] != "default" || r["action"] != "drop" {
		t.Fatalf("default rule = %v", r)
	}
	if other := rulesets[1].(map[string]interface{}); other["ruleset_id"] != 0 || other["name"] != "" {
		t.Fatalf("filter = %v", other)
	}
}
