package netactuate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

type fakeIAMRole struct {
	ID       int
	Slug     string
	Name     string
	IsSystem bool
	ParentID int
	Rows     map[string]map[string]interface{}
}

type fakeIAMAPI struct {
	roles      map[int]*fakeIAMRole
	nextRole   int
	assigned   map[int]map[int]bool
	expiry     map[int]map[int]interface{}
	assignBody map[string]interface{}
	direct     map[int]map[string]map[string]interface{}
	members    map[int]string
	requests   []string
	roleBodies []map[string]interface{}
	grantBody  map[string]interface{}
	revokeBody map[string]interface{}
}

var fakeIAMBaseline = []string{"tag.read", "cloud.reference.read"}

func newFakeIAM() *fakeIAMAPI {
	f := &fakeIAMAPI{
		roles:    map[int]*fakeIAMRole{},
		nextRole: 100,
		assigned: map[int]map[int]bool{501: {5: true}},
		expiry:   map[int]map[int]interface{}{501: {}},
		direct:   map[int]map[string]map[string]interface{}{501: {}},
		members:  map[int]string{501: "member@example.com"},
	}
	f.roles[3] = &fakeIAMRole{ID: 3, Slug: "blank", Name: "Blank", IsSystem: true, Rows: map[string]map[string]interface{}{}}
	f.roles[5] = &fakeIAMRole{ID: 5, Slug: "viewer", Name: "Viewer", IsSystem: true, Rows: map[string]map[string]interface{}{
		"cloud.vpc.read":       {"scope": 20, "use": true, "delegate": true},
		"billing.invoice.read": {"scope": 20, "use": true, "delegate": false},
	}}
	return f
}

func (f *fakeIAMAPI) effective(r *fakeIAMRole) map[string]interface{} {
	out := map[string]interface{}{}
	if p, ok := f.roles[r.ParentID]; ok && r.ParentID != 0 {
		for k, row := range p.Rows {
			out[k] = map[string]interface{}{"scope": row["scope"], "use": row["use"], "delegate": row["delegate"], "inherited": true}
		}
	}
	for k, row := range r.Rows {
		if row["use"] == false && row["delegate"] == false {
			delete(out, k)
			continue
		}
		out[k] = map[string]interface{}{"scope": row["scope"], "use": row["use"], "delegate": row["delegate"], "inherited": false}
	}
	for _, k := range fakeIAMBaseline {
		out[k] = map[string]interface{}{"scope": 20, "use": true, "delegate": false, "inherited": false}
	}
	return out
}

func (f *fakeIAMAPI) roleJSON(r *fakeIAMRole) map[string]interface{} {
	var parent interface{}
	if p, ok := f.roles[r.ParentID]; ok {
		parent = map[string]interface{}{"id": p.ID, "slug": p.Slug, "name": p.Name}
	}
	return map[string]interface{}{"id": r.ID, "slug": r.Slug, "name": r.Name, "description": nil, "is_system": r.IsSystem,
		"is_active": true, "session_idle_timeout": nil, "session_max_duration": nil, "permissions": f.effective(r), "parent": parent}
}

func writeIAM(w http.ResponseWriter, data interface{}) {
	out, _ := json.Marshal(map[string]interface{}{"result": "success", "code": 200, "data": data, "meta": map[string]interface{}{"pages": map[string]int{"last": 1}}})
	w.Write(out)
}

func (f *fakeIAMAPI) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		var body map[string]interface{}
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			json.Unmarshal(b, &body)
		}
		path := strings.TrimPrefix(r.URL.Path, "/iam/")
		parts := strings.Split(path, "/")
		switch {
		case path == "permission-catalog":
			writeIAM(w, map[string]interface{}{"baseline": fakeIAMBaseline, "groups": map[string]interface{}{
				"cloud": []map[string]interface{}{
					{"key": "cloud.vpc.read", "scopes": []string{"account"}},
					{"key": "cloud.vpc.manage", "scopes": []string{"account"}},
					{"key": "cloud.reference.read", "scopes": []string{"account"}},
				},
				"account": []map[string]interface{}{
					{"key": "account.api-acl.manage", "scopes": []string{"own", "account"}},
					{"key": "access.api-token.manage", "scopes": []string{"account"}, "owner_only": true},
					{"key": "tag.read", "scopes": []string{"account"}},
				},
				"billing": []map[string]interface{}{{"key": "billing.invoice.read", "scopes": []string{"account"}}},
			}})
		case path == "roles" && r.Method == http.MethodGet:
			var list []map[string]interface{}
			for id := 1; id <= f.nextRole; id++ {
				if role, ok := f.roles[id]; ok {
					list = append(list, map[string]interface{}{"id": role.ID, "slug": role.Slug, "is_system": role.IsSystem})
				}
			}
			writeIAM(w, list)
		case path == "roles" && r.Method == http.MethodPost:
			f.roleBodies = append(f.roleBodies, body)
			f.nextRole++
			role := &fakeIAMRole{ID: f.nextRole, Slug: body["slug"].(string), Name: body["name"].(string), ParentID: int(body["parent_role_id"].(float64)), Rows: map[string]map[string]interface{}{}}
			for k, v := range body["permissions"].(map[string]interface{}) {
				role.Rows[k] = v.(map[string]interface{})
			}
			f.roles[role.ID] = role
			writeIAM(w, f.roleJSON(role))
		case parts[0] == "roles" && len(parts) == 2:
			id, _ := strconv.Atoi(parts[1])
			role, ok := f.roles[id]
			if !ok {
				w.WriteHeader(422)
				w.Write([]byte(`{"result":"error","message":"validation_failed","code":422,"fields":{"id":["The selected role does not exist"]}}`))
				return
			}
			switch r.Method {
			case http.MethodPut:
				f.roleBodies = append(f.roleBodies, body)
				role.Name = body["name"].(string)
				role.Rows = map[string]map[string]interface{}{}
				for k, v := range body["permissions"].(map[string]interface{}) {
					role.Rows[k] = v.(map[string]interface{})
				}
			case http.MethodDelete:
				delete(f.roles, id)
				writeIAM(w, []interface{}{})
				return
			}
			writeIAM(w, f.roleJSON(role))
		case path == "principals":
			var list []map[string]interface{}
			for sub, email := range f.members {
				list = append(list, map[string]interface{}{"sub_id": sub, "email": email})
			}
			writeIAM(w, list)
		case parts[0] == "principals" && len(parts) == 2:
			sub, _ := strconv.Atoi(parts[1])
			if _, ok := f.members[sub]; !ok {
				w.WriteHeader(422)
				w.Write([]byte(`{"result":"error","message":"validation_failed","code":422,"fields":{"sub_id":["Not a team member of this account"]}}`))
				return
			}
			var roles []map[string]interface{}
			for id := range f.assigned[sub] {
				roles = append(roles, map[string]interface{}{"id": id, "slug": f.roles[id].Slug, "source": "manual", "expires_at": fakeAPITime(f.expiry[sub][id])})
			}
			var perms []map[string]interface{}
			for k, g := range f.direct[sub] {
				perms = append(perms, map[string]interface{}{"key": k, "scope": 20, "use": true, "delegate": g["delegate"],
					"sources": []map[string]interface{}{{"source": "direct", "use": true, "delegate": g["delegate"], "expires_at": fakeAPITime(g["expires_at"])}}})
			}
			perms = append(perms, map[string]interface{}{"key": "cloud.vpc.read", "scope": 20, "use": true,
				"sources": []map[string]interface{}{{"source": "role", "reference": "viewer", "use": true}}})
			writeIAM(w, map[string]interface{}{"sub_id": sub, "roles": roles, "permissions": perms})
		case path == "assignments":
			f.assignBody = body
			sub, role := int(body["sub_id"].(float64)), int(body["role_id"].(float64))
			f.assigned[sub][role] = true
			f.expiry[sub][role] = body["expires_at"]
			writeIAM(w, []interface{}{})
		case parts[0] == "assignments" && len(parts) == 3:
			sub, _ := strconv.Atoi(parts[1])
			role, _ := strconv.Atoi(parts[2])
			delete(f.assigned[sub], role)
			writeIAM(w, []interface{}{})
		case path == "grants":
			f.grantBody = body
			sub := int(body["sub_id"].(float64))
			for _, p := range body["permissions"].([]interface{}) {
				g := p.(map[string]interface{})
				f.direct[sub][g["permission_key"].(string)] = g
			}
			writeIAM(w, []interface{}{})
		case parts[0] == "grants" && len(parts) == 2:
			f.revokeBody = body
			sub, _ := strconv.Atoi(parts[1])
			for _, k := range body["permission_keys"].([]interface{}) {
				delete(f.direct[sub], k.(string))
			}
			writeIAM(w, []interface{}{})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}
}

func newFakeIAMClients(t *testing.T) (*fakeIAMAPI, *ProviderClients) {
	f := newFakeIAM()
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	return f, &ProviderClients{V2: gona.NewClientCustom("k", srv.URL+"/")}
}

func TestIAMRoleOverrides(t *testing.T) {
	baseline := map[string]bool{"tag.read": true}
	viewer := gona.IAMRolePermissions{
		"cloud.vpc.read":       {Scope: 20, Use: true, Delegate: true},
		"billing.invoice.read": {Scope: 20, Use: true},
		"tag.read":             {Scope: 20, Use: true},
	}
	rows := iamRoleOverrides(map[string]string{"cloud.vpc.read": "account", "account.api-acl.manage": "own"},
		map[string]bool{"account.api-acl.manage": true}, viewer, baseline)
	if len(rows) != 3 {
		t.Fatalf("rows: %+v", rows)
	}
	if r := rows["cloud.vpc.read"]; *r.Scope != 20 || !r.Use || r.Delegate {
		t.Fatalf("kept parent key not explicit (delegate must follow config, not parent): %+v", r)
	}
	if r := rows["account.api-acl.manage"]; *r.Scope != 10 || !r.Use || !r.Delegate {
		t.Fatalf("added key: %+v", r)
	}
	if r := rows["billing.invoice.read"]; r.Use || r.Delegate {
		t.Fatalf("dropped parent key must be an off row: %+v", r)
	}
	if _, ok := rows["tag.read"]; ok {
		t.Fatal("baseline key sent")
	}

	blank := gona.IAMRolePermissions{"tag.read": {Scope: 20, Use: true}}
	rows = iamRoleOverrides(map[string]string{"cloud.vpc.manage": "account"}, nil, blank, baseline)
	if len(rows) != 1 || !rows["cloud.vpc.manage"].Use {
		t.Fatalf("blank parent rows: %+v", rows)
	}
}

func TestIAMRoleLifecycle(t *testing.T) {
	f, clients := newFakeIAMClients(t)
	ctx := context.Background()
	d := schema.TestResourceDataRaw(t, resourceIAMRole().Schema, map[string]interface{}{
		"slug": "tf-net-ops", "name": "Net Ops",
		"permissions":           map[string]interface{}{"cloud.vpc.manage": "account", "account.api-acl.manage": "own"},
		"delegable_permissions": []interface{}{"cloud.vpc.manage"},
	})
	if diags := resourceIAMRoleCreate(ctx, d, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	if f.roleBodies[0]["parent_role_id"] != float64(3) {
		t.Fatalf("not built on blank: %v", f.roleBodies[0])
	}
	if d.Get("parent_role") != "blank" || mapValue(d, "permissions", "cloud.vpc.manage") != "account" ||
		mapValue(d, "permissions", "account.api-acl.manage") != "own" || len(d.Get("permissions").(map[string]interface{})) != 2 ||
		!d.Get("delegable_permissions").(*schema.Set).Contains("cloud.vpc.manage") || d.Get("delegable_permissions").(*schema.Set).Len() != 1 ||
		len(d.Get("effective_permissions").(map[string]interface{})) != 4 {
		t.Fatalf("state after create: %v", d.State())
	}

	d.Set("permissions", map[string]interface{}{"cloud.vpc.manage": "account", "account.api-acl.manage": "account"})
	d.Set("name", "Net Ops 2")
	if diags := resourceIAMRoleUpdate(ctx, d, clients); diags.HasError() {
		t.Fatalf("update: %v", diags)
	}
	if mapValue(d, "permissions", "account.api-acl.manage") != "account" || d.Get("name") != "Net Ops 2" {
		t.Fatalf("state after update: %v", d.State())
	}

	if diags := resourceIAMRoleDelete(ctx, d, clients); diags.HasError() {
		t.Fatalf("delete: %v", diags)
	}
	if diags := resourceIAMRoleRead(ctx, d, clients); diags.HasError() || d.Id() != "" {
		t.Fatalf("read after delete: id=%q %v", d.Id(), diags)
	}
}

func TestIAMRoleImportedFromViewerKeepsParent(t *testing.T) {
	f, clients := newFakeIAMClients(t)
	ctx := context.Background()
	f.roles[50] = &fakeIAMRole{ID: 50, Slug: "portal-role", Name: "Portal", ParentID: 5, Rows: map[string]map[string]interface{}{
		"cloud.vpc.manage": {"scope": 20, "use": true, "delegate": false},
	}}
	d := schema.TestResourceDataRaw(t, resourceIAMRole().Schema, map[string]interface{}{})
	d.SetId("50")
	if diags := resourceIAMRoleRead(ctx, d, clients); diags.HasError() {
		t.Fatalf("read: %v", diags)
	}
	if d.Get("parent_role") != "viewer" || len(d.Get("permissions").(map[string]interface{})) != 3 || mapValue(d, "permissions", "billing.invoice.read") != "account" {
		t.Fatalf("imported: %v", d.State())
	}
	if !d.Get("delegable_permissions").(*schema.Set).Contains("cloud.vpc.read") {
		t.Fatalf("delegation inherited from viewer not shown: %v", d.State())
	}

	d.Set("permissions", map[string]interface{}{"cloud.vpc.manage": "account", "cloud.vpc.read": "account"})
	d.Set("delegable_permissions", []interface{}{})
	if diags := resourceIAMRoleUpdate(ctx, d, clients); diags.HasError() {
		t.Fatalf("update: %v", diags)
	}
	if d.Id() != "50" || d.Get("parent_role") != "viewer" {
		t.Fatalf("role replaced or reparented: id=%s %v", d.Id(), d.State())
	}
	body := f.roleBodies[len(f.roleBodies)-1]["permissions"].(map[string]interface{})
	off := body["billing.invoice.read"].(map[string]interface{})
	if off["use"] != false || off["delegate"] != false {
		t.Fatalf("dropped parent key not sent as off: %v", body)
	}
	if body["cloud.vpc.read"].(map[string]interface{})["delegate"] != false {
		t.Fatalf("delegate not sent explicitly: %v", body)
	}
	if len(d.Get("permissions").(map[string]interface{})) != 2 || d.Get("delegable_permissions").(*schema.Set).Len() != 0 {
		t.Fatalf("state after update: %v", d.State())
	}
}

func TestIAMRoleSystemRoleRefused(t *testing.T) {
	_, clients := newFakeIAMClients(t)
	d := schema.TestResourceDataRaw(t, resourceIAMRole().Schema, map[string]interface{}{})
	d.SetId("5")
	if diags := resourceIAMRoleRead(context.Background(), d, clients); !diags.HasError() || !strings.Contains(fmt.Sprint(diags), "system role") {
		t.Fatalf("want a system role refusal, got %v", diags)
	}
}

func TestIAMRoleCustomizeDiff(t *testing.T) {
	_, clients := newFakeIAMClients(t)
	for perms, want := range map[string]string{
		"cloud.vpc.manage=account":        "",
		"account.api-acl.manage=own":      "",
		"tag.read=account":                "baseline permission",
		"access.api-token.manage=account": "account owner",
		"cloud.vpc.manage=own":            "cannot be granted at scope",
		"no.such.key=account":             "not a permission key",
	} {
		kv := strings.SplitN(perms, "=", 2)
		raw := map[string]interface{}{"slug": "tf-x", "name": "X", "permissions": map[string]interface{}{kv[0]: kv[1]}}
		_, err := resourceIAMRole().Diff(context.Background(), nil, terraform.NewResourceConfigRaw(raw), clients)
		if want == "" && err != nil {
			t.Errorf("%s: unexpected %v", perms, err)
		}
		if want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: want %q, got %v", perms, want, err)
		}
	}
	raw := map[string]interface{}{"slug": "tf-x", "name": "X", "permissions": map[string]interface{}{"cloud.vpc.manage": "account"},
		"delegable_permissions": []interface{}{"cloud.vpc.read"}}
	if _, err := resourceIAMRole().Diff(context.Background(), nil, terraform.NewResourceConfigRaw(raw), clients); err == nil ||
		!strings.Contains(err.Error(), "not in permissions") {
		t.Errorf("delegable outside permissions: %v", err)
	}
}

func TestIAMRoleAssignmentByEmail(t *testing.T) {
	f, clients := newFakeIAMClients(t)
	ctx := context.Background()
	f.roles[60] = &fakeIAMRole{ID: 60, Slug: "tf-net-ops", Name: "Net Ops", ParentID: 3, Rows: map[string]map[string]interface{}{}}
	d := schema.TestResourceDataRaw(t, resourceIAMRoleAssignment().Schema, map[string]interface{}{"member": "Member@Example.com", "role": "tf-net-ops"})
	if diags := resourceIAMRoleAssignmentCreate(ctx, d, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	if d.Id() != "501/60" || d.Get("sub_id") != 501 || d.Get("role_id") != 60 || d.Get("email") != "member@example.com" || !f.assigned[501][60] {
		t.Fatalf("state: id=%s %v", d.Id(), d.State())
	}
	if !suppressIAMMemberDiff("member", "Member@Example.com", "501", d) || !suppressIAMRoleRefDiff("role", "tf-net-ops", "60", d) ||
		suppressIAMMemberDiff("member", "Member@Example.com", "other@example.com", d) {
		t.Fatal("member/role diff suppression")
	}

	again := schema.TestResourceDataRaw(t, resourceIAMRoleAssignment().Schema, map[string]interface{}{"member": "501", "role": "60"})
	if diags := resourceIAMRoleAssignmentCreate(ctx, again, clients); !diags.HasError() || !strings.Contains(fmt.Sprint(diags), "import it as 501/60") {
		t.Fatalf("want an already-held refusal, got %v", diags)
	}

	if diags := resourceIAMRoleAssignmentDelete(ctx, d, clients); diags.HasError() || f.assigned[501][60] {
		t.Fatalf("delete: %v", diags)
	}
	if diags := resourceIAMRoleAssignmentRead(ctx, d, clients); diags.HasError() || d.Id() != "" {
		t.Fatalf("read after delete: id=%q %v", d.Id(), diags)
	}

	imp := schema.TestResourceDataRaw(t, resourceIAMRoleAssignment().Schema, map[string]interface{}{})
	imp.SetId("501/5")
	if _, err := resourceIAMRoleAssignmentImport(ctx, imp, clients); err != nil {
		t.Fatalf("import: %v", err)
	}
	if diags := resourceIAMRoleAssignmentRead(ctx, imp, clients); diags.HasError() || imp.Get("role") != "viewer" || imp.Get("member") != "501" ||
		imp.Get("email") != "member@example.com" {
		t.Fatalf("import read: %v %v", diags, imp.State())
	}

	gone := schema.TestResourceDataRaw(t, resourceIAMRoleAssignment().Schema, map[string]interface{}{})
	gone.SetId("9999/5")
	if diags := resourceIAMRoleAssignmentRead(ctx, gone, clients); diags.HasError() || gone.Id() != "" {
		t.Fatalf("removed member: id=%q %v", gone.Id(), diags)
	}
}

func TestIAMGrant(t *testing.T) {
	f, clients := newFakeIAMClients(t)
	ctx := context.Background()
	d := schema.TestResourceDataRaw(t, resourceIAMGrant().Schema, map[string]interface{}{"member": "member@example.com", "key": "account.api-acl.manage", "scope": "own"})
	if diags := resourceIAMGrantCreate(ctx, d, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	g := f.grantBody["permissions"].([]interface{})[0].(map[string]interface{})
	if g["scope"] != float64(10) || g["use"] != true || g["delegate"] != false {
		t.Fatalf("grant body: %v", f.grantBody)
	}
	if d.Id() != "501/account.api-acl.manage" || d.Get("scope") != "own" || d.Get("delegate") != false {
		t.Fatalf("state: id=%s %v", d.Id(), d.State())
	}

	d.Set("delegate", true)
	if diags := resourceIAMGrantUpdate(ctx, d, clients); diags.HasError() || d.Get("delegate") != true {
		t.Fatalf("update: %v %v", diags, d.State())
	}

	dup := schema.TestResourceDataRaw(t, resourceIAMGrant().Schema, map[string]interface{}{"member": "501", "key": "account.api-acl.manage", "scope": "own"})
	if diags := resourceIAMGrantCreate(ctx, dup, clients); !diags.HasError() || !strings.Contains(fmt.Sprint(diags), "import it as") {
		t.Fatalf("want an already-granted refusal, got %v", diags)
	}

	role := schema.TestResourceDataRaw(t, resourceIAMGrant().Schema, map[string]interface{}{})
	role.SetId("501/cloud.vpc.read")
	if diags := resourceIAMGrantRead(ctx, role, clients); diags.HasError() || role.Id() != "" {
		t.Fatalf("a permission from a role only is not a grant: id=%q %v", role.Id(), diags)
	}

	if diags := resourceIAMGrantDelete(ctx, d, clients); diags.HasError() {
		t.Fatalf("delete: %v", diags)
	}
	if keys := f.revokeBody["permission_keys"].([]interface{}); len(keys) != 1 || keys[0] != "account.api-acl.manage" {
		t.Fatalf("revoke body: %v", f.revokeBody)
	}
	if diags := resourceIAMGrantRead(ctx, d, clients); diags.HasError() || d.Id() != "" {
		t.Fatalf("read after delete: id=%q %v", d.Id(), diags)
	}
}

func TestIAMDataSources(t *testing.T) {
	_, clients := newFakeIAMClients(t)
	ctx := context.Background()
	tm := schema.TestResourceDataRaw(t, dataSourceIAMTeamMembers().Schema, map[string]interface{}{})
	if diags := dataSourceIAMTeamMembersRead(ctx, tm, clients); diags.HasError() || tm.Get("members.0.email") != "member@example.com" {
		t.Fatalf("team members: %v %v", diags, tm.State())
	}
	cat := schema.TestResourceDataRaw(t, dataSourceIAMPermissionCatalog().Schema, map[string]interface{}{})
	if diags := dataSourceIAMPermissionCatalogRead(ctx, cat, clients); diags.HasError() {
		t.Fatalf("catalog: %v", diags)
	}
	if cat.Get("permissions.0.key") != "access.api-token.manage" || cat.Get("permissions.0.owner_only") != true ||
		cat.Get("baseline.#") != 2 {
		t.Fatalf("catalog: %v", cat.State())
	}
	found := false
	for _, p := range cat.Get("permissions").([]interface{}) {
		pm := p.(map[string]interface{})
		if pm["key"] == "tag.read" {
			found = pm["baseline"] == true
		}
	}
	if !found {
		t.Fatal("baseline flag not set")
	}
}

func mapValue(d *schema.ResourceData, attr, key string) interface{} {
	return d.Get(attr).(map[string]interface{})[key]
}

func fakeAPITime(v interface{}) interface{} {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.UTC().Format("2006-01-02 15:04:05")
}

func TestIAMExpiresAt(t *testing.T) {
	f, clients := newFakeIAMClients(t)
	ctx := context.Background()
	future := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	at := future.Format(time.RFC3339)
	f.roles[60] = &fakeIAMRole{ID: 60, Slug: "tf-net-ops", Name: "Net Ops", ParentID: 3, Rows: map[string]map[string]interface{}{}}

	a := schema.TestResourceDataRaw(t, resourceIAMRoleAssignment().Schema, map[string]interface{}{"member": "501", "role": "60", "expires_at": at})
	if diags := resourceIAMRoleAssignmentCreate(ctx, a, clients); diags.HasError() {
		t.Fatalf("assignment create: %v", diags)
	}
	if f.assignBody["expires_at"] != at {
		t.Fatalf("future expires_at not sent: %v", f.assignBody)
	}
	if a.Get("expires_at") != at {
		t.Fatalf("read-back not normalised to config form: %q", a.Get("expires_at"))
	}

	later := future.Add(24 * time.Hour).Format(time.RFC3339)
	a.Set("expires_at", later)
	if diags := resourceIAMRoleAssignmentUpdate(ctx, a, clients); diags.HasError() {
		t.Fatalf("assignment update: %v", diags)
	}
	if a.Id() != "501/60" || f.assignBody["expires_at"] != later || a.Get("expires_at") != later {
		t.Fatalf("update in place: id=%s body=%v state=%q", a.Id(), f.assignBody, a.Get("expires_at"))
	}

	g := schema.TestResourceDataRaw(t, resourceIAMGrant().Schema, map[string]interface{}{"member": "501", "key": "dns.read", "scope": "account", "expires_at": at})
	if diags := resourceIAMGrantCreate(ctx, g, clients); diags.HasError() {
		t.Fatalf("grant create: %v", diags)
	}
	if p := f.grantBody["permissions"].([]interface{})[0].(map[string]interface{}); p["expires_at"] != at {
		t.Fatalf("grant expires_at not sent: %v", p)
	}
	if g.Get("expires_at") != at {
		t.Fatalf("grant read-back: %q", g.Get("expires_at"))
	}
	g.Set("expires_at", "")
	if diags := resourceIAMGrantUpdate(ctx, g, clients); diags.HasError() || g.Get("expires_at") != "" {
		t.Fatalf("grant clear: %v %q", diags, g.Get("expires_at"))
	}

	offset := future.In(time.FixedZone("x", 7200)).Format(time.RFC3339)
	g.Set("expires_at", offset)
	if diags := resourceIAMGrantUpdate(ctx, g, clients); diags.HasError() {
		t.Fatalf("grant offset update: %v", diags)
	}
	if p := f.grantBody["permissions"].([]interface{})[0].(map[string]interface{}); p["expires_at"] != at || g.Get("expires_at") != offset {
		t.Fatalf("offset not sent as UTC or not kept in config form: sent %v state %q", p["expires_at"], g.Get("expires_at"))
	}
	g.Set("expires_at", "")
	if diags := resourceIAMGrantUpdate(ctx, g, clients); diags.HasError() {
		t.Fatalf("grant clear again: %v", diags)
	}

	suppress := resourceIAMGrant().Schema["expires_at"].DiffSuppressFunc
	if !suppress("expires_at", future.Format("2006-01-02 15:04:05"), at, nil) ||
		!suppress("expires_at", at, future.In(time.FixedZone("x", 3600)).Format(time.RFC3339), nil) ||
		suppress("expires_at", at, later, nil) {
		t.Fatal("expires_at diff suppression")
	}

	past := "2026-01-31T00:00:00Z"
	for name, r := range map[string]*schema.Resource{"grant": resourceIAMGrant(), "assignment": resourceIAMRoleAssignment()} {
		raw := map[string]interface{}{"member": "501", "key": "dns.read", "scope": "account", "role": "60", "expires_at": past}
		if name == "assignment" {
			delete(raw, "key")
			delete(raw, "scope")
		}
		_, err := r.Diff(ctx, nil, terraform.NewResourceConfigRaw(raw), clients)
		if err == nil || !strings.Contains(err.Error(), "expires_at 2026-01-31T00:00:00Z is in the past; remove it or set a future time") {
			t.Errorf("%s: want a past-date refusal, got %v", name, err)
		}
		raw["expires_at"] = at
		if _, err := r.Diff(ctx, nil, terraform.NewResourceConfigRaw(raw), clients); err != nil {
			t.Errorf("%s: future date refused: %v", name, err)
		}
	}
}
