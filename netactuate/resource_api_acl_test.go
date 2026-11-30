package netactuate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/netactuate/gona/gona"
)

// fakeACLAPI serves /account/api-acls. noGetByID answers GET by id with a 404.
type fakeACLAPI struct {
	rows       map[int]map[string]interface{}
	next       int
	bodies     []map[string]interface{}
	queries    []string
	gets       []int
	refuseDrop bool
	noGetByID  bool
}

func (f *fakeACLAPI) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			json.Unmarshal(b, &body)
			f.bodies = append(f.bodies, body)
		}
		invalidID := func() {
			w.WriteHeader(http.StatusUnprocessableEntity)
			w.Write([]byte(`{"result":"error","message":"validation_failed","code":422,"fields":{"id":["The id is not an API ACL you may manage"]}}`))
		}
		store := func(row map[string]interface{}, cidr string) {
			_, network, _ := net.ParseCIDR(cidr)
			bits, _ := network.Mask.Size()
			row["start_ip"], row["bits"] = network.IP.String(), bits
		}
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/account/api-acls/"):
			id, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/account/api-acls/"))
			f.gets = append(f.gets, id)
			if f.noGetByID {
				w.WriteHeader(http.StatusNotFound)
				w.Write([]byte(`{"message":"Not Found"}`))
				return
			}
			row, ok := f.rows[id]
			if !ok {
				w.WriteHeader(http.StatusUnprocessableEntity)
				w.Write([]byte(`{"result":"error","message":"validation_failed","code":422,"fields":{"id":["The id is not an API ACL you may view"]}}`))
				return
			}
			out, _ := json.Marshal(map[string]interface{}{"result": "success", "code": 200, "data": row})
			w.Write(out)
		case r.Method == http.MethodGet:
			f.queries = append(f.queries, r.URL.Query().Get("sub_user_id"))
			scope := 0
			if s := r.URL.Query().Get("sub_user_id"); s != "" {
				scope, _ = strconv.Atoi(s)
			}
			list := []map[string]interface{}{}
			for id := 1; id <= f.next; id++ {
				if row, ok := f.rows[id]; ok && row["sub_id"] == scope {
					list = append(list, row)
				}
			}
			out, _ := json.Marshal(map[string]interface{}{"result": "success", "code": 200, "data": list})
			w.Write(out)
		case r.Method == http.MethodPost:
			cidr := body["cidr"].(string)
			for _, row := range f.rows {
				if fmt.Sprintf("%s/%d", row["start_ip"], row["bits"]) == cidr {
					w.WriteHeader(http.StatusUnprocessableEntity)
					w.Write([]byte(`{"result":"error","message":"validation_failed","code":422,"fields":{"cidr":["This IP address or range is already whitelisted"]}}`))
					return
				}
			}
			scope := 0
			if v, ok := body["sub_user_id"]; ok {
				scope = int(v.(float64))
			}
			f.next++
			row := map[string]interface{}{"id": f.next, "type": 4, "sub_id": scope, "description": body["description"],
				"created_at": "2026-11-20 10:00:00", "editable": true, "resources": []interface{}{}}
			store(row, cidr)
			f.rows[f.next] = row
			out, _ := json.Marshal(map[string]interface{}{"result": "success", "code": 200, "data": map[string]interface{}{"id": f.next, "sub_id": scope}})
			w.Write(out)
		case r.Method == http.MethodPatch:
			row, ok := f.rows[int(body["id"].(float64))]
			if !ok {
				invalidID()
				return
			}
			store(row, body["cidr"].(string))
			row["description"] = body["description"]
			row["resources"] = []interface{}{}
			w.Write([]byte(`{"result":"success","code":200,"data":{}}`))
		case r.Method == http.MethodDelete:
			id, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/account/api-acls/"))
			if _, ok := f.rows[id]; !ok || f.refuseDrop {
				invalidID()
				return
			}
			delete(f.rows, id)
			w.Write([]byte(`{"result":"success","code":200,"data":"ACL has been removed"}`))
		}
	}
}

func newFakeACLClients(t *testing.T) (*fakeACLAPI, *ProviderClients) {
	f := &fakeACLAPI{rows: map[int]map[string]interface{}{}}
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	return f, &ProviderClients{V2: gona.NewClientCustom("k", srv.URL+"/")}
}

func newACLData(t *testing.T, raw map[string]interface{}) *schema.ResourceData {
	return schema.TestResourceDataRaw(t, resourceAPIACL().Schema, raw)
}

func TestAPIACLLifecycle(t *testing.T) {
	f, clients := newFakeACLClients(t)
	ctx := context.Background()
	d := newACLData(t, map[string]interface{}{"cidr": "198.51.100.5/24", "description": "office"})

	if diags := resourceAPIACLCreate(ctx, d, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	if _, ok := f.bodies[0]["sub_user_id"]; ok {
		t.Fatalf("sub_user_id sent without being set: %v", f.bodies[0])
	}
	if f.bodies[0]["cidr"] != "198.51.100.0/24" {
		t.Fatalf("cidr not sent as the network range: %v", f.bodies[0])
	}
	if d.Id() != "1" || d.Get("cidr") != "198.51.100.0/24" || d.Get("sub_id") != 0 || d.Get("sub_user_id") != 0 ||
		d.Get("type") != 4 || d.Get("created_at") != "2026-11-20 10:00:00" {
		t.Fatalf("state after create: id=%s %v", d.Id(), d.State())
	}

	d.Set("cidr", "198.51.100.0/25")
	d.Set("description", "office 2")
	if diags := resourceAPIACLUpdate(ctx, d, clients); diags.HasError() {
		t.Fatalf("update: %v", diags)
	}
	patch := f.bodies[len(f.bodies)-1]
	if patch["id"] != float64(1) || patch["cidr"] != "198.51.100.0/25" || patch["description"] != "office 2" {
		t.Fatalf("patch body: %v", patch)
	}
	if d.Id() != "1" || d.Get("cidr") != "198.51.100.0/25" || d.Get("description") != "office 2" {
		t.Fatalf("state after update: %v", d.State())
	}

	if diags := resourceAPIACLDelete(ctx, d, clients); diags.HasError() {
		t.Fatalf("delete: %v", diags)
	}
	if len(f.rows) != 0 {
		t.Fatalf("row left behind: %v", f.rows)
	}
	if diags := resourceAPIACLDelete(ctx, d, clients); diags.HasError() {
		t.Fatalf("delete of a gone entry: %v", diags)
	}
}

func TestAPIACLSubUserScope(t *testing.T) {
	f, clients := newFakeACLClients(t)
	ctx := context.Background()

	d := newACLData(t, map[string]interface{}{"cidr": "198.51.100.0/24", "description": "x", "sub_user_id": 0})
	if diags := resourceAPIACLCreate(ctx, d, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	if v, ok := f.bodies[0]["sub_user_id"]; !ok || v != float64(0) {
		t.Fatalf("explicit sub_user_id 0 not sent: %v", f.bodies[0])
	}

	m := newACLData(t, map[string]interface{}{"cidr": "203.0.113.0/24", "description": "member", "sub_user_id": 1234})
	if diags := resourceAPIACLCreate(ctx, m, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	if m.Get("sub_id") != 1234 || m.Get("sub_user_id") != 1234 || m.Get("cidr") != "203.0.113.0/24" {
		t.Fatalf("member entry state: %v", m.State())
	}
	if len(f.queries) != 0 || len(f.gets) == 0 {
		t.Fatalf("read should look the entry up by id: lists=%v gets=%v", f.queries, f.gets)
	}
}

func TestAPIACLReadFallsBackToScopeList(t *testing.T) {
	f, clients := newFakeACLClients(t)
	ctx := context.Background()
	m := newACLData(t, map[string]interface{}{"cidr": "203.0.113.0/24", "description": "member", "sub_user_id": 1234})
	if diags := resourceAPIACLCreate(ctx, m, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}

	f.noGetByID = true
	if diags := resourceAPIACLRead(ctx, m, clients); diags.HasError() || m.Id() == "" {
		t.Fatalf("an entry still in its scope's list must stay in state: %v", diags)
	}
	if q := f.queries[len(f.queries)-1]; q != "1234" {
		t.Fatalf("fallback did not list the entry's scope: %q", q)
	}

	delete(f.rows, 1)
	if diags := resourceAPIACLRead(ctx, m, clients); diags.HasError() || m.Id() != "" {
		t.Fatalf("an entry gone from its scope's list must leave state: %v", diags)
	}
}

func TestAPIACLImportMemberEntryByBareID(t *testing.T) {
	f, clients := newFakeACLClients(t)
	ctx := context.Background()
	m := newACLData(t, map[string]interface{}{"cidr": "203.0.113.0/24", "description": "member", "sub_user_id": 1234})
	if diags := resourceAPIACLCreate(ctx, m, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}

	d := resourceAPIACL().TestResourceData()
	d.SetId(m.Id())
	out, err := resourceAPIACLImport(ctx, d, clients)
	if err != nil {
		t.Fatal(err)
	}
	if diags := resourceAPIACLRead(ctx, out[0], clients); diags.HasError() || out[0].Id() == "" {
		t.Fatalf("read after import: %v", diags)
	}
	if out[0].Get("sub_id") != 1234 || out[0].Get("sub_user_id") != 1234 {
		t.Fatalf("scope not recovered: %v", out[0].State())
	}
	if len(f.queries) != 0 {
		t.Fatalf("import by id should not need a list: %v", f.queries)
	}
}

func TestAPIACLDuplicateRange(t *testing.T) {
	_, clients := newFakeACLClients(t)
	ctx := context.Background()
	if diags := resourceAPIACLCreate(ctx, newACLData(t, map[string]interface{}{"cidr": "198.51.100.0/24", "description": "a"}), clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	diags := resourceAPIACLCreate(ctx, newACLData(t, map[string]interface{}{"cidr": "198.51.100.0/24", "description": "b"}), clients)
	if !diags.HasError() || !strings.Contains(fmt.Sprint(diags), "already whitelisted") {
		t.Fatalf("want the API's duplicate range error, got %v", diags)
	}
}

func TestAPIACLGoneOutOfBand(t *testing.T) {
	f, clients := newFakeACLClients(t)
	ctx := context.Background()
	d := newACLData(t, map[string]interface{}{"cidr": "198.51.100.0/24", "description": "a"})
	if diags := resourceAPIACLCreate(ctx, d, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	delete(f.rows, 1)
	if diags := resourceAPIACLRead(ctx, d, clients); diags.HasError() || d.Id() != "" {
		t.Fatalf("read of a removed entry: id=%q %v", d.Id(), diags)
	}
}

func TestAPIACLDeleteRefusedKeepsError(t *testing.T) {
	f, clients := newFakeACLClients(t)
	ctx := context.Background()
	d := newACLData(t, map[string]interface{}{"cidr": "198.51.100.0/24", "description": "a"})
	if diags := resourceAPIACLCreate(ctx, d, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	f.refuseDrop = true
	if diags := resourceAPIACLDelete(ctx, d, clients); !diags.HasError() {
		t.Fatal("delete refused for an entry that still exists must fail")
	}
}

func TestAPIACLImport(t *testing.T) {
	_, clients := newFakeACLClients(t)
	ctx := context.Background()
	m := newACLData(t, map[string]interface{}{"cidr": "203.0.113.0/24", "description": "member", "sub_user_id": 1234})
	if diags := resourceAPIACLCreate(ctx, m, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	a := newACLData(t, map[string]interface{}{"cidr": "198.51.100.0/24", "description": "acct"})
	if diags := resourceAPIACLCreate(ctx, a, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}

	for id, want := range map[string]struct {
		id, cidr string
		sub      int
	}{"2": {"2", "198.51.100.0/24", 0}, "1234/1": {"1", "203.0.113.0/24", 1234}} {
		d := newACLData(t, map[string]interface{}{})
		d.SetId(id)
		if _, err := resourceAPIACLImport(ctx, d, clients); err != nil {
			t.Fatalf("import %s: %v", id, err)
		}
		if diags := resourceAPIACLRead(ctx, d, clients); diags.HasError() {
			t.Fatalf("read %s: %v", id, diags)
		}
		if d.Id() != want.id || d.Get("cidr") != want.cidr || d.Get("sub_id") != want.sub || d.Get("sub_user_id") != want.sub {
			t.Fatalf("import %s: id=%s %v", id, d.Id(), d.State())
		}
	}
	for _, bad := range []string{"x", "1/x", "a/1"} {
		d := newACLData(t, map[string]interface{}{})
		d.SetId(bad)
		if _, err := resourceAPIACLImport(ctx, d, clients); err == nil {
			t.Fatalf("import %q accepted", bad)
		}
	}
}

func TestAPIACLCIDR(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.10":     "192.0.2.10/32",
		"192.0.2.5/24":   "192.0.2.0/24",
		"2001:db8::1":    "2001:db8::1/128",
		"2001:db8::5/64": "2001:db8::/64",
		"::1":            "::1/128",
		"::/0":           "::/0",
	} {
		if got := canonicalAPIACLCIDR(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
		if _, errs := validateAPIACLCIDR(in, "cidr"); len(errs) != 0 {
			t.Errorf("%s rejected: %v", in, errs)
		}
	}
	for _, bad := range []string{"192.0.2.0/33", "2001:db8::/129", "nope", "192.0.2.0/",
		"::1.2.3.4", "::2", "::a00:0/104", "::ffff:198.51.100.7/24", "::ffff:198.51.100.7"} {
		if _, errs := validateAPIACLCIDR(bad, "cidr"); len(errs) == 0 {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestDataSourceAPIACLsFilter(t *testing.T) {
	f, clients := newFakeACLClients(t)
	ctx := context.Background()
	if diags := resourceAPIACLCreate(ctx, newACLData(t, map[string]interface{}{"cidr": "203.0.113.0/24", "description": "m", "sub_user_id": 1234}), clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	for raw, want := range map[string]int{"": 0, "1234": 1, "0": 0} {
		cfg := map[string]interface{}{}
		if raw != "" {
			n, _ := strconv.Atoi(raw)
			cfg["sub_user_id"] = n
		}
		d := schema.TestResourceDataRaw(t, dataSourceAPIACLs().Schema, cfg)
		if diags := dataSourceAPIACLsRead(ctx, d, clients); diags.HasError() {
			t.Fatalf("read: %v", diags)
		}
		if q := f.queries[len(f.queries)-1]; q != raw {
			t.Fatalf("filter %q sent as %q", raw, q)
		}
		if n := d.Get("acls.#").(int); n != want {
			t.Fatalf("filter %q: want %d entries, got %d", raw, want, n)
		}
	}
}
