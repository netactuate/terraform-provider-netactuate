package netactuate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/netactuate/gona/gona"
)

func TestServerNICCreateAdoptsAlreadyAssignedNIC(t *testing.T) {
	for name, tc := range map[string]struct {
		refusal string
		wantErr string
	}{
		"already assigned": {`{"result":"error","message":"This network interface is already assigned to the server","data":null,"code":422}`, ""},
		"wrong location":   {`{"result":"error","message":"This VLAN is not assigned to the location of the server. Please contact support","data":null,"code":422}`, "not assigned to the location"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusUnprocessableEntity)
				w.Write([]byte(tc.refusal))
				return
			}
			w.Write([]byte(`{"result":"success","code":200,"data":[{"nic_id":31,"mbpkgid":7,"customer_vlan_id":5,"attach_order":1}]}`))
		}))
		clients := &ProviderClients{V2: gona.NewClientCustom("k", srv.URL+"/")}
		d := schema.TestResourceDataRaw(t, resourceServerNIC().Schema, map[string]interface{}{"mbpkgid": 7, "customer_vlan_id": 5})
		diags := resourceServerNICCreate(context.Background(), d, clients)
		srv.Close()
		if tc.wantErr == "" {
			if diags.HasError() || d.Id() != "7/31" {
				t.Fatalf("%s: want adoption of NIC 31, got id=%q %v", name, d.Id(), diags)
			}
			continue
		}
		if !diags.HasError() || !strings.Contains(diags[0].Summary, tc.wantErr) {
			t.Fatalf("%s: want error containing %q, got %v", name, tc.wantErr, diags)
		}
	}
}
