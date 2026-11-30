package netactuate

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/netactuate/gona/gona"
)

func fastRouterLinkWait(t *testing.T, stall time.Duration) {
	t.Helper()
	poll, window := routerLinkPollInterval, routerLinkStallWindow
	routerLinkPollInterval, routerLinkStallWindow = time.Millisecond, stall
	t.Cleanup(func() { routerLinkPollInterval, routerLinkStallWindow = poll, window })
}

func inUse(labels ...string) *gona.RouterLinkDeleteImpact {
	impact := &gona.RouterLinkDeleteImpact{}
	for i, l := range labels {
		impact.Dependents.BGPNeighbors = append(impact.Dependents.BGPNeighbors, gona.RouterLinkDependent{ID: gona.RouterLinkDependentID(string(rune('1' + i))), Label: l})
	}
	return impact
}

type linkFake struct {
	mu       sync.Mutex
	calls    []string
	locked   bool
	impacts  []*gona.RouterLinkDeleteImpact
	impactEr error
	dels     []error
	nImpact  int
	nDel     int
	t        *testing.T
}

func (f *linkFake) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *linkFake) lock(int) func() {
	f.record("lock")
	f.locked = true
	return func() { f.locked = false; f.record("unlock") }
}

func (f *linkFake) link() routerLinkDelete {
	return routerLinkDelete{
		routerID: 7,
		what:     "tunnel 9 on router 7 VRF 8",
		impact: func() (*gona.RouterLinkDeleteImpact, error) {
			if f.locked {
				f.t.Error("delete impact read while holding the router lock")
			}
			f.record("impact")
			if f.impactEr != nil {
				return nil, f.impactEr
			}
			i := f.impacts[len(f.impacts)-1]
			if f.nImpact < len(f.impacts) {
				i = f.impacts[f.nImpact]
			}
			f.nImpact++
			return i, nil
		},
		del: func() error {
			if !f.locked {
				f.t.Error("delete without the router lock")
			}
			f.record("delete")
			var err error
			if f.nDel < len(f.dels) {
				err = f.dels[f.nDel]
			}
			f.nDel++
			return err
		},
		busy: func(int) bool { return false },
	}
}

func (f *linkFake) want(t *testing.T, want ...string) {
	t.Helper()
	if strings.Join(f.calls, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v\nwant    %v", f.calls, want)
	}
}

func TestDeleteRouterLinkWaitsForDependentsThenDeletes(t *testing.T) {
	fastRouterLinkWait(t, time.Minute)
	f := &linkFake{t: t, impacts: []*gona.RouterLinkDeleteImpact{inUse("BGP neighbor 10.0.0.2"), inUse("BGP neighbor 10.0.0.2"), {}}}
	if err := deleteRouterLink(context.Background(), f.link(), f.lock, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	f.want(t, "impact", "impact", "impact", "lock", "delete", "unlock")
}

func TestDeleteRouterLinkNamesStuckDependents(t *testing.T) {
	fastRouterLinkWait(t, 20*time.Millisecond)
	stuck := inUse("BGP neighbor 10.0.0.2")
	stuck.BlockedBy = []string{"Configuration vrf name blue protocols ospf interface tun3"}
	f := &linkFake{t: t, impacts: []*gona.RouterLinkDeleteImpact{stuck}}
	err := deleteRouterLink(context.Background(), f.link(), f.lock, time.Now().Add(time.Minute))
	if err == nil {
		t.Fatal("want an error")
	}
	for _, s := range []string{"tunnel 9 on router 7 VRF 8 cannot be deleted", "BGP neighbor 10.0.0.2 (id 1)", "protocols ospf interface tun3", "depends_on"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error = %q, want it to contain %q", err, s)
		}
	}
	for _, c := range f.calls {
		if c == "delete" || c == "lock" {
			t.Fatalf("calls = %v, want no delete", f.calls)
		}
	}
}

func TestDeleteRouterLinkKeepsWaitingWhileRouterBusy(t *testing.T) {
	fastRouterLinkWait(t, 5*time.Millisecond)
	f := &linkFake{t: t, impacts: []*gona.RouterLinkDeleteImpact{inUse("BGP neighbor 10.0.0.2")}}
	l := f.link()
	l.busy = func(int) bool { return true }
	start := time.Now()
	err := deleteRouterLink(context.Background(), l, f.lock, start.Add(200*time.Millisecond))
	if err == nil || time.Since(start) < 190*time.Millisecond {
		t.Fatalf("err = %v after %v, want the in-use error at the deadline", err, time.Since(start))
	}
}

func TestDeleteRouterLinkSetChangesResetTheStall(t *testing.T) {
	fastRouterLinkWait(t, 100*time.Millisecond)
	var impacts []*gona.RouterLinkDeleteImpact
	for i := 0; i < 8; i++ {
		impacts = append(impacts, inUse(strings.Repeat("x", i+1)))
		impacts = append(impacts, inUse(strings.Repeat("x", i+1)))
	}
	impacts = append(impacts, &gona.RouterLinkDeleteImpact{})
	f := &linkFake{t: t, impacts: impacts}
	l := f.link()
	l.impact = func(inner func() (*gona.RouterLinkDeleteImpact, error)) func() (*gona.RouterLinkDeleteImpact, error) {
		return func() (*gona.RouterLinkDeleteImpact, error) {
			time.Sleep(5 * time.Millisecond)
			return inner()
		}
	}(l.impact)
	if err := deleteRouterLink(context.Background(), l, f.lock, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteRouterLinkImpactUnreadableDeletes(t *testing.T) {
	for name, ierr := range map[string]error{
		"gone":  &gona.V3NotFoundError{StatusCode: 400, Body: "This does not exist in the cloud router configuration or the VRF."},
		"other": errors.New("400: The cloud router could not be read right now. Please retry."),
	} {
		t.Run(name, func(t *testing.T) {
			fastRouterLinkWait(t, 20*time.Millisecond)
			f := &linkFake{t: t, impactEr: ierr}
			if err := deleteRouterLink(context.Background(), f.link(), f.lock, time.Now().Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			if got := f.calls[len(f.calls)-3:]; strings.Join(got, ",") != "lock,delete,unlock" {
				t.Fatalf("calls = %v, want a delete at the end", f.calls)
			}
			if name == "gone" && len(f.calls) != 4 {
				t.Fatalf("calls = %v, want one impact read then the delete", f.calls)
			}
		})
	}
}

func TestDeleteRouterLinkUnreadableImpactThenRefusalWaits(t *testing.T) {
	fastRouterLinkWait(t, time.Minute)
	refused := errors.New(`400: {"cascade":"This WireGuard interface is used by 1 BGP neighbor."}`)
	f := &linkFake{t: t, dels: []error{refused, nil}}
	l := f.link()
	reads := 0
	l.impact = func() (*gona.RouterLinkDeleteImpact, error) {
		reads++
		f.record("impact")
		switch {
		case reads <= 2:
			return nil, errors.New("400: The cloud router could not be read right now. Please retry.")
		case reads == 3:
			return inUse("BGP neighbor 10.201.3.2"), nil
		}
		return &gona.RouterLinkDeleteImpact{}, nil
	}
	if err := deleteRouterLink(context.Background(), l, f.lock, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if f.nDel != 2 {
		t.Fatalf("deletes = %d, want the refused one then one more (calls %v)", f.nDel, f.calls)
	}
}

func TestDeleteRouterLinkRefusalWithUnreadableImpactRetries(t *testing.T) {
	fastRouterLinkWait(t, time.Minute)
	refused := errors.New(`400: {"cascade":"This WireGuard interface is used by 1 BGP neighbor."}`)
	f := &linkFake{t: t, dels: []error{refused, nil}}
	l := f.link()
	reads := 0
	l.impact = func() (*gona.RouterLinkDeleteImpact, error) {
		reads++
		f.record("impact")
		if reads == 2 {
			return nil, errors.New("400: The cloud router could not be read right now. Please retry.")
		}
		return &gona.RouterLinkDeleteImpact{}, nil
	}
	if err := deleteRouterLink(context.Background(), l, f.lock, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if f.nDel != 2 {
		t.Fatalf("deletes = %d, want a second delete after the refusal (calls %v)", f.nDel, f.calls)
	}
}

func TestDeleteRouterLinkRefusedByANewDependentWaitsAgain(t *testing.T) {
	fastRouterLinkWait(t, time.Minute)
	refused := errors.New(`400: {"cascade":"This tunnel is used by 1 BGP neighbor."}`)
	f := &linkFake{t: t, impacts: []*gona.RouterLinkDeleteImpact{{}, inUse("BGP neighbor 10.0.0.2"), inUse("BGP neighbor 10.0.0.2"), {}}, dels: []error{refused, nil}}
	if err := deleteRouterLink(context.Background(), f.link(), f.lock, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	f.want(t, "impact", "lock", "delete", "unlock", "impact", "impact", "impact", "lock", "delete", "unlock")
}

func TestDeleteRouterLinkReturnsOtherRefusals(t *testing.T) {
	fastRouterLinkWait(t, time.Minute)
	refused := errors.New("400: router busy")
	f := &linkFake{t: t, impacts: []*gona.RouterLinkDeleteImpact{{}}, dels: []error{refused}}
	if err := deleteRouterLink(context.Background(), f.link(), f.lock, time.Now().Add(time.Minute)); err != refused {
		t.Fatalf("err = %v, want %v", err, refused)
	}
}

func TestDeleteRouterLinkGoneIsDone(t *testing.T) {
	fastRouterLinkWait(t, time.Minute)
	f := &linkFake{t: t, impacts: []*gona.RouterLinkDeleteImpact{{}}, dels: []error{&gona.V3NotFoundError{StatusCode: 404}}}
	if err := deleteRouterLink(context.Background(), f.link(), f.lock, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
}

func TestRouterBusyWhileLocked(t *testing.T) {
	delay := routerQueryDelay
	routerQueryDelay = 0
	t.Cleanup(func() { routerQueryDelay = delay })

	const id = 987654
	if routerBusy(id) {
		t.Fatal("busy before any lock")
	}
	unlock := lockRouter(id)
	if !routerBusy(id) {
		t.Fatal("not busy while locked")
	}
	unlock()
	if routerBusy(id) {
		t.Fatal("busy after unlock")
	}
}

func TestDeleteRouterLinkStopsOnCancel(t *testing.T) {
	fastRouterLinkWait(t, time.Minute)
	f := &linkFake{t: t, impacts: []*gona.RouterLinkDeleteImpact{inUse("BGP neighbor 10.0.0.2")}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := deleteRouterLink(ctx, f.link(), f.lock, time.Now().Add(time.Minute))
	if !errors.Is(err, context.Canceled) && (err == nil || !strings.Contains(err.Error(), "context canceled")) {
		t.Fatalf("err = %v, want it to report the cancel", err)
	}
}

func TestDeleteRouterLinkRefusedThenGoneIsDone(t *testing.T) {
	fastRouterLinkWait(t, time.Minute)
	f := &linkFake{t: t, impacts: []*gona.RouterLinkDeleteImpact{{}}, dels: []error{errors.New("502: bad gateway")}}
	l := f.link()
	n := 0
	inner := l.impact
	l.impact = func() (*gona.RouterLinkDeleteImpact, error) {
		n++
		if n > 1 {
			return nil, &gona.V3NotFoundError{StatusCode: 400, Body: "This does not exist"}
		}
		return inner()
	}
	if err := deleteRouterLink(context.Background(), l, f.lock, time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("err = %v, want nil once the link is gone", err)
	}
}

func TestDeleteRouterLinkForceSkipsTheWait(t *testing.T) {
	fastRouterLinkWait(t, time.Minute)
	f := &linkFake{t: t, impacts: []*gona.RouterLinkDeleteImpact{inUse("BGP neighbor 10.0.0.2")}}
	l := f.link()
	l.force = true
	if err := deleteRouterLink(context.Background(), l, f.lock, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	f.want(t, "lock", "delete", "unlock")
}

func TestDeleteRouterLinkForceReturnsRefusal(t *testing.T) {
	fastRouterLinkWait(t, time.Minute)
	refused := errors.New("400: There are existing dependencies on this tunnel and it cannot be deleted.")
	f := &linkFake{t: t, impacts: []*gona.RouterLinkDeleteImpact{inUse("x")}, dels: []error{refused}}
	l := f.link()
	l.force = true
	if err := deleteRouterLink(context.Background(), l, f.lock, time.Now().Add(time.Minute)); err != refused {
		t.Fatalf("err = %v, want %v", err, refused)
	}
	f.want(t, "lock", "delete", "unlock")
}

func TestDeleteRouterLinkBlockedOnlyFailsFast(t *testing.T) {
	fastRouterLinkWait(t, time.Minute)
	blocked := &gona.RouterLinkDeleteImpact{BlockedBy: []string{"Configuration vrf name vrf1 protocols ospf interface wg113620"}}
	f := &linkFake{t: t, impacts: []*gona.RouterLinkDeleteImpact{blocked}}
	err := deleteRouterLink(context.Background(), f.link(), f.lock, time.Now().Add(time.Minute))
	if err == nil || !strings.Contains(err.Error(), "protocols ospf interface") || !strings.Contains(err.Error(), "force_destroy can't remove") {
		t.Fatalf("err = %v, want the blocked error with the force_destroy note", err)
	}
	if strings.Join(f.calls, ",") != "impact" {
		t.Fatalf("calls = %v, want one impact read and no delete", f.calls)
	}
}
