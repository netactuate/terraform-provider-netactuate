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

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

// fakeIdentityAPI keeps one federated identity.
type fakeIdentityAPI struct {
	identity map[string]interface{}
	bodies   []map[string]interface{}
	deleted  bool
}

func (f *fakeIdentityAPI) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if f.deleted || (f.identity == nil && r.Method != http.MethodPost) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			w.Write([]byte(`{"result":"error","message":"validation_failed","code":422,"fields":{"id":["The federated identity does not exist"]}}`))
			return
		}
		var body map[string]interface{}
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			json.Unmarshal(b, &body)
			f.bodies = append(f.bodies, body)
		}
		switch r.Method {
		case http.MethodPost:
			f.identity = map[string]interface{}{"id": 7, "public_id": "pub7", "audience": "https://x/api/iam/federation/pub7",
				"status": "active", "enabled": true, "token_type": body["token_type"], "subject": body["subject"]}
			fallthrough
		case http.MethodPut:
			for _, k := range []string{"name", "description", "token_ttl", "inherit_api_acl", "allow_any_ip", "resource_mode", "role_ids"} {
				if v, ok := body[k]; ok {
					f.identity[k] = v
				}
			}
			if v, ok := body["enabled"]; ok {
				f.identity["enabled"] = v
				f.identity["status"] = map[bool]string{true: "active", false: "disabled"}[v.(bool)]
			}
			perms := []map[string]interface{}{}
			if m, ok := body["permissions"].(map[string]interface{}); ok {
				for key, v := range m {
					perms = append(perms, map[string]interface{}{"permission_key": key, "scope": v.(map[string]interface{})["scope"]})
				}
			}
			f.identity["permissions"] = perms
			f.identity["acls"] = body["acls"]
			res := []map[string]interface{}{}
			for _, v := range body["resources"].([]interface{}) {
				m := v.(map[string]interface{})
				res = append(res, map[string]interface{}{"type": m["type"], "resource_id": m["id"]})
			}
			f.identity["resources"] = res
		case http.MethodDelete:
			f.deleted = true
			w.Write([]byte(`{"result":"success","code":200,"data":[]}`))
			return
		}
		b, _ := json.Marshal(map[string]interface{}{"result": "success", "code": 200, "data": f.identity})
		w.Write(b)
	}
}

func newIdentityTest(t *testing.T) (*fakeIdentityAPI, *ProviderClients) {
	f := &fakeIdentityAPI{}
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	return f, &ProviderClients{V2: gona.NewClientCustom("k", srv.URL+"/")}
}

func TestIAMFederatedIdentityLifecycle(t *testing.T) {
	f, clients := newIdentityTest(t)
	r := resourceIAMFederatedIdentity()
	d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{
		"name": "ci", "token_type": "google_id_token", "subject": "123",
		"role_ids":   []interface{}{6},
		"permission": []interface{}{map[string]interface{}{"key": "cloud.server.read", "scope": "account"}},
		"acl":        []interface{}{map[string]interface{}{"cidr": "192.0.2.0/24", "description": "office"}},
		"resource":   []interface{}{map[string]interface{}{"type": "vpc", "id": 5}},
	})

	if diags := r.CreateContext(context.Background(), d, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	create := f.bodies[0]
	if create["token_ttl"] != float64(3600) || create["resource_mode"] != "partial" || create["subject"] != "123" {
		t.Fatalf("create body: %v", create)
	}
	if _, sent := create["enabled"]; sent {
		t.Fatalf("enabled sent on create: %v", create)
	}
	if d.Id() != "7" || d.Get("audience") != "https://x/api/iam/federation/pub7" || d.Get("status") != "active" {
		t.Fatalf("state: id=%s audience=%v", d.Id(), d.Get("audience"))
	}
	perm := d.Get("permission").(*schema.Set).List()[0].(map[string]interface{})
	res := d.Get("resource").(*schema.Set).List()[0].(map[string]interface{})
	if perm["scope"] != "account" || perm["key"] != "cloud.server.read" || res["id"] != 5 || d.Get("acl").(*schema.Set).Len() != 1 {
		t.Fatalf("grants: perm=%v res=%v", perm, res)
	}

	d.Set("acl", nil)
	d.Set("allow_any_ip", true)
	d.Set("enabled", false)
	if diags := r.UpdateContext(context.Background(), d, clients); diags.HasError() {
		t.Fatalf("update: %v", diags)
	}
	update := f.bodies[len(f.bodies)-1]
	if update["name"] != "ci" || update["enabled"] != false || len(update["acls"].([]interface{})) != 0 || update["allow_any_ip"] != true {
		t.Fatalf("update body: %v", update)
	}
	if _, sent := update["subject"]; sent {
		t.Fatalf("subject sent on update: %v", update)
	}
	if d.Get("status") != "disabled" || d.Get("acl").(*schema.Set).Len() != 0 {
		t.Fatalf("after update: status=%v", d.Get("status"))
	}

	if diags := r.DeleteContext(context.Background(), d, clients); diags.HasError() {
		t.Fatalf("delete: %v", diags)
	}
	if diags := r.ReadContext(context.Background(), d, clients); diags.HasError() || d.Id() != "" {
		t.Fatalf("read after delete: id=%q %v", d.Id(), diags)
	}
	d.SetId("7")
	if diags := r.DeleteContext(context.Background(), d, clients); diags.HasError() {
		t.Fatalf("delete of a gone identity: %v", diags)
	}
}

func TestIAMFederatedIdentityCreateDisabled(t *testing.T) {
	f, clients := newIdentityTest(t)
	r := resourceIAMFederatedIdentity()
	d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{
		"name": "ci", "token_type": "google_sa_jwt", "subject": "ci@p.iam.gserviceaccount.com",
		"role_ids": []interface{}{6}, "allow_any_ip": true, "enabled": false,
	})
	if diags := r.CreateContext(context.Background(), d, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	if len(f.bodies) != 2 || f.bodies[1]["enabled"] != false || d.Get("status") != "disabled" {
		t.Fatalf("bodies=%v status=%v", f.bodies, d.Get("status"))
	}
}

func TestIAMFederatedIdentityValidation(t *testing.T) {
	for cidr, ok := range map[string]bool{"192.0.2.0/24": true, "192.0.2.5/24": false, "2001:db8::/32": true, "192.0.2.5": false} {
		_, errs := validateCanonicalCIDR(cidr, "cidr")
		if ok != (len(errs) == 0) {
			t.Fatalf("%s: %v", cidr, errs)
		}
	}
	if _, errs := validateFederatedIdentitySubject("CI@p.iam.gserviceaccount.com", "subject"); len(errs) == 0 {
		t.Fatal("upper case subject accepted")
	}
	r := resourceIAMFederatedIdentity()
	if !r.Schema["token_type"].ForceNew || !r.Schema["subject"].ForceNew || r.Schema["name"].ForceNew {
		t.Fatal("ForceNew")
	}
}

func TestIAMRolesDataSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/iam/roles") {
			t.Fatalf("path %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"result":"success","code":200,"data":[{"id":6,"slug":"viewer","name":"Viewer","is_system":true,"assignable":true}],"meta":{"pages":{"last":1}}}`)
	}))
	t.Cleanup(srv.Close)
	d := schema.TestResourceDataRaw(t, dataSourceIAMRoles().Schema, map[string]interface{}{})
	if diags := dataSourceIAMRolesRead(context.Background(), d, &ProviderClients{V2: gona.NewClientCustom("k", srv.URL+"/")}); diags.HasError() {
		t.Fatal(diags)
	}
	if d.Get("roles.0.slug") != "viewer" || d.Get("roles.0.id") != 6 || d.Id() != "iam-roles" {
		t.Fatalf("roles: %v", d.Get("roles"))
	}
}

func TestIAMFederatedIdentityStatusUnknownWhenEnabledChanges(t *testing.T) {
	state := &terraform.InstanceState{ID: "4", Attributes: map[string]string{
		"id": "4", "name": "n", "token_type": "google_id_token", "subject": "1",
		"enabled": "true", "status": "active", "allow_any_ip": "true",
	}}
	for _, tc := range []struct {
		enabled bool
		unknown bool
	}{{false, true}, {true, false}} {
		cfg := terraform.NewResourceConfigRaw(map[string]interface{}{
			"name": "n", "token_type": "google_id_token", "subject": "1", "enabled": tc.enabled, "allow_any_ip": true,
		})
		diff, err := resourceIAMFederatedIdentity().Diff(context.Background(), state, cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := diff != nil && diff.Attributes["status"] != nil && diff.Attributes["status"].NewComputed
		if got != tc.unknown {
			t.Fatalf("enabled=%v: status unknown=%v", tc.enabled, got)
		}
	}
}

func TestIAMFederatedIdentityIPPolicyAtPlan(t *testing.T) {
	base := func(extra map[string]interface{}) map[string]interface{} {
		c := map[string]interface{}{"name": "n", "token_type": "google_id_token", "subject": "1"}
		for k, v := range extra {
			c[k] = v
		}
		return c
	}
	acl := []interface{}{map[string]interface{}{"cidr": "192.0.2.10/32"}}
	cases := []struct {
		name    string
		cfg     map[string]interface{}
		wantErr string
	}{
		{"none", base(nil), "set where issued tokens can be used from"},
		{"inherit false only", base(map[string]interface{}{"inherit_api_acl": false}), "set where issued tokens can be used from"},
		{"any ip with acl", base(map[string]interface{}{"allow_any_ip": true, "acl": acl}), "cannot be combined"},
		{"any ip with inherit", base(map[string]interface{}{"allow_any_ip": true, "inherit_api_acl": true}), "cannot be combined"},
		{"acl", base(map[string]interface{}{"acl": acl}), ""},
		{"acl and any ip false", base(map[string]interface{}{"acl": acl, "allow_any_ip": false}), ""},
		{"inherit", base(map[string]interface{}{"inherit_api_acl": true}), ""},
		{"acl and inherit", base(map[string]interface{}{"acl": acl, "inherit_api_acl": true}), ""},
		{"any ip", base(map[string]interface{}{"allow_any_ip": true}), ""},
	}
	for _, tc := range cases {
		_, err := resourceIAMFederatedIdentity().Diff(context.Background(), nil, terraform.NewResourceConfigRaw(tc.cfg), nil)
		if tc.wantErr == "" && err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Fatalf("%s: want %q, got %v", tc.name, tc.wantErr, err)
		}
	}
}

func TestIAMFederatedIdentityReadsLastExchange(t *testing.T) {
	f, clients := newIdentityTest(t)
	ctx := context.Background()
	d := schema.TestResourceDataRaw(t, resourceIAMFederatedIdentity().Schema, map[string]interface{}{
		"name": "n", "token_type": "google_id_token", "subject": "1", "allow_any_ip": true,
		"permission": []interface{}{map[string]interface{}{"key": "dns.read"}},
	})
	if diags := resourceIAMFederatedIdentityCreate(ctx, d, clients); diags.HasError() {
		t.Fatalf("create: %v", diags)
	}
	if n := d.Get("last_exchange.#").(int); n != 0 {
		t.Fatalf("no exchange yet, got %d", n)
	}

	f.identity["last_exchange"] = map[string]interface{}{"result": "denied", "reason": "subject_mismatch",
		"reason_message": "The token was issued to another service account", "ip": "192.0.2.10", "created": "2026-11-23 18:00:00"}
	if diags := resourceIAMFederatedIdentityRead(ctx, d, clients); diags.HasError() {
		t.Fatalf("read: %v", diags)
	}
	if d.Get("last_exchange.0.reason") != "subject_mismatch" || d.Get("last_exchange.0.reason_message") != "The token was issued to another service account" ||
		d.Get("last_exchange.0.result") != "denied" || d.Get("last_exchange.0.ip") != "192.0.2.10" {
		t.Fatalf("last_exchange: %v", d.Get("last_exchange"))
	}
}
