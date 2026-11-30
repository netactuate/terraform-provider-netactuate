package netactuate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/netactuate/gona/gona"
)

func deleteFake(t *testing.T, status int, body string) *ProviderClients {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &ProviderClients{V3: gona.NewV3Client("k", srv.URL)}
}

func TestMagicMeshRouterDeleteAlreadyGone(t *testing.T) {
	delay := routerQueryDelay
	routerQueryDelay = 0
	t.Cleanup(func() { routerQueryDelay = delay })
	for name, resp := range map[string]struct {
		status int
		body   string
	}{
		"not assigned": {400, `{"code":400,"errors":["Your request is not valid."],"error_details":{"bad_values":{"routerId":"The cloud router is not assigned to the mesh."}}}`},
		"mesh gone":    {404, `{"code":404,"message":"The magic mesh does not exist."}`},
	} {
		d := resourceMagicMeshRouter().TestResourceData()
		d.SetId("5/996501")
		if diags := resourceMagicMeshRouterDelete(context.Background(), d, deleteFake(t, resp.status, resp.body)); diags.HasError() {
			t.Errorf("%s: %v", name, diags)
		}
	}
}

func TestMagicMeshDeleteRefusalIsReturned(t *testing.T) {
	d := resourceMagicMesh().TestResourceData()
	d.SetId("5")
	diags := resourceMagicMeshDelete(context.Background(), d, deleteFake(t, 400, `{"code":400,"error_details":{"bad_values":{"meshId":"The mesh has 2 cloud routers still assigned to it and cannot be deleted."}}}`))
	if !diags.HasError() {
		t.Fatal("want the API's refusal")
	}
	d.SetId("6")
	if diags := resourceMagicMeshDelete(context.Background(), d, deleteFake(t, 404, `{"code":404,"message":"The magic mesh does not exist."}`)); diags.HasError() {
		t.Fatalf("gone mesh: %v", diags)
	}
}

func TestRouterNTPDeleteReturnsRealErrors(t *testing.T) {
	delay := routerQueryDelay
	routerQueryDelay = 0
	t.Cleanup(func() { routerQueryDelay = delay })
	d := resourceRouterNTP().TestResourceData()
	d.SetId("996502")
	if diags := resourceRouterNTPDelete(context.Background(), d, deleteFake(t, 400, `{"code":400,"errors":["The cloud router could not be read right now. Please retry."]}`)); !diags.HasError() {
		t.Fatal("want the error")
	}
	if diags := resourceRouterNTPDelete(context.Background(), d, deleteFake(t, 404, `{"code":404,"message":"The cloud router does not exist."}`)); diags.HasError() {
		t.Fatalf("gone router: %v", diags)
	}
}
