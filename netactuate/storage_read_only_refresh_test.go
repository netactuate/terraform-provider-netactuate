package netactuate

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

// storageReadCase describes one storage resource and the credentials object its detail route
// returns to a token that may manage it and to a token that may only read it.
type storageReadCase struct {
	name     string
	resource func() *schema.Resource
	path     string
	idKey    string
	apiID    string
	full     string
	readOnly string
	// values is what the full answer leaves in state.
	values map[string]string
	// withheld lists the attributes the read only answer leaves out.
	withheld   []string
	permission string
}

func storageReadCases() []storageReadCase {
	return []storageReadCase{
		{
			name: "netactuate_storage_block_namespace", resource: resourceStorageBlockNamespace,
			path: "/storage/block-namespaces", idKey: "block_namespace_id", apiID: "blockNamespaceId",
			full:     `{"endpoints":["192.0.2.1:6789"],"userKey":"example-user","secretKey":"example-secret","pool":"example-pool","namespace":"example-ns","clusterId":"example-cluster"}`,
			readOnly: `{"endpoints":["192.0.2.1:6789"],"pool":"example-pool","namespace":"example-ns"}`,
			values: map[string]string{"endpoints.0": "192.0.2.1:6789", "user_key": "example-user", "secret_key": "example-secret",
				"storage_pool": "example-pool", "storage_namespace": "example-ns", "storage_cluster_id": "example-cluster"},
			withheld: []string{"secret_key", "storage_cluster_id", "user_key"}, permission: "storage.block.manage",
		},
		{
			name: "netactuate_storage_block_volume", resource: resourceStorageBlockVolume,
			path: "/storage/block-volumes", idKey: "block_volume_id", apiID: "blockVolumeId",
			full:     `{"endpoints":["192.0.2.1:6789"],"userKey":"example-user","secretKey":"example-secret","pool":"example-pool","namespace":"example-ns","clusterId":"example-cluster","imageName":"example-image"}`,
			readOnly: `{"endpoints":["192.0.2.1:6789"],"pool":"example-pool","namespace":"example-ns","imageName":"example-image"}`,
			values: map[string]string{"endpoints.0": "192.0.2.1:6789", "user_key": "example-user", "secret_key": "example-secret",
				"storage_pool": "example-pool", "storage_namespace": "example-ns", "storage_cluster_id": "example-cluster", "image_name": "example-image"},
			// The platform does not return a cluster ID for a volume, so its absence is no reason to warn.
			withheld: []string{"secret_key", "user_key"}, permission: "storage.block.manage",
		},
		{
			name: "netactuate_storage_bucket", resource: resourceStorageBucket,
			path: "/storage/buckets", idKey: "bucket_id", apiID: "bucketId",
			full:     `{"endpoints":["s3.example.com"],"accessKey":"example-access","secretKey":"example-secret","userKey":"example-user"}`,
			readOnly: `{"endpoints":["s3.example.com"]}`,
			values: map[string]string{"endpoints.0": "s3.example.com", "access_key": "example-access",
				"secret_key": "example-secret", "user_key": "example-user"},
			withheld: []string{"access_key", "secret_key"}, permission: "storage.bucket.manage",
		},
		{
			name: "netactuate_storage_object_store", resource: resourceStorageObjectStore,
			path: "/storage/object-stores", idKey: "object_store_id", apiID: "objectStoreId",
			full:     `{"endpoints":["s3.example.com"],"accessKey":"example-access","secretKey":"example-secret","userKey":"example-user"}`,
			readOnly: `{"endpoints":["s3.example.com"]}`,
			values: map[string]string{"endpoints.0": "s3.example.com", "access_key": "example-access",
				"secret_key": "example-secret", "user_key": "example-user"},
			withheld: []string{"access_key", "secret_key"}, permission: "storage.bucket.manage",
		},
	}
}

func eachStorageRead(t *testing.T, run func(t *testing.T, tc storageReadCase, api *storageReadAPI, clients *ProviderClients)) {
	for _, tc := range storageReadCases() {
		t.Run(tc.name, func(t *testing.T) {
			api := &storageReadAPI{tc: tc, credentials: tc.full}
			srv := httptest.NewServer(api)
			t.Cleanup(srv.Close)
			run(t, tc, api, &ProviderClients{V3: gona.NewV3Client("k", srv.URL)})
		})
	}
}

// storageReadAPI answers the create and detail routes of one storage resource with ID 42.
type storageReadAPI struct {
	tc          storageReadCase
	mu          sync.Mutex
	credentials string // the JSON value; empty leaves the credentials object out
	status      int
}

func (a *storageReadAPI) set(credentials string, status int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.credentials, a.status = credentials, status
}

func (a *storageReadAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && r.URL.Path == a.tc.path:
		fmt.Fprintf(w, `{"code":200,"data":{%q:42,"details":{"ready":true}}}`, a.tc.apiID)
	case r.Method == http.MethodGet && r.URL.Path == a.tc.path+"/42":
		if a.status != 0 {
			w.WriteHeader(a.status)
			fmt.Fprintf(w, `{"code":%d,"message":"refused"}`, a.status)
			return
		}
		credentials := ""
		if a.credentials != "" {
			credentials = `"credentials":` + a.credentials + `,`
		}
		fmt.Fprintf(w, `{"code":200,"data":{%s"metadata":{%q:42,"label":"example","ready":true,"assignedOn":"2026-01-01T00:00:00Z",
			"location":{"id":3,"name":"Example"},"capacity":{"totalGB":10,"requestedGB":10,"autoscaling":false}}}}`, credentials, a.tc.apiID)
	default:
		http.NotFound(w, r)
	}
}

func refreshStorage(t *testing.T, tc storageReadCase, state *terraform.InstanceState, clients *ProviderClients) (*terraform.InstanceState, diag.Diagnostics) {
	t.Helper()
	next, diags := tc.resource().RefreshWithoutUpgrade(context.Background(), state, clients)
	if diags.HasError() {
		t.Fatalf("refresh: %v", diags)
	}
	return next, diags
}

func wantStorageValues(t *testing.T, state *terraform.InstanceState, want map[string]string) {
	t.Helper()
	if state == nil {
		t.Fatal("the resource left state")
	}
	for key, value := range want {
		if got := state.Attributes[key]; got != value {
			t.Errorf("%s = %q, want %q", key, got, value)
		}
	}
}

// wantStorageWarning checks for exactly one warning that names each withheld attribute, the
// permission that shows them, and nothing the platform did return.
func wantStorageWarning(t *testing.T, tc storageReadCase, diags diag.Diagnostics) {
	t.Helper()
	if len(diags) != 1 || diags[0].Severity != diag.Warning {
		t.Fatalf("diagnostics = %+v, want one warning", diags)
	}
	list := strings.Join(tc.withheld, ", ")
	if !strings.Contains(diags[0].Detail, "without "+list+".") {
		t.Errorf("detail %q does not list exactly %q", diags[0].Detail, list)
	}
	if !strings.Contains(diags[0].Detail, tc.permission) {
		t.Errorf("detail %q does not name %s", diags[0].Detail, tc.permission)
	}
}

// A refresh with a token that may only read storage keeps every stored value, stays silent, and
// leaves an empty plan for the resource and for a secret built from each value.
func TestStorageRefreshKeepsValuesWithheldFromReadOnlyToken(t *testing.T) {
	eachStorageRead(t, func(t *testing.T, tc storageReadCase, api *storageReadAPI, clients *ProviderClients) {
		created := &terraform.InstanceState{ID: "42", Attributes: map[string]string{"id": "42"}}
		if _, ok := tc.resource().Schema["enable_auto_scaling"]; ok {
			created.Attributes["enable_auto_scaling"] = "false" // the schema default, stored at create
		}
		state, diags := refreshStorage(t, tc, created, clients)
		if len(diags) != 0 {
			t.Fatalf("full answer gave diagnostics: %+v", diags)
		}
		wantStorageValues(t, state, tc.values)

		for name, credentials := range map[string]string{"read only": tc.readOnly, "empty": `{}`, "null": `null`, "absent": ""} {
			api.set(credentials, 0)
			next, diags := refreshStorage(t, tc, state, clients)
			if len(diags) != 0 {
				t.Errorf("%s credentials: diagnostics on a later refresh: %+v", name, diags)
			}
			wantStorageValues(t, next, tc.values)
			if !reflect.DeepEqual(next.Attributes, state.Attributes) {
				t.Errorf("%s credentials changed state:\n got %v\nwant %v", name, next.Attributes, state.Attributes)
			}

			config := terraform.NewResourceConfigRaw(map[string]interface{}{"label": "example", "location_id": 3, "capacity": 10})
			if diff, err := tc.resource().Diff(context.Background(), next, config, clients); err != nil {
				t.Fatal(err)
			} else if diff != nil && !diff.Empty() {
				t.Errorf("%s credentials: plan is not empty: %v", name, diff)
			}
			for key, value := range tc.values {
				secret := &terraform.InstanceState{ID: "7", Attributes: map[string]string{
					"id": "7", "secret_list_id": "1", "secret_key": key, "secret_value": value}}
				config := terraform.NewResourceConfigRaw(map[string]interface{}{
					"secret_list_id": 1, "secret_key": key, "secret_value": next.Attributes[key]})
				if diff, err := resourceSecretListValue().Diff(context.Background(), secret, config, clients); err != nil {
					t.Fatal(err)
				} else if diff != nil && !diff.Empty() {
					t.Errorf("%s credentials: secret built from %s has a change", name, key)
				}
			}
		}
	})
}

// A value the API does return is written, also when it differs from the stored one.
func TestStorageRefreshWritesChangedValues(t *testing.T) {
	eachStorageRead(t, func(t *testing.T, tc storageReadCase, api *storageReadAPI, clients *ProviderClients) {
		state, _ := refreshStorage(t, tc, &terraform.InstanceState{ID: "42"}, clients)
		changed := map[string]string{}
		for key, value := range tc.values {
			changed[key] = strings.NewReplacer("example", "changed", "192.0.2.1", "192.0.2.9").Replace(value)
		}
		api.set(strings.NewReplacer("example", "changed", "192.0.2.1", "192.0.2.9").Replace(tc.full), 0)
		next, diags := refreshStorage(t, tc, state, clients)
		if len(diags) != 0 {
			t.Errorf("diagnostics: %+v", diags)
		}
		wantStorageValues(t, next, changed)
	})
}

// The first read with a read only token, as an import does, warns once. Later reads are silent,
// and a token that may see the values fills them in.
func TestStorageImportWithReadOnlyTokenWarnsOnce(t *testing.T) {
	eachStorageRead(t, func(t *testing.T, tc storageReadCase, api *storageReadAPI, clients *ProviderClients) {
		for _, credentials := range []string{`{}`, `null`, "", tc.readOnly} {
			api.set(credentials, 0)
			_, diags := refreshStorage(t, tc, &terraform.InstanceState{ID: "42"}, clients)
			wantStorageWarning(t, tc, diags)
		}

		state, _ := refreshStorage(t, tc, &terraform.InstanceState{ID: "42"}, clients)
		for _, key := range tc.withheld {
			if got := state.Attributes[key]; got != "" {
				t.Errorf("%s = %q, want it empty", key, got)
			}
		}
		state, diags := refreshStorage(t, tc, state, clients)
		if len(diags) != 0 {
			t.Errorf("second read repeats the warning: %+v", diags)
		}

		api.set(tc.full, 0)
		state, diags = refreshStorage(t, tc, state, clients)
		if len(diags) != 0 {
			t.Errorf("diagnostics: %+v", diags)
		}
		wantStorageValues(t, state, tc.values)
	})
}

func TestStorageCreateWithoutCredentialsWarnsOnce(t *testing.T) {
	eachStorageRead(t, func(t *testing.T, tc storageReadCase, api *storageReadAPI, clients *ProviderClients) {
		create := func() (*schema.ResourceData, diag.Diagnostics) {
			d := schema.TestResourceDataRaw(t, tc.resource().Schema, map[string]interface{}{"label": "example", "location_id": 3, "capacity": 10})
			return d, tc.resource().CreateContext(context.Background(), d, clients)
		}
		if _, diags := create(); len(diags) != 0 {
			t.Fatalf("create with a full answer: %+v", diags)
		}

		api.set(tc.readOnly, 0)
		d, diags := create()
		if d.Id() != "42" || d.Get(tc.idKey).(int) != 42 {
			t.Errorf("id = %q, %s = %v, want 42", d.Id(), tc.idKey, d.Get(tc.idKey))
		}
		wantStorageWarning(t, tc, diags)
	})
}

// Only a 404 removes the resource from state. A refused read is an error and keeps it.
func TestStorageRefreshRemovesDeletedResourceOnly(t *testing.T) {
	eachStorageRead(t, func(t *testing.T, tc storageReadCase, api *storageReadAPI, clients *ProviderClients) {
		state, _ := refreshStorage(t, tc, &terraform.InstanceState{ID: "42"}, clients)

		api.set("", http.StatusForbidden)
		if next, diags := tc.resource().RefreshWithoutUpgrade(context.Background(), state, clients); !diags.HasError() {
			t.Error("a refused read gave no error")
		} else {
			wantStorageValues(t, next, tc.values)
		}

		api.set("", http.StatusNotFound)
		next, diags := refreshStorage(t, tc, state, clients)
		if next != nil && next.ID != "" {
			t.Errorf("a deleted resource stays in state: %v", next)
		}
		if len(diags) != 0 {
			t.Errorf("diagnostics: %+v", diags)
		}
	})
}
