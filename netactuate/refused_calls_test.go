package netactuate

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/netactuate/gona/gona"
)

func TestMetalReadDropsStateOnlyOnNotFound(t *testing.T) {
	if isNotFoundOrUnprocessable(errors.New("got an error response on GET x: code 422 / 422, response: Two factor is required to use this account / ")) {
		t.Fatal("a refusal that is not a not-found must not drop state")
	}
	if !isNotFoundOrUnprocessable(&gona.NotFoundError{StatusCode: 422, Message: "The mbpkgid must be a valid mbpkgid"}) {
		t.Fatal("a not-found must drop state")
	}
}

func TestServerBusyMessages(t *testing.T) {
	for _, msg := range []string{
		"mbpkgid, validate_is_control, Sorry, another job is still processing. Please wait for it to complete.",
		"mbpkgid, validate_is_building",
		"mbpkgid, validate_is_utility",
		"The server has an active custom image creation job and can not currently process this request.",
	} {
		if !serverBusy(errors.New(msg)) {
			t.Errorf("not treated as busy: %s", msg)
		}
	}
	for _, msg := range []string{"The server is locked.", "The server is locked by owner (delete protection enabled)."} {
		if serverBusy(errors.New(msg)) || !serverLocked(errors.New(msg)) {
			t.Errorf("locked message misclassified: %s", msg)
		}
	}
}

func TestFirewallSetVMCreateAdoptsAlreadyAttached(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusUnprocessableEntity)
			w.Write([]byte(`{"result":"error","message":"validation_failed","code":422,"fields":{"mbpkgid":["VM with package ID 7 already attached to the firewall set"]}}`))
			return
		}
		w.Write([]byte(`{"result":"success","code":200,"data":[{"mbpkgid":7,"firewall_set_id":9}]}`))
	}))
	t.Cleanup(srv.Close)
	clients := &ProviderClients{V2: gona.NewClientCustom("k", srv.URL+"/")}
	d := schema.TestResourceDataRaw(t, resourceFirewallSetVM().Schema, map[string]interface{}{"firewall_set_id": 9, "mbpkgid": 7})
	if diags := resourceFirewallSetVMCreate(context.Background(), d, clients); diags.HasError() || d.Id() != "9/7" {
		t.Fatalf("want adoption, got id=%q %v", d.Id(), diags)
	}
}
