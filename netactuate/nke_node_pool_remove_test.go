package netactuate

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/netactuate/gona/gona"
)

// PUT size only records a target on the platform, so scale-down and pool
// delete must go through the per-node remove route (found live on eng1,
// Q22). This checks which nodes get a remove call.
func TestRemoveNKEPoolNodes(t *testing.T) {
	var mu sync.Mutex
	var removed []int
	workers := `[
		{"workerNodeId":257,"poolId":71,"deleteScheduled":false},
		{"workerNodeId":258,"poolId":72,"deleteScheduled":false},
		{"workerNodeId":260,"poolId":72,"deleteScheduled":false},
		{"workerNodeId":261,"poolId":72,"deleteScheduled":true}
	]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/nke/clusters/122/worker-nodes":
			w.Write([]byte(`{"code":200,"data":{"meta":{"total":4,"offset":0,"limit":100},"data":` + workers + `}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/nke/clusters/122/worker-nodes/"):
			var id int
			fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/nke/clusters/122/worker-nodes/"), "%d", &id)
			w.Write([]byte(fmt.Sprintf(`{"code":200,"data":{"workerNodeId":%d,"poolId":72}}`, id)))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/remove"):
			var id int
			fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/nke/clusters/122/worker-nodes/"), "%d/remove", &id)
			mu.Lock()
			removed = append(removed, id)
			mu.Unlock()
			w.Write([]byte(`{"code":200,"data":{}}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	c := gona.NewV3Client("k", srv.URL+"/")

	if err := removeNKEPoolNodes(c, 122, 72, 1); err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0] != 260 {
		t.Fatalf("scale down by one: want [260], got %v", removed)
	}

	removed = nil
	if err := removeNKEPoolNodes(c, 122, 72, -1); err != nil {
		t.Fatal(err)
	}
	sort.Ints(removed)
	if len(removed) != 2 || removed[0] != 258 || removed[1] != 260 {
		t.Fatalf("drain: want [258 260] (not the default pool node, not the scheduled one), got %v", removed)
	}
}

// Provider #63 review: a lower desired_nodes must be counted from nodes not
// already scheduled for deletion. The pool's nodes.total still counts them and
// its nodes.deleting lags the remove call (vapi3 raises only the cluster
// counter), so a retry after a timeout or a second lower target while earlier
// deletes are pending must not remove extra workers.
func TestApplyNKENodePoolScaleDownWithPendingDeletes(t *testing.T) {
	cases := []struct {
		name        string
		desired     int
		wantRemoved int
		wantSize    bool
	}{
		// 5 to 3 already asked (258, 259 scheduled), now 3 to 2: one more.
		{"second lower target", 2, 1, false},
		// 5 to 3 timed out and is retried: nothing more to remove.
		{"retry of the same target", 3, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var removed []int
			sized := false
			workers := `[
				{"workerNodeId":256,"poolId":71,"deleteScheduled":false},
				{"workerNodeId":258,"poolId":72,"deleteScheduled":true},
				{"workerNodeId":259,"poolId":72,"deleteScheduled":true},
				{"workerNodeId":260,"poolId":72,"deleteScheduled":false},
				{"workerNodeId":261,"poolId":72,"deleteScheduled":false},
				{"workerNodeId":262,"poolId":72,"deleteScheduled":false}
			]`
			pool := func(desired, ready, total, deleting int) string {
				return fmt.Sprintf(`{"code":200,"data":{"meta":{"total":1,"offset":0,"limit":100},"data":[{"nodePoolId":72,"name":"p","mode":"managed","packageId":1,"desiredNodes":%d,"minimumNodes":0,"nodes":{"ready":%d,"total":%d,"building":0,"deleting":%d,"outdated":0}}]}}`, desired, ready, total, deleting)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/nke/clusters/122/node-pools":
					if len(removed) == 0 && !sized {
						// Pending state: total counts the two scheduled
						// deletions and deleting has not caught up yet.
						w.Write([]byte(pool(3, 5, 5, 0)))
						return
					}
					w.Write([]byte(pool(tc.desired, tc.desired, tc.desired, 0)))
				case r.Method == http.MethodGet && r.URL.Path == "/nke/clusters/122/worker-nodes":
					w.Write([]byte(`{"code":200,"data":{"meta":{"total":6,"offset":0,"limit":100},"data":` + workers + `}}`))
				case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/nke/clusters/122/worker-nodes/"):
					var id int
					fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/nke/clusters/122/worker-nodes/"), "%d", &id)
					w.Write([]byte(fmt.Sprintf(`{"code":200,"data":{"workerNodeId":%d,"poolId":72}}`, id)))
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/remove"):
					var id int
					fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/nke/clusters/122/worker-nodes/"), "%d/remove", &id)
					removed = append(removed, id)
					w.Write([]byte(`{"code":200,"data":{}}`))
				case r.Method == http.MethodPatch && r.URL.Path == "/nke/clusters/122/node-pools/72":
					w.Write([]byte(`{"code":200,"data":{}}`))
				case r.Method == http.MethodPut && r.URL.Path == "/nke/clusters/122/node-pools/72/size":
					sized = true
					w.Write([]byte(`{"code":200,"data":{}}`))
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(srv.Close)

			d := schema.TestResourceDataRaw(t, resourceNKENodePool().Schema, map[string]interface{}{
				"cluster_id": 122, "name": "p", "type": "managed", "package_id": 1, "desired_nodes": tc.desired,
			})
			d.SetId("122/72")
			m := &ProviderClients{V3: gona.NewV3Client("k", srv.URL+"/")}
			if diags := applyNKENodePool(context.Background(), d, m, schema.TimeoutUpdate, false); diags.HasError() {
				t.Fatalf("apply: %v", diags)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(removed) != tc.wantRemoved {
				t.Fatalf("desired %d with 3 active and 2 pending deletes: want %d removes, got %v", tc.desired, tc.wantRemoved, removed)
			}
			if tc.wantRemoved == 1 && removed[0] != 262 {
				t.Fatalf("want the newest active node 262 removed, got %v", removed)
			}
			if sized != tc.wantSize {
				t.Fatalf("PUT size called = %v, want %v", sized, tc.wantSize)
			}
		})
	}
}
