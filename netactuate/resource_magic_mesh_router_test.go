package netactuate

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

const (
	meshJoinConfirmMessage  = "This router uses AS 64999. Joining MagicMesh changes it to AS 65432 and resets its router ID. Confirm to continue."
	meshJoinCustomerMessage = "This router's BGP uses AS 64999 with customer sessions. Move customer BGP to another VRF or remove those neighbors first."
)

// fakeMeshRouterServer serves a router's config, mesh 22 and the join POST, and records each request.
type fakeMeshRouterServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
}

func newFakeMeshRouterServer(t *testing.T, members []int, joinStatus int, joinBody string, posted chan<- []byte) *fakeMeshRouterServer {
	t.Helper()
	f := &fakeMeshRouterServer{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/config"):
			w.Write([]byte(`{"code":200,"data":{"defaultVrfId":900,"vrf":{"900":{"vrfId":900,"name":"default"}}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/cloud-routing/meshes/22/routers":
			items := make([]string, 0, len(members))
			for _, id := range members {
				items = append(items, `{"routerId":`+strconv.Itoa(id)+`}`)
			}
			w.Write([]byte(`{"code":200,"data":{"meta":{"limit":1000,"offset":0,"total":` + strconv.Itoa(len(members)) + `},"data":[` + strings.Join(items, ",") + `]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/cloud-routing/meshes/22/routers":
			body, _ := io.ReadAll(r.Body)
			if posted != nil {
				posted <- body
			}
			w.WriteHeader(joinStatus)
			w.Write([]byte(joinBody))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeMeshRouterServer) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func meshRouterState(routerID string) map[string]string {
	return map[string]string{
		"id":        "22/" + routerID,
		"mesh_id":   "22",
		"router_id": routerID,
	}
}

func meshRouterDiff(t *testing.T, srv *fakeMeshRouterServer, prior map[string]string, rawConfig map[string]interface{}) *terraform.InstanceDiff {
	t.Helper()
	priorState := &terraform.InstanceState{ID: prior["id"], Attributes: prior}
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}
	diff, err := resourceMagicMeshRouter().Diff(context.Background(), priorState, terraform.NewResourceConfigRaw(rawConfig), clients)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	return diff
}

// confirm_asn_change doesn't force a replacement and isn't read back.
func TestMagicMeshRouterConfirmAsnChangeSchema(t *testing.T) {
	sch, ok := resourceMagicMeshRouter().Schema["confirm_asn_change"]
	if !ok {
		t.Fatal("confirm_asn_change is missing")
	}
	if sch.Type != schema.TypeBool || !sch.Optional {
		t.Fatalf("confirm_asn_change must be an Optional bool, got type %v optional %v", sch.Type, sch.Optional)
	}
	if sch.ForceNew {
		t.Fatal("confirm_asn_change must not be ForceNew: adding or removing it would leave and rejoin the mesh")
	}
	if sch.Default != nil {
		t.Fatalf("confirm_asn_change must have no Default (existing state would plan it), got %v", sch.Default)
	}
	if sch.Computed {
		t.Fatal("confirm_asn_change must not be Computed: the API never returns it")
	}
	if sch.Description == "" {
		t.Fatal("confirm_asn_change needs a Description")
	}
}

func TestMagicMeshRouterExistingStatePlansEmpty(t *testing.T) {
	srv := newFakeMeshRouterServer(t, []int{110}, http.StatusOK, `{"code":200,"data":{}}`, nil)
	diff := meshRouterDiff(t, srv, meshRouterState("110"), map[string]interface{}{"mesh_id": 22, "router_id": 110})
	if diff != nil && (diff.RequiresNew() || len(diff.Attributes) > 0) {
		t.Fatalf("expected an empty diff, got RequiresNew=%v attrs=%v", diff.RequiresNew(), diff.Attributes)
	}
}

func TestMagicMeshRouterAddingConfirmIsInPlace(t *testing.T) {
	srv := newFakeMeshRouterServer(t, []int{110}, http.StatusOK, `{"code":200,"data":{}}`, nil)
	diff := meshRouterDiff(t, srv, meshRouterState("110"), map[string]interface{}{"mesh_id": 22, "router_id": 110, "confirm_asn_change": true})
	if diff == nil {
		t.Fatal("expected a diff for confirm_asn_change")
	}
	if diff.RequiresNew() {
		t.Fatalf("adding confirm_asn_change must not replace the membership, got attrs=%v", diff.Attributes)
	}
	attr, ok := diff.Attributes["confirm_asn_change"]
	if !ok || attr.New != "true" || attr.RequiresNew {
		t.Fatalf("expected an in-place confirm_asn_change -> true, got %v", diff.Attributes)
	}
	if len(diff.Attributes) != 1 {
		t.Fatalf("expected only confirm_asn_change to change, got %v", diff.Attributes)
	}

	prior := meshRouterState("110")
	prior["confirm_asn_change"] = "true"
	diff = meshRouterDiff(t, srv, prior, map[string]interface{}{"mesh_id": 22, "router_id": 110})
	if diff == nil || diff.RequiresNew() {
		t.Fatalf("removing confirm_asn_change must be an in-place update, got %v", diff)
	}
}

func waitForMeshJoinPost(t *testing.T, posted <-chan []byte) []byte {
	t.Helper()
	select {
	case body := <-posted:
		return body
	case <-time.After(10 * time.Second):
		t.Fatal("no join POST")
		return nil
	}
}

// Create sends confirmAsnChange only when it is true.
func TestMagicMeshRouterCreateSendsConfirmOnlyWhenTrue(t *testing.T) {
	for _, tc := range []struct {
		name     string
		routerID int
		confirm  interface{}
		want     string
	}{
		{"unset", 994101, nil, `{"routerId":994101}`},
		{"false", 994102, false, `{"routerId":994102}`},
		{"true", 994103, true, `{"routerId":994103,"confirmAsnChange":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posted := make(chan []byte, 1)
			srv := newFakeMeshRouterServer(t, []int{tc.routerID}, http.StatusOK, `{"code":200,"data":{}}`, posted)
			clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

			cfg := map[string]interface{}{"mesh_id": 22, "router_id": tc.routerID}
			if tc.confirm != nil {
				cfg["confirm_asn_change"] = tc.confirm
			}
			r := resourceMagicMeshRouter()
			d := schema.TestResourceDataRaw(t, r.Schema, cfg)
			go resourceMagicMeshRouterCreate(context.Background(), d, clients)

			if body := string(waitForMeshJoinPost(t, posted)); body != tc.want {
				t.Fatalf("body = %s, want %s", body, tc.want)
			}
		})
	}
}

// A join conflict that confirm_asn_change can resolve gets a hint naming it.
func TestMagicMeshRouterCreateConflictHint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		routerID int
		message  string
		wantHint bool
	}{
		{"confirm", 994201, meshJoinConfirmMessage, true},
		{"customer sessions", 994202, meshJoinCustomerMessage, false},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := newFakeMeshRouterServer(t, nil, http.StatusConflict, `{"code":409,"message":"`+tc.message+`"}`, nil)
			clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

			r := resourceMagicMeshRouter()
			d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{"mesh_id": 22, "router_id": tc.routerID})
			done := make(chan diag.Diagnostics, 1)
			go func() { done <- resourceMagicMeshRouterCreate(context.Background(), d, clients) }()

			var diags diag.Diagnostics
			select {
			case diags = <-done:
			case <-time.After(routerQueryDelay + 30*time.Second):
				t.Fatal("Create did not return")
			}
			if !diags.HasError() {
				t.Fatal("want an error")
			}
			if d.Id() != "" {
				t.Fatalf("a refused join must not set an id, got %q", d.Id())
			}
			summary := diags[0].Summary
			if !strings.Contains(summary, tc.message) {
				t.Fatalf("error = %q, want the API's message", summary)
			}
			hasHint := strings.Contains(summary, "confirm_asn_change = true") && strings.Contains(summary, `local_asn = "65432"`)
			if hasHint != tc.wantHint {
				t.Fatalf("hint present = %v, want %v; error = %q", hasHint, tc.wantHint, summary)
			}
		})
	}
}

// Update makes no API call and Read keeps the configured value.
func TestMagicMeshRouterUpdateOnlyReads(t *testing.T) {
	srv := newFakeMeshRouterServer(t, []int{110}, http.StatusOK, `{"code":200,"data":{}}`, nil)
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)}

	r := resourceMagicMeshRouter()
	d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{"mesh_id": 22, "router_id": 110, "confirm_asn_change": true})
	d.SetId("22/110")

	done := make(chan diag.Diagnostics, 1)
	go func() { done <- r.UpdateContext(context.Background(), d, clients) }()
	select {
	case diags := <-done:
		if diags.HasError() {
			t.Fatalf("Update: %v", diags)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Update did not return (it must not take the router lock)")
	}

	for _, req := range srv.recorded() {
		if !strings.HasPrefix(req, http.MethodGet+" ") {
			t.Fatalf("Update must not write to the API, got %v", srv.recorded())
		}
	}
	if d.Id() != "22/110" {
		t.Fatalf("id = %q, want 22/110", d.Id())
	}
	if !d.Get("confirm_asn_change").(bool) {
		t.Fatal("Read must keep the configured confirm_asn_change")
	}
}

func TestMagicMeshRouterImportLeavesConfirmNull(t *testing.T) {
	r := resourceMagicMeshRouter()
	d := r.TestResourceData()
	d.SetId("22/110")
	if _, err := resourceMagicMeshRouterImport(context.Background(), d, nil); err != nil {
		t.Fatalf("import: %v", err)
	}
	state := d.State()
	if _, ok := state.Attributes["confirm_asn_change"]; ok {
		t.Fatalf("import must not set confirm_asn_change, got %v", state.Attributes)
	}
}

// Read drops the membership only when the mesh or router is gone.
func TestMagicMeshRouterReadDropsOnlyOnNotFound(t *testing.T) {
	cases := map[string]struct {
		status   int
		body     string
		wantErr  bool
		wantGone bool
	}{
		"server error": {http.StatusInternalServerError, `{"code":500,"message":"Internal server error"}`, true, false},
		"mesh gone":    {http.StatusNotFound, `{"code":404,"message":"The magic mesh does not exist."}`, false, true},
		"not listed":   {http.StatusOK, `{"code":200,"data":[{"routerId":109}]}`, false, true},
		"listed":       {http.StatusOK, `{"code":200,"data":[{"routerId":110}]}`, false, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			d := resourceMagicMeshRouter().TestResourceData()
			d.SetId("22/110")
			diags := resourceMagicMeshRouterRead(context.Background(), d, &ProviderClients{V3: gona.NewV3Client("test-key", srv.URL)})
			if diags.HasError() != tc.wantErr {
				t.Fatalf("error = %v, want error %v", diags, tc.wantErr)
			}
			if (d.Id() == "") != tc.wantGone {
				t.Fatalf("id = %q, want gone %v", d.Id(), tc.wantGone)
			}
		})
	}
}
