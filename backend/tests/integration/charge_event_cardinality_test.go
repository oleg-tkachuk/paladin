//go:build integration

// What switching charge events on costs, per charge: one event_outbox row on
// the charge's transaction, whoever is subscribed, and one event_deliveries
// row per subscription whose filter takes it. A tenant nobody subscribes to
// pays the outbox row and its fan-out, never a delivery.
package integration

import (
	"context"
	"fmt"
	"testing"
	"uuid"

	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/app"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// cardinalityCharges is how many charges each tenant makes.
const cardinalityCharges = 3

// maxFanOutPasses bounds the drain loop: other tests share the outbox, so a
// pass may claim their events first, but never this many in a row.
const maxFanOutPasses = 50

// chargeTimes charges tenant's capability n times through the emitter the
// app wires, each charge on its own transaction.
func chargeTimes(t *testing.T, f *dispatcherFixture, tenant uuid.UUID, n int) {
	t.Helper()
	_, verified, _ := mintOnRecord(t, f, tenant)
	ctx := auth.WithCapability(context.Background(), verified)
	ctx = auth.WithChargeStore(ctx, newUsageStore(t, f.h.PoolApp))
	ctx = auth.WithChargeEventEmitter(ctx, app.NewChargeEmitter(worker.NewEventRecorder(nil), zap.NewNop()))
	for range n {
		if err := auth.ChargeCapability(ctx, chargedAmount); err != nil {
			t.Fatalf("ChargeCapability: %v", err)
		}
	}
}

// drainOutbox fans out until none of tenants' events is left recorded.
func (f *dispatcherFixture) drainOutbox(t *testing.T, tenants ...uuid.UUID) {
	t.Helper()
	for range maxFanOutPasses {
		left := 0
		for _, tenant := range tenants {
			left += f.recordedEvents(t, tenant)
		}
		if left == 0 {
			return
		}
		f.fanOut(t)
	}
	t.Fatalf("events still recorded after %d fan-out passes", maxFanOutPasses)
}

func TestChargeEvents_OneOutboxRowPerChargeAndADeliveryPerMatchingSubscription(t *testing.T) {
	t.Parallel()
	f := setupDispatcher(t)
	subscribed := mustCreateTenant(t, f.h.PoolMigrate, "charge-cardinality-subscribed")
	unsubscribed := mustCreateTenant(t, f.h.PoolMigrate, "charge-cardinality-unsubscribed")

	// One subscription takes charges, one takes something else.
	f.seedSubscription(t, subscribed, subOpts{
		URL:    "http://unused.invalid",
		Filter: fmt.Sprintf(`type == %q`, eventtype.CapabilityCharged),
	})
	f.seedSubscription(t, subscribed, subOpts{
		URL:    "http://unused.invalid",
		Filter: fmt.Sprintf(`type == %q`, eventtype.CapabilityRefunded),
	})

	chargeTimes(t, f, subscribed, cardinalityCharges)
	chargeTimes(t, f, unsubscribed, cardinalityCharges)

	for _, tenant := range []uuid.UUID{subscribed, unsubscribed} {
		if got := f.recordedEvents(t, tenant); got != cardinalityCharges {
			t.Errorf("tenant %s: outbox rows = %d, want one per charge (%d)", tenant, got, cardinalityCharges)
		}
	}

	f.drainOutbox(t, subscribed, unsubscribed)

	if rows := f.allDeliveryRows(t, subscribed); len(rows) != cardinalityCharges {
		t.Errorf("subscribed tenant: deliveries = %d, want one per charge for the one matching subscription (%d)",
			len(rows), cardinalityCharges)
	}
	if rows := f.allDeliveryRows(t, unsubscribed); len(rows) != 0 {
		t.Errorf("unsubscribed tenant: deliveries = %d, want 0", len(rows))
	}
}
