package netactuate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

func init() {
	attachmentPollInterval = 5 * time.Millisecond
	attachmentBindRetryInterval = 5 * time.Millisecond
	nextBootCleanupWait = 50 * time.Millisecond
}

// attachmentTestWait bounds every channel wait.
const attachmentTestWait = 30 * time.Second

type attachmentAnswer struct {
	code int // 0 drops the connection without an answer
	body string
}

var (
	attachmentOK          = attachmentAnswer{200, `{"code":200,"data":{}}`}
	attachmentServerError = attachmentAnswer{500, `{"code":500,"message":"An error occurred while processing your request. Please try again later."}`}
	attachmentNoHardware  = attachmentAnswer{400, `{"code":400,"message":"Your request is not valid.","errors":["No hardware ID matches this on the Cloud Router. Contact support for assistance."],"error_details":{"bad_values":{"ethernetHardwareId":"No hardware ID matches this on the Cloud Router. Contact support for assistance."}}}`}
	attachmentNotReady    = attachmentAnswer{400, `{"code":400,"message":"Your request is not valid.","errors":["This attachment is not ready to bind."],"error_details":{"bad_values":{"attachmentId":"This attachment is not ready to bind."}}}`}
	attachmentUnconfirmed = attachmentAnswer{503, `{"code":503,"message":"The router did not confirm this change in time. It may still apply. Refresh to see the router's current configuration."}`}
	attachmentGone        = attachmentAnswer{400, `{"code":400,"message":"Your request is not valid.","errors":["This attachment does not exist."],"error_details":{"bad_values":{"attachmentId":"This attachment does not exist."}}}`}
	attachmentCreated     = attachmentAnswer{200, `{"code":200,"data":{"attachmentId":3}}`}
)

// attachmentRow is one attachment list row. Empty values are null.
func attachmentRow(id int, state, mode string, interfaceID int, reason string) string {
	nullable := func(s string) interface{} {
		if s == "" {
			return nil
		}
		return s
	}
	row := map[string]interface{}{
		"attachmentId": id, "cloudRouter_id": 1, "vrfId": 5, "kind": "vlan",
		"ipv4Cidr": "192.0.2.1/24", "name": "lan", "mac": nil,
		"attachMode": nullable(mode), "interfaceId": nil, "state": state,
		"failureReason": nullable(reason), "requestedOn": "2026-11-11T00:00:00.000Z",
		"deletedOn": nil, "stateUpdatedOn": "2026-11-11T00:00:00.000Z",
	}
	if mode != "" {
		row["mac"] = "aa:bb:cc:dd:ee:ff"
	}
	if interfaceID != 0 {
		row["interfaceId"] = interfaceID
	}
	b, _ := json.Marshal(row)
	return string(b)
}

func attachmentList(rows ...string) string {
	return `{"code":200,"data":[` + strings.Join(rows, ",") + `]}`
}

func listOf(state, mode string) attachmentAnswer {
	return attachmentAnswer{200, attachmentList(attachmentRow(3, state, mode, 0, ""))}
}

var attachedList = attachmentAnswer{200, attachmentList(attachmentRow(3, "attached", "live", 12, ""))}

// fakeAttachmentAPI scripts one router's attachment endpoints.
type fakeAttachmentAPI struct {
	t        *testing.T
	routerID string

	lists       []attachmentAnswer
	binds       []attachmentAnswer
	bindLands   bool
	afterBind   attachmentAnswer
	create      attachmentAnswer
	ifaceDelete attachmentAnswer
	attachDel   attachmentAnswer
	afterDelete []attachmentAnswer

	mu         sync.Mutex
	calls      []string
	createBody string
	bound      bool
	deleted    bool
	nList      int
	nBind      int
	nAfterDel  int
}

func (f *fakeAttachmentAPI) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// lock stands in for lockRouter without the unlock delay.
func (f *fakeAttachmentAPI) lock(int) func() {
	f.record("lock")
	return func() { f.record("unlock") }
}

func (f *fakeAttachmentAPI) server() *httptest.Server {
	if f.routerID == "" {
		f.routerID = "1"
	}
	base := "/cloud-routing/routers/" + f.routerID + "/config/vrfs/5"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		write := func(a attachmentAnswer) {
			if a.code == 0 {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					f.t.Errorf("hijack: %v", err)
					return
				}
				conn.Close()
				return
			}
			w.WriteHeader(a.code)
			w.Write([]byte(a.body))
		}
		next := func(list []attachmentAnswer, n *int) attachmentAnswer {
			a := list[len(list)-1]
			if *n < len(list) {
				a = list[*n]
			}
			*n++
			return a
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == base+"/attachments":
			f.calls = append(f.calls, "list")
			switch {
			case f.deleted && len(f.afterDelete) > 0:
				write(next(f.afterDelete, &f.nAfterDel))
			case f.bound:
				write(f.afterBind)
			default:
				write(next(f.lists, &f.nList))
			}
		case r.Method == http.MethodPost && r.URL.Path == base+"/attachments":
			f.calls = append(f.calls, "create")
			body, _ := io.ReadAll(r.Body)
			f.createBody = string(body)
			write(f.create)
		case r.Method == http.MethodPost && r.URL.Path == base+"/attachments/3/bind":
			f.calls = append(f.calls, "bind")
			a := next(f.binds, &f.nBind)
			if (a.code >= 200 && a.code < 300) || f.bindLands {
				f.bound = true
			}
			write(a)
		case r.Method == http.MethodGet && r.URL.Path == base+"/interfaces/12/delete-impact":
			w.Write([]byte(`{"code":200,"data":{"dependents":{"bgpNeighbors":[],"staticRoutes":[],"natRules":[]},"blockedBy":[]}}`))
		case r.Method == http.MethodDelete && r.URL.Path == base+"/interfaces/12":
			f.calls = append(f.calls, "delete interface")
			write(f.ifaceDelete)
		case r.Method == http.MethodDelete && r.URL.Path == base+"/attachments/3":
			f.calls = append(f.calls, "delete attachment")
			if f.attachDel.code >= 200 && f.attachDel.code < 300 {
				f.deleted = true
			}
			write(f.attachDel)
		default:
			f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	f.t.Cleanup(srv.Close)
	return srv
}

func (f *fakeAttachmentAPI) clients() *ProviderClients {
	return &ProviderClients{V3: gona.NewV3Client("test-key", f.server().URL)}
}

func (f *fakeAttachmentAPI) count(call string) int {
	n := 0
	for _, c := range f.callList() {
		if c == call {
			n++
		}
	}
	return n
}

func (f *fakeAttachmentAPI) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeAttachmentAPI) wantCalls(t *testing.T, want ...string) {
	t.Helper()
	if got := f.callList(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v\nwant    %v", got, want)
	}
}

func attachmentResource(create, del time.Duration) *schema.Resource {
	r := resourceRouterVRFVLANAttachment()
	if create != 0 {
		r.Timeouts.Create = &create
	}
	if del != 0 {
		r.Timeouts.Delete = &del
	}
	return r
}

func runAttachmentWait(t *testing.T, f *fakeAttachmentAPI, ctx context.Context, deadline time.Time) diag.Diagnostics {
	t.Helper()
	needsHotplug, diags := runAttachmentWaitHotplug(t, f, ctx, deadline)
	if needsHotplug {
		t.Errorf("needsHotplug = true, want false")
	}
	return diags
}

func runAttachmentWaitHotplug(t *testing.T, f *fakeAttachmentAPI, ctx context.Context, deadline time.Time) (bool, diag.Diagnostics) {
	t.Helper()
	c := f.clients().V3
	type result struct {
		needsHotplug bool
		diags        diag.Diagnostics
	}
	done := make(chan result, 1)
	go func() {
		needsHotplug, diags := waitForRouterVRFAttachment(ctx, c, f.lock, 1, 5, 3, deadline)
		done <- result{needsHotplug, diags}
	}()
	select {
	case r := <-done:
		return r.needsHotplug, r.diags
	case <-time.After(attachmentTestWait):
		t.Fatal("wait did not return")
		return false, nil
	}
}

func TestWaitForRouterVRFAttachmentNextBoot(t *testing.T) {
	t.Parallel()
	f := &fakeAttachmentAPI{t: t, lists: []attachmentAnswer{listOf("attaching", ""), listOf("attaching", "next-boot")}}
	needsHotplug, diags := runAttachmentWaitHotplug(t, f, context.Background(), inAMinute())
	if !needsHotplug || len(diags) != 0 {
		t.Fatalf("needsHotplug = %v, diags = %v, want true and none", needsHotplug, diags)
	}
	f.wantCalls(t, "list", "list")
}

func inAMinute() time.Time { return time.Now().Add(time.Minute) }

func TestWaitForRouterVRFAttachmentBindsOnce(t *testing.T) {
	t.Parallel()
	f := &fakeAttachmentAPI{t: t,
		lists:     []attachmentAnswer{listOf("requested", ""), listOf("attaching", ""), listOf("attaching", "live"), listOf("waiting-for-router", "live")},
		binds:     []attachmentAnswer{attachmentOK},
		afterBind: attachedList,
	}
	if diags := runAttachmentWait(t, f, context.Background(), inAMinute()); diags.HasError() {
		t.Fatal(diags)
	}
	f.wantCalls(t, "list", "list", "list", "list", "lock", "bind", "unlock", "list")
}

func TestWaitForRouterVRFAttachmentRetriesBindUntilHardwareAdopted(t *testing.T) {
	t.Parallel()
	f := &fakeAttachmentAPI{t: t,
		lists:     []attachmentAnswer{listOf("waiting-for-router", "live")},
		binds:     []attachmentAnswer{attachmentNoHardware, attachmentNoHardware, attachmentOK},
		afterBind: attachedList,
	}
	if diags := runAttachmentWait(t, f, context.Background(), inAMinute()); diags.HasError() {
		t.Fatal(diags)
	}
	f.wantCalls(t, "list", "lock", "bind", "unlock", "list", "lock", "bind", "unlock", "list", "lock", "bind", "unlock", "list")
}

func TestWaitForRouterVRFAttachmentRepollsWhenNotReady(t *testing.T) {
	t.Parallel()
	f := &fakeAttachmentAPI{t: t,
		lists:     []attachmentAnswer{listOf("waiting-for-router", "live"), listOf("attaching", "live"), listOf("waiting-for-router", "live")},
		binds:     []attachmentAnswer{attachmentNotReady, attachmentOK},
		afterBind: attachedList,
	}
	if diags := runAttachmentWait(t, f, context.Background(), inAMinute()); diags.HasError() {
		t.Fatal(diags)
	}
	f.wantCalls(t, "list", "lock", "bind", "unlock", "list", "list", "lock", "bind", "unlock", "list")
}

// A bind with an unknown outcome is never repeated.
func TestWaitForRouterVRFAttachmentUnknownBindOutcomeBindsOnce(t *testing.T) {
	t.Parallel()
	outcomes := map[string]attachmentAnswer{
		"503 unconfirmed":   attachmentUnconfirmed,
		"503 not JSON":      {503, `<html><body>503 Service Temporarily Unavailable</body></html>`},
		"500":               attachmentServerError,
		"502 not JSON":      {502, `Bad Gateway`},
		"connection drop":   {0, ""},
		"504 not JSON":      {504, `upstream request timeout`},
		"503 quoting a 4xx": {503, `{"code":503,"message":"upstream said HTTP 400"}`},
	}
	for name, answer := range outcomes {
		for _, lands := range []bool{true, false} {
			name, answer, lands := name, answer, lands
			t.Run(fmt.Sprintf("%s, lands %v", name, lands), func(t *testing.T) {
				t.Parallel()
				f := &fakeAttachmentAPI{t: t,
					lists:     []attachmentAnswer{listOf("waiting-for-router", "live")},
					binds:     []attachmentAnswer{answer},
					bindLands: lands,
					afterBind: attachedList,
				}
				diags := runAttachmentWait(t, f, context.Background(), inAMinute())
				f.wantCalls(t, "list", "lock", "bind", "unlock", "list")
				if lands {
					if diags.HasError() {
						t.Fatalf("diags = %v, want success", diags)
					}
					return
				}
				if text := diagsText(diags); !diags.HasError() || !strings.Contains(text, "was not bound again") || !strings.Contains(text, "waiting-for-router") {
					t.Fatalf("diags = %v, want an error naming the state and that it was not bound again", diags)
				}
			})
		}
	}
}

func TestBindRefusedClassification(t *testing.T) {
	cases := map[string]bool{
		"failed to bind attachment 3 for router 1 VRF 5: API error on POST /cloud-routing/routers/1/config/vrfs/5/attachments/3/bind: HTTP 400\n{}":                                     true,
		"failed to bind attachment 3 for router 1 VRF 5: API error on POST /cloud-routing/routers/1/config/vrfs/5/attachments/3/bind: code 409\n{}":                                     true,
		"failed to bind attachment 3 for router 1 VRF 5: failed to unmarshal response (status 413): too big":                                                                            true,
		"failed to bind attachment 3 for router 1 VRF 5: resource not found (HTTP 404): {}":                                                                                             true,
		"failed to bind attachment 3 for router 1 VRF 5: API error on POST /cloud-routing/routers/1/config/vrfs/5/attachments/3/bind: HTTP 503\n{}":                                     false,
		"failed to bind attachment 3 for router 1 VRF 5: failed to unmarshal response (status 503): <html>":                                                                             false,
		"failed to bind attachment 3 for router 1 VRF 5: resource not found (HTTP 503): not found":                                                                                      false,
		"failed to bind attachment 3 for router 1 VRF 5: request failed: Post \"https://x/y?key=REDACTED\": context deadline exceeded (Client.Timeout exceeded while awaiting headers)": false,
		"failed to bind attachment 3 for router 1 VRF 5: API error on POST /p: HTTP 502\n{\"message\":\"HTTP 400 upstream\"}":                                                           false,
	}
	for msg, want := range cases {
		if got := bindRefused(fmt.Errorf("%s", msg)); got != want {
			t.Errorf("bindRefused(%q) = %v, want %v", msg, got, want)
		}
	}
}

func TestBindClientTimeoutIsUnknownOutcome(t *testing.T) {
	t.Parallel()
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-block }))
	t.Cleanup(func() { close(block); srv.Close() })
	client := &http.Client{Timeout: 50 * time.Millisecond}
	_, err := client.Post(srv.URL, "application/json", nil)
	if err == nil {
		t.Fatal("want a client timeout")
	}
	wrapped := fmt.Errorf("failed to bind attachment 3 for router 1 VRF 5: %w", fmt.Errorf("request failed: %w", err))
	if bindRefused(wrapped) {
		t.Fatalf("client timeout %q classified as a refusal", wrapped)
	}
}

func TestWaitForRouterVRFAttachmentBindRefused(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]attachmentAnswer{
		"400":          {400, `{"code":400,"message":"Your request is not valid.","errors":["The interface exists but is not in this VRF."]}`},
		"413 not JSON": {413, `Request Entity Too Large`},
	} {
		name, answer := name, answer
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &fakeAttachmentAPI{t: t,
				lists:     []attachmentAnswer{listOf("waiting-for-router", "live")},
				binds:     []attachmentAnswer{answer},
				afterBind: attachedList,
			}
			diags := runAttachmentWait(t, f, context.Background(), inAMinute())
			if !diags.HasError() || strings.Contains(diagsText(diags), "was not bound again") {
				t.Fatalf("diags = %v, want the refusal itself", diags)
			}
			f.wantCalls(t, "list", "lock", "bind", "unlock")
		})
	}
}

func TestWaitForRouterVRFAttachmentBindOKButNotAttached(t *testing.T) {
	t.Parallel()
	f := &fakeAttachmentAPI{t: t,
		lists:     []attachmentAnswer{listOf("waiting-for-router", "live")},
		binds:     []attachmentAnswer{attachmentOK},
		afterBind: listOf("waiting-for-router", "live"),
	}
	diags := runAttachmentWait(t, f, context.Background(), inAMinute())
	if !diags.HasError() || !strings.Contains(diagsText(diags), "waiting-for-router after the bind, expected attached") {
		t.Fatalf("diags = %v, want an error naming the state", diags)
	}
	f.wantCalls(t, "list", "lock", "bind", "unlock", "list")
}

func TestWaitForRouterVRFAttachmentEnds(t *testing.T) {
	t.Parallel()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	cases := []struct {
		name    string
		lists   []attachmentAnswer
		ctx     context.Context
		timeout time.Duration // from when the subtest runs: parallel subtests can wait for a slot
		want    string
	}{
		{"failed", []attachmentAnswer{listOf("attaching", ""), {200, attachmentList(attachmentRow(3, "failed", "", 0, "The platform could not add this interface. Contact support."))}}, context.Background(), time.Minute, "The platform could not add this interface"},
		{"deadline", []attachmentAnswer{listOf("attaching", "")}, context.Background(), 0, "timed out waiting for attachment 3 on router 1 VRF 5: it is still attaching"},
		{"ctx cancelled", []attachmentAnswer{listOf("attaching", "")}, cancelled, time.Minute, "timed out waiting for attachment 3 on router 1 VRF 5: it is still attaching"},
		{"detaching", []attachmentAnswer{listOf("detaching", "live")}, context.Background(), time.Minute, "is detaching, expected it to attach"},
		{"list error", []attachmentAnswer{attachmentServerError}, context.Background(), time.Minute, "HTTP 500"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fakeAttachmentAPI{t: t, lists: tc.lists}
			diags := runAttachmentWait(t, f, tc.ctx, time.Now().Add(tc.timeout))
			if !diags.HasError() || !strings.Contains(diagsText(diags), tc.want) {
				t.Fatalf("diags = %v, want an error containing %q", diags, tc.want)
			}
			if n := f.count("bind") + f.count("lock"); n != 0 {
				t.Errorf("bind/lock calls = %d, want 0", n)
			}
		})
	}
}

func attachmentCreateData(r *schema.Resource, routerID string) *schema.ResourceData {
	d := r.Data(nil)
	var id int
	fmt.Sscan(routerID, &id)
	d.Set("router_id", id)
	d.Set("vrf_id", 5)
	d.Set("customer_vlan_id", 42)
	d.Set("name", "lan")
	d.Set("ipv4_cidr", "192.0.2.1/24")
	return d
}

func runAttachmentCreate(t *testing.T, f *fakeAttachmentAPI) (*schema.ResourceData, diag.Diagnostics) {
	t.Helper()
	clients := f.clients()
	d := attachmentCreateData(attachmentResource(0, 0), f.routerID)
	done := make(chan diag.Diagnostics, 1)
	go func() { done <- createRouterVRFVLANAttachment(context.Background(), d, clients, f.lock) }()
	select {
	case diags := <-done:
		return d, diags
	case <-time.After(attachmentTestWait):
		t.Fatal("Create did not return")
		return nil, nil
	}
}

func TestRouterVRFVLANAttachmentCreate(t *testing.T) {
	t.Parallel()
	f := &fakeAttachmentAPI{t: t, routerID: "993101", create: attachmentCreated, lists: []attachmentAnswer{attachedList}}
	d, diags := runAttachmentCreate(t, f)
	if diags.HasError() {
		t.Fatalf("Create: %v", diags)
	}
	f.wantCalls(t, "lock", "create", "unlock", "list", "list")
	if want := `{"kind":"vlan","customerVlanId":42,"name":"lan","ipv4Cidr":"192.0.2.1/24"}`; f.createBody != want {
		t.Errorf("POST body = %s\nwant %s", f.createBody, want)
	}
	if d.Id() != "993101/5/3" {
		t.Errorf("id = %q, want 993101/5/3", d.Id())
	}
	for k, want := range map[string]interface{}{"state": "attached", "interface_id": 12, "attach_mode": "live", "mac": "aa:bb:cc:dd:ee:ff", "customer_vlan_id": 42} {
		if got := d.Get(k); got != want {
			t.Errorf("%s = %v, want %v", k, got, want)
		}
	}
}

func TestRouterVRFVLANAttachmentCreateErrorKeepsID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, routerID string
		list           attachmentAnswer
		want           string
	}{
		{"failed", "993102", attachmentAnswer{200, attachmentList(attachmentRow(3, "failed", "", 0, "The platform could not add this interface. Contact support."))}, "The platform could not add this interface"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fakeAttachmentAPI{t: t, routerID: tc.routerID, create: attachmentCreated, lists: []attachmentAnswer{tc.list}}
			d, diags := runAttachmentCreate(t, f)
			if !diags.HasError() || !strings.Contains(diagsText(diags), tc.want) {
				t.Fatalf("diags = %v, want an error containing %q", diags, tc.want)
			}
			if d.Id() != tc.routerID+"/5/3" {
				t.Errorf("id = %q, want it kept", d.Id())
			}
			if n := f.count("bind"); n != 0 {
				t.Errorf("binds = %d, want 0", n)
			}
		})
	}
}

func TestRouterVRFVLANAttachmentCreateRefusedLeavesNoID(t *testing.T) {
	t.Parallel()
	f := &fakeAttachmentAPI{
		t: t, routerID: "993104",
		create: attachmentAnswer{400, `{"code":400,"message":"Your request is not valid.","errors":["This VLAN is already attached to this router."]}`},
	}
	d, diags := runAttachmentCreate(t, f)
	if !diags.HasError() || !strings.Contains(diagsText(diags), "already attached") {
		t.Fatalf("diags = %v, want the refusal", diags)
	}
	if d.Id() != "" {
		t.Errorf("id = %q, want none", d.Id())
	}
	f.wantCalls(t, "lock", "create", "unlock")
}

func TestRouterVRFVLANAttachmentCreateNextBootRemovesIt(t *testing.T) {
	t.Parallel()
	nextBoot := []attachmentAnswer{listOf("attaching", "next-boot")}
	hotplug := "VLAN attachment 3 can't be attached live to router 1"
	advice := "Contact NetActuate support, then apply again."
	cases := []struct {
		name        string
		attachDel   attachmentAnswer
		afterDelete []attachmentAnswer
		wantCalls   []string
		wantID      bool
		wantErrs    []string // one per error diagnostic, in order
		wantWarn    string
	}{
		{
			name: "detached", attachDel: attachmentOK, afterDelete: []attachmentAnswer{detachingList, detachedList},
			wantCalls: []string{"lock", "create", "unlock", "list", "lock", "delete attachment", "unlock", "list", "list"},
			wantErrs:  []string{hotplug + ". The attachment was removed. " + advice},
		},
		{
			name: "already gone", attachDel: attachmentGone,
			wantCalls: []string{"lock", "create", "unlock", "list", "lock", "delete attachment", "unlock"},
			wantErrs:  []string{hotplug + ". The attachment was removed. " + advice},
		},
		{
			name: "detach not settled", attachDel: attachmentOK, afterDelete: []attachmentAnswer{detachingList},
			wantErrs: []string{hotplug + ". Removal was requested but had not finished (timed out waiting for attachment 3 on router 1 VRF 5 to detach: it is still detaching). " + advice},
		},
		{
			name: "detach ended failed", attachDel: attachmentOK, afterDelete: []attachmentAnswer{failedDetach},
			wantErrs: []string{hotplug + ". The attachment was removed. " + advice},
			wantWarn: "No interface identity is recorded",
		},
		{
			name: "detach request failed", attachDel: attachmentServerError,
			wantCalls: []string{"lock", "create", "unlock", "list", "lock", "delete attachment", "unlock"},
			wantID:    true,
			wantErrs:  []string{hotplug + ". Removing it failed, so it is kept in state: destroy it, contact NetActuate support, then apply again.", "HTTP 500"},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fakeAttachmentAPI{t: t, create: attachmentCreated, lists: nextBoot, attachDel: tc.attachDel, afterDelete: tc.afterDelete}
			d, diags := runAttachmentCreate(t, f)

			if tc.wantCalls != nil {
				f.wantCalls(t, tc.wantCalls...)
			}
			if n := f.count("bind"); n != 0 {
				t.Errorf("binds = %d, want 0", n)
			}
			if n := f.count("delete attachment"); n != 1 {
				t.Errorf("attachment DELETEs = %d, want 1", n)
			}
			if kept := d.Id() == "1/5/3"; kept != tc.wantID {
				t.Errorf("id = %q, want kept %v", d.Id(), tc.wantID)
			}
			var errs, warns []string
			for _, dg := range diags {
				if dg.Severity == diag.Error {
					errs = append(errs, dg.Summary)
				} else {
					warns = append(warns, dg.Summary+dg.Detail)
				}
			}
			if len(errs) != len(tc.wantErrs) {
				t.Fatalf("errors = %q, want %d", errs, len(tc.wantErrs))
			}
			for i, want := range tc.wantErrs {
				if !strings.Contains(errs[i], want) {
					t.Errorf("error %d = %q\nwant it to contain %q", i, errs[i], want)
				}
			}
			if (tc.wantWarn != "") != (len(warns) == 1 && strings.Contains(warns[0], tc.wantWarn)) {
				t.Errorf("warnings = %q, want %q", warns, tc.wantWarn)
			}
		})
	}
}

func attachmentState(created bool) map[string]string {
	s := map[string]string{
		"id":           "1/5/3",
		"router_id":    "1",
		"vrf_id":       "5",
		"name":         "lan",
		"ipv4_cidr":    "192.0.2.1/24",
		"state":        "attached",
		"mac":          "aa:bb:cc:dd:ee:ff",
		"attach_mode":  "live",
		"interface_id": "12",
	}
	if created {
		s["customer_vlan_id"] = "42"
	}
	return s
}

func TestRouterVRFVLANAttachmentRead(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		answer   attachmentAnswer
		wantID   bool
		wantErr  bool
		wantWarn bool
		state    string
	}{
		{"router gone", attachmentAnswer{404, routerGoneBody}, false, false, false, ""},
		{"vrf gone", attachmentAnswer{400, vrfGoneBody}, false, false, false, ""},
		{"server error", attachmentServerError, true, true, false, "attached"},
		{"missing from list", attachmentAnswer{200, attachmentList(attachmentRow(4, "attached", "live", 13, ""))}, false, false, false, ""},
		{"empty list", attachmentAnswer{200, attachmentList()}, false, false, false, ""},
		{"detaching", attachmentAnswer{200, attachmentList(attachmentRow(3, "detaching", "live", 12, ""))}, false, false, false, ""},
		{"detached", attachmentAnswer{200, attachmentList(attachmentRow(3, "detached", "live", 12, "Interface removal takes effect after the next reboot."))}, false, false, false, ""},
		{"failed", attachmentAnswer{200, attachmentList(attachmentRow(3, "failed", "", 0, "The router did not report the new interface. Contact support."))}, true, false, true, "failed"},
		{"attached", attachmentAnswer{200, attachmentList(attachmentRow(3, "attached", "live", 12, ""))}, true, false, false, "attached"},
		{"waiting", attachmentAnswer{200, attachmentList(attachmentRow(3, "waiting-for-router", "next-boot", 0, ""))}, true, false, false, "waiting-for-router"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fakeAttachmentAPI{t: t, routerID: "1", lists: []attachmentAnswer{tc.answer}}
			clients := &ProviderClients{V3: gona.NewV3Client("test-key", f.server().URL)}
			d := resourceRouterVRFVLANAttachment().Data(&terraform.InstanceState{ID: "1/5/3", Attributes: attachmentState(true)})

			diags := resourceRouterVRFVLANAttachmentRead(context.Background(), d, clients)

			if diags.HasError() != tc.wantErr {
				t.Errorf("error = %v, want error %v", diags, tc.wantErr)
			}
			warned := len(diags) > 0 && diags[0].Severity == diag.Warning
			if warned != tc.wantWarn {
				t.Errorf("diags = %v, want warning %v", diags, tc.wantWarn)
			}
			if kept := d.Id() == "1/5/3"; kept != tc.wantID {
				t.Errorf("id = %q, want kept %v", d.Id(), tc.wantID)
			}
			if tc.state != "" && d.Get("state") != tc.state {
				t.Errorf("state = %v, want %s", d.Get("state"), tc.state)
			}
			if tc.wantID && d.Get("customer_vlan_id") != 42 {
				t.Errorf("customer_vlan_id = %v, want 42 untouched", d.Get("customer_vlan_id"))
			}
			if tc.name == "failed" {
				if !strings.Contains(diagsText(diags), "did not report the new interface") || d.Get("failure_reason") == "" {
					t.Errorf("diags = %v, failure_reason = %v, want the reason in both", diags, d.Get("failure_reason"))
				}
			}
		})
	}
}

func TestRouterVRFVLANAttachmentImportThenRead(t *testing.T) {
	t.Parallel()
	f := &fakeAttachmentAPI{t: t, routerID: "1", lists: []attachmentAnswer{{200, attachmentList(attachmentRow(3, "attached", "live", 12, ""))}}}
	clients := &ProviderClients{V3: gona.NewV3Client("test-key", f.server().URL)}
	r := resourceRouterVRFVLANAttachment()
	d := r.Data(&terraform.InstanceState{ID: "1/5/3"})

	if _, err := resourceRouterVRFVLANAttachmentImport(context.Background(), d, clients); err != nil {
		t.Fatal(err)
	}
	if diags := resourceRouterVRFVLANAttachmentRead(context.Background(), d, clients); diags.HasError() {
		t.Fatal(diags)
	}
	for k, want := range map[string]interface{}{"router_id": 1, "vrf_id": 5, "name": "lan", "ipv4_cidr": "192.0.2.1/24", "interface_id": 12, "customer_vlan_id": 0} {
		if got := d.Get(k); got != want {
			t.Errorf("%s = %v, want %v", k, got, want)
		}
	}

	for _, bad := range []string{"1/5", "1/5/x", "a/5/3", ""} {
		d := r.Data(&terraform.InstanceState{ID: bad})
		if _, err := resourceRouterVRFVLANAttachmentImport(context.Background(), d, clients); err == nil {
			t.Errorf("import %q: want an error", bad)
		}
	}
}

var (
	detachingList = listOf("detaching", "live")
	detachedList  = attachmentAnswer{200, attachmentList(attachmentRow(3, "detached", "live", 12, "Interface removal takes effect after the next reboot."))}
	failedDetach  = attachmentAnswer{200, attachmentList(attachmentRow(3, "failed", "", 0, "No interface identity is recorded. Contact support to confirm cleanup."))}
)

func TestDeleteRouterVRFAttachment(t *testing.T) {
	t.Parallel()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	cases := []struct {
		name         string
		interfaceID  int
		ctx          context.Context
		pastDeadline bool
		ifaceDelete  attachmentAnswer
		attachDel    attachmentAnswer
		afterDelete  []attachmentAnswer
		wantCalls    []string
		wantErr      string
		wantWarn     string
		wantRemoved  bool
	}{
		{
			name: "interface then detach", interfaceID: 12,
			ifaceDelete: attachmentOK, attachDel: attachmentOK,
			afterDelete: []attachmentAnswer{detachingList, detachingList, detachedList},
			wantCalls:   []string{"lock", "delete interface", "delete attachment", "unlock", "list", "list", "list"},
			wantRemoved: true,
		},
		{
			name: "interface already gone", interfaceID: 12,
			ifaceDelete: attachmentAnswer{400, interfaceGoneBody}, attachDel: attachmentOK,
			afterDelete: []attachmentAnswer{detachedList},
			wantCalls:   []string{"lock", "delete interface", "delete attachment", "unlock", "list"},
			wantRemoved: true,
		},
		{
			name: "interface delete error stops before detach", interfaceID: 12,
			ifaceDelete: attachmentServerError, attachDel: attachmentOK,
			wantCalls: []string{"lock", "delete interface", "unlock"}, wantErr: "HTTP 500",
		},
		{
			name: "never bound", attachDel: attachmentOK, afterDelete: []attachmentAnswer{detachedList},
			wantCalls:   []string{"lock", "delete attachment", "unlock", "list"},
			wantRemoved: true,
		},
		{
			name: "starting from failed", attachDel: attachmentOK, afterDelete: []attachmentAnswer{detachingList, failedDetach},
			wantCalls: []string{"lock", "delete attachment", "unlock", "list", "list"},
			wantWarn:  "No interface identity is recorded", wantRemoved: true,
		},
		{
			name: "attachment already gone", interfaceID: 12,
			ifaceDelete: attachmentOK, attachDel: attachmentGone,
			wantCalls:   []string{"lock", "delete interface", "delete attachment", "unlock"},
			wantRemoved: true,
		},
		{
			name: "gone from the list", interfaceID: 12,
			ifaceDelete: attachmentOK, attachDel: attachmentOK,
			afterDelete: []attachmentAnswer{detachingList, {200, attachmentList()}},
			wantCalls:   []string{"lock", "delete interface", "delete attachment", "unlock", "list", "list"},
			wantRemoved: true,
		},
		{
			name: "detach failed", interfaceID: 12,
			ifaceDelete: attachmentOK, attachDel: attachmentOK,
			afterDelete: []attachmentAnswer{failedDetach},
			wantCalls:   []string{"lock", "delete interface", "delete attachment", "unlock", "list"},
			wantWarn:    "No interface identity is recorded", wantRemoved: true,
		},
		{
			name: "detach error", interfaceID: 12,
			ifaceDelete: attachmentOK, attachDel: attachmentServerError,
			wantCalls: []string{"lock", "delete interface", "delete attachment", "unlock"}, wantErr: "HTTP 500",
		},
		{
			name: "list error while detaching", interfaceID: 12,
			ifaceDelete: attachmentOK, attachDel: attachmentOK,
			afterDelete: []attachmentAnswer{attachmentServerError},
			wantCalls:   []string{"lock", "delete interface", "delete attachment", "unlock", "list"}, wantErr: "HTTP 500",
		},
		{
			name: "deadline", interfaceID: 12, pastDeadline: true,
			ifaceDelete: attachmentOK, attachDel: attachmentOK,
			afterDelete: []attachmentAnswer{detachingList},
			wantCalls:   []string{"lock", "delete interface", "delete attachment", "unlock", "list"}, wantErr: "still detaching",
		},
		{
			name: "ctx cancelled", interfaceID: 12, ctx: cancelled,
			ifaceDelete: attachmentOK, attachDel: attachmentOK,
			afterDelete: []attachmentAnswer{detachingList},
			wantCalls:   []string{"lock", "delete interface", "delete attachment", "unlock", "list"}, wantErr: "still detaching",
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fakeAttachmentAPI{t: t,
				ifaceDelete: tc.ifaceDelete, attachDel: tc.attachDel, afterDelete: tc.afterDelete,
				lists: []attachmentAnswer{attachmentServerError},
			}
			ctx, deadline := tc.ctx, inAMinute()
			if ctx == nil {
				ctx = context.Background()
			}
			if tc.pastDeadline {
				deadline = time.Now()
			}
			c := f.clients().V3
			type result struct {
				removed bool
				diags   diag.Diagnostics
			}
			done := make(chan result, 1)
			go func() {
				removed, diags := deleteRouterVRFAttachment(ctx, c, f.lock, 1, 5, 3, tc.interfaceID, deadline)
				done <- result{removed, diags}
			}()
			var got result
			select {
			case got = <-done:
			case <-time.After(attachmentTestWait):
				t.Fatal("delete did not return")
			}

			f.wantCalls(t, tc.wantCalls...)
			if tc.wantErr != "" {
				if !got.diags.HasError() || !strings.Contains(diagsText(got.diags), tc.wantErr) {
					t.Errorf("diags = %v, want an error containing %q", got.diags, tc.wantErr)
				}
			} else if got.diags.HasError() {
				t.Errorf("delete: %v", got.diags)
			}
			if tc.wantWarn != "" {
				if len(got.diags) != 1 || got.diags[0].Severity != diag.Warning || !strings.Contains(diagsText(got.diags), tc.wantWarn) {
					t.Errorf("diags = %v, want one warning containing %q", got.diags, tc.wantWarn)
				}
			} else if tc.wantErr == "" && len(got.diags) != 0 {
				t.Errorf("diags = %v, want none", got.diags)
			}
			if got.removed != tc.wantRemoved {
				t.Errorf("removed = %v, want %v", got.removed, tc.wantRemoved)
			}
		})
	}
}

func TestRouterVRFVLANAttachmentDelete(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, routerID string
		attachDel      attachmentAnswer
		wantID         bool
		wantCalls      []string
	}{
		{"removed", "993201", attachmentOK, false, []string{"lock", "delete interface", "delete attachment", "unlock", "list"}},
		{"error keeps id", "993202", attachmentServerError, true, []string{"lock", "delete interface", "delete attachment", "unlock"}},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fakeAttachmentAPI{t: t, routerID: tc.routerID,
				ifaceDelete: attachmentOK, attachDel: tc.attachDel, afterDelete: []attachmentAnswer{detachedList},
				lists: []attachmentAnswer{attachmentServerError},
			}
			clients := f.clients()
			id := tc.routerID + "/5/3"
			attrs := attachmentState(true)
			attrs["id"] = id
			attrs["router_id"] = tc.routerID
			d := resourceRouterVRFVLANAttachment().Data(&terraform.InstanceState{ID: id, Attributes: attrs})
			done := make(chan diag.Diagnostics, 1)
			go func() { done <- deleteRouterVRFVLANAttachment(context.Background(), d, clients, f.lock) }()
			var diags diag.Diagnostics
			select {
			case diags = <-done:
			case <-time.After(attachmentTestWait):
				t.Fatal("Delete did not return")
			}
			if diags.HasError() != tc.wantID {
				t.Errorf("diags = %v, want error %v", diags, tc.wantID)
			}
			if kept := d.Id() == id; kept != tc.wantID {
				t.Errorf("id = %q, want kept %v", d.Id(), tc.wantID)
			}
			f.wantCalls(t, tc.wantCalls...)
		})
	}
}

func attachmentConfig(extra map[string]interface{}) map[string]interface{} {
	raw := map[string]interface{}{
		"router_id":        1,
		"vrf_id":           5,
		"customer_vlan_id": 42,
		"name":             "lan",
		"ipv4_cidr":        "192.0.2.1/24",
	}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func TestRouterVRFVLANAttachmentImportedStateNoReplace(t *testing.T) {
	diff, _ := rawDiffAndData(t, resourceRouterVRFVLANAttachment(), attachmentState(false), attachmentConfig(nil))
	if diff != nil && (diff.RequiresNew() || len(diff.Attributes) > 0) {
		t.Fatalf("expected an empty diff for an imported attachment, got RequiresNew=%v attrs=%v", diff.RequiresNew(), diff.Attributes)
	}
}

func TestRouterVRFVLANAttachmentCreatedStateUnchanged(t *testing.T) {
	diff, _ := rawDiffAndData(t, resourceRouterVRFVLANAttachment(), attachmentState(true), attachmentConfig(nil))
	if diff != nil && (diff.RequiresNew() || len(diff.Attributes) > 0) {
		t.Fatalf("expected an empty diff, got RequiresNew=%v attrs=%v", diff.RequiresNew(), diff.Attributes)
	}
}

func TestRouterVRFVLANAttachmentVLANChangeReplaces(t *testing.T) {
	diff, _ := rawDiffAndData(t, resourceRouterVRFVLANAttachment(), attachmentState(true), attachmentConfig(map[string]interface{}{"customer_vlan_id": 43}))
	if diff == nil || !diff.RequiresNew() {
		t.Fatalf("expected a replacement, got %v", diff)
	}
	if a := diff.Attributes["customer_vlan_id"]; a == nil || a.Old != "42" || a.New != "43" || !a.RequiresNew {
		t.Fatalf("customer_vlan_id diff = %+v, want 42 -> 43 forcing replacement", a)
	}
}

func TestRouterVRFVLANAttachmentImportedReplaceSendsVLAN(t *testing.T) {
	diff, d := rawDiffAndData(t, resourceRouterVRFVLANAttachment(), attachmentState(false), attachmentConfig(map[string]interface{}{"name": "lan2"}))
	if diff == nil || !diff.RequiresNew() {
		t.Fatalf("expected a replacement, got %v", diff)
	}
	if a := diff.Attributes["customer_vlan_id"]; a == nil || a.New != "42" {
		t.Fatalf("customer_vlan_id diff = %+v, want new 42", a)
	}
	if d.Get("customer_vlan_id") != 42 {
		t.Fatalf("customer_vlan_id = %v, want 42", d.Get("customer_vlan_id"))
	}
}

func TestRouterVRFVLANAttachmentNewNotSuppressed(t *testing.T) {
	r := resourceRouterVRFVLANAttachment()
	diff, err := r.Diff(context.Background(), nil, terraform.NewResourceConfigRaw(attachmentConfig(nil)), &ProviderClients{})
	if err != nil {
		t.Fatal(err)
	}
	if a := diff.Attributes["customer_vlan_id"]; a == nil || a.New != "42" {
		t.Fatalf("customer_vlan_id diff = %+v, want new 42", a)
	}
	if suppressImportedAttachmentVLANDiff("customer_vlan_id", "", "42", r.Data(nil)) {
		t.Fatal("suppressed on a resource with no id")
	}
}

func TestRouterVRFVLANAttachmentSchema(t *testing.T) {
	r := resourceRouterVRFVLANAttachment()
	if r.UpdateContext != nil || r.Update != nil {
		t.Error("resource has an Update; the API has none")
	}
	args := map[string]schema.ValueType{
		"router_id": schema.TypeInt, "vrf_id": schema.TypeInt, "customer_vlan_id": schema.TypeInt,
		"name": schema.TypeString, "ipv4_cidr": schema.TypeString,
	}
	computed := map[string]schema.ValueType{
		"state": schema.TypeString, "failure_reason": schema.TypeString, "mac": schema.TypeString,
		"attach_mode": schema.TypeString, "interface_id": schema.TypeInt,
	}
	if len(r.Schema) != len(args)+len(computed) {
		t.Errorf("schema has %d attributes, want %d", len(r.Schema), len(args)+len(computed))
	}
	for k, typ := range args {
		s := r.Schema[k]
		if s == nil || s.Type != typ || !s.Required || !s.ForceNew || s.Optional || s.Computed || s.Default != nil {
			t.Errorf("%s = %+v, want Required+ForceNew %v with no Default", k, s, typ)
		}
		if s != nil && s.Description == "" {
			t.Errorf("%s has no description", k)
		}
	}
	for k, typ := range computed {
		s := r.Schema[k]
		if s == nil || s.Type != typ || !s.Computed || s.Optional || s.Required || s.ForceNew {
			t.Errorf("%s = %+v, want Computed-only %v", k, s, typ)
		}
	}
	if r.Schema["customer_vlan_id"].DiffSuppressFunc == nil {
		t.Error("customer_vlan_id has no import DiffSuppressFunc")
	}
	if r.Timeouts == nil || *r.Timeouts.Create != 30*time.Minute || *r.Timeouts.Delete != 20*time.Minute {
		t.Errorf("timeouts = %+v, want create 30m, delete 20m", r.Timeouts)
	}
	if !strings.HasPrefix(r.Description, "Beta. The cloud router family is in beta") {
		t.Errorf("description = %q, want the Beta prefix", r.Description)
	}

	for v, ok := range map[string]bool{"192.0.2.1/24": true, "192.0.2.0/24": true, "2001:db8::1/64": false, "192.0.2.1": false, "": false, "::ffff:192.0.2.1/120": false, "::ffff:192.0.2.0/120": false} {
		if got := !validateAttachmentIPv4CIDR(v, nil).HasError(); got != ok {
			t.Errorf("ipv4_cidr %q valid = %v, want %v", v, got, ok)
		}
	}
}
