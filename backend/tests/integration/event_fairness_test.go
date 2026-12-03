//go:build integration

// The dispatcher takes work in turns across tenants, in both stages: a
// tenant whose burst fills many batches does not hold back another tenant's
// one event, neither at fan-out nor at delivery.
package integration

import (
	"context"
	"net/http"
	"testing"
)

// fairBatch is the batch size the fairness tests run with, and fairBurst the
// noisy tenant's backlog: several batches' worth, recorded before the quiet
// tenant's one event, so taking the oldest first would leave that event for
// a later pass.
const (
	fairBatch = 4
	fairBurst = 3 * fairBatch
)

// Not parallel: other tests' recorded events would take turns in the same
// batch.
func TestFanOut_TakesTenantsInTurns(t *testing.T) {
	f := setupDispatcher(t)
	noisy := mustCreateTenant(t, f.h.PoolMigrate, "fair-fanout-noisy")
	quiet := mustCreateTenant(t, f.h.PoolMigrate, "fair-fanout-quiet")
	for range fairBurst {
		f.recordEvent(t, noisy, makeEvent("", noisy))
	}
	f.recordEvent(t, quiet, makeEvent("", quiet))

	r := f.outboxRunner(f.dispatcher())
	r.BatchSize = fairBatch
	if _, err := r.FanOut(context.Background()); err != nil {
		t.Fatalf("FanOut: %v", err)
	}

	if got := f.recordedEvents(t, quiet); got != 0 {
		t.Errorf("quiet tenant: %d events still recorded after one pass, want 0 — it waited behind the burst", got)
	}
	if got := f.recordedEvents(t, noisy); got <= fairBurst-fairBatch {
		t.Errorf("noisy tenant: %d events left, want more than %d — the pass took a whole batch from it", got, fairBurst-fairBatch)
	}
}

// Not parallel, for the same reason.
func TestDelivery_TakesTenantsInTurns(t *testing.T) {
	f := setupDispatcher(t)
	rec := newRecorder(http.StatusOK)
	defer rec.Close()
	noisy := mustCreateTenant(t, f.h.PoolMigrate, "fair-delivery-noisy")
	quiet := mustCreateTenant(t, f.h.PoolMigrate, "fair-delivery-quiet")
	f.seedSubscription(t, noisy, subOpts{URL: rec.srv.URL})
	f.seedSubscription(t, quiet, subOpts{URL: rec.srv.URL})
	for range fairBurst {
		f.recordEvent(t, noisy, makeEvent("", noisy))
	}
	f.drainOutbox(t, noisy)
	f.recordEvent(t, quiet, makeEvent("", quiet))
	f.drainOutbox(t, quiet)

	r := f.outboxRunner(f.dispatcher())
	r.BatchSize = fairBatch
	f.tickOnce(t, r)

	for _, row := range f.allDeliveryRows(t, quiet) {
		if row.Status != "delivered" {
			t.Errorf("quiet tenant's delivery is %s after one pass, want delivered — it waited behind the burst", row.Status)
		}
	}
	pending := 0
	for _, row := range f.allDeliveryRows(t, noisy) {
		if row.Status == "pending" {
			pending++
		}
	}
	if pending <= fairBurst-fairBatch {
		t.Errorf("noisy tenant: %d deliveries pending, want more than %d — the pass took a whole batch from it", pending, fairBurst-fairBatch)
	}
}
