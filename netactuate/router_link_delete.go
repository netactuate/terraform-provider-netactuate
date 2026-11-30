package netactuate

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/netactuate/gona/gona"
)

var (
	routerLinkPollInterval = 10 * time.Second
	routerLinkStallWindow  = routerQueryDelay + time.Minute
)

// routerLinkDelete describes a tunnel, IPsec peer or interface delete.
type routerLinkDelete struct {
	routerID int
	what     string
	impact   func() (*gona.RouterLinkDeleteImpact, error)
	del      func() error
	busy     func(int) bool
	// force deletes what uses the link along with it.
	force bool
}

// deleteRouterLink deletes a link once nothing uses it, or at once when force
// is set.
func deleteRouterLink(ctx context.Context, l routerLinkDelete, lock func(int) func(), deadline time.Time) error {
	var refusedSince time.Time
	for {
		if !l.force {
			if err := waitRouterLinkFree(ctx, l, deadline); err != nil {
				return err
			}
		}

		err := func() error {
			unlock := lock(l.routerID)
			defer unlock()
			return l.del()
		}()
		if err == nil || gona.IsV3NotFound(err) {
			return nil
		}
		if l.force {
			return err
		}

		again, ierr := l.impact()
		if gona.IsV3NotFound(ierr) {
			return nil
		}
		if refusedSince.IsZero() {
			refusedSince = time.Now()
		}
		inUse := ierr == nil && !again.Empty()
		unsure := ierr != nil || strings.Contains(err.Error(), `"cascade"`)
		if (inUse || (unsure && time.Since(refusedSince) < routerLinkStallWindow)) && time.Now().Before(deadline) {
			if err := pauseRouterLink(ctx); err != nil {
				return fmt.Errorf("%s: %w", l.what, err)
			}
			continue
		}
		return err
	}
}

// waitRouterLinkFree waits until nothing uses the link. It returns an error
// naming what still uses it when the dependents stop changing or at the
// deadline.
func waitRouterLinkFree(ctx context.Context, l routerLinkDelete, deadline time.Time) error {
	busy := l.busy
	if busy == nil {
		busy = routerBusy
	}
	lastKey := ""
	lastChange := time.Now()
	var unreadableSince time.Time

	for {
		impact, err := l.impact()
		if err != nil {
			if gona.IsV3NotFound(err) {
				return nil
			}
			if unreadableSince.IsZero() {
				unreadableSince = time.Now()
			}
			if time.Since(unreadableSince) >= routerLinkStallWindow || !time.Now().Before(deadline) {
				log.Printf("[WARN] %s: delete impact: %v; deleting without it", l.what, err)
				return nil
			}
			log.Printf("[DEBUG] %s: delete impact not readable yet, retrying: %v", l.what, err)
			if err := pauseRouterLink(ctx); err != nil {
				return fmt.Errorf("%s: %w", l.what, err)
			}
			continue
		}
		unreadableSince = time.Time{}
		if impact.Empty() {
			return nil
		}

		if len(impact.Dependents.All()) == 0 && !busy(l.routerID) {
			return routerLinkInUseError(l.what, impact)
		}

		key := routerLinkImpactKey(impact)
		now := time.Now()
		if key != lastKey || busy(l.routerID) {
			lastKey, lastChange = key, now
		}
		if now.Sub(lastChange) >= routerLinkStallWindow || !now.Before(deadline) {
			return routerLinkInUseError(l.what, impact)
		}
		log.Printf("[DEBUG] %s is still in use, waiting: %s", l.what, key)
		if err := pauseRouterLink(ctx); err != nil {
			return fmt.Errorf("%w: %v", routerLinkInUseError(l.what, impact), err)
		}
	}
}

func pauseRouterLink(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(routerLinkPollInterval):
		return nil
	}
}

func routerLinkImpactKey(impact *gona.RouterLinkDeleteImpact) string {
	var parts []string
	for _, d := range impact.Dependents.All() {
		parts = append(parts, d.Label+"#"+string(d.ID))
	}
	parts = append(parts, impact.BlockedBy...)
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

func routerLinkInUseError(what string, impact *gona.RouterLinkDeleteImpact) error {
	var lines []string
	for _, d := range impact.Dependents.All() {
		line := d.Label
		if d.ID != "" {
			line += fmt.Sprintf(" (id %s)", d.ID)
		}
		lines = append(lines, "  - "+line)
	}
	for _, b := range impact.BlockedBy {
		lines = append(lines, "  - "+b)
	}
	msg := fmt.Sprintf("%s cannot be deleted while it is in use by:\n%s\nRemove these first, or add depends_on from them to it so Terraform destroys them first. Some may be outside this configuration, made in the portal or another root", what, strings.Join(lines, "\n"))
	if len(impact.BlockedBy) > 0 {
		msg += ". force_destroy can't remove the \"Configuration ...\" entries; an OSPF \"interface\" entry with nothing under it is left by the API when OSPF is removed, and needs NetActuate support to clear"
	}
	return fmt.Errorf("%s", msg)
}
