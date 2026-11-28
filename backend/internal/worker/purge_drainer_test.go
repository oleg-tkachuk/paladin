package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// PurgeDrainer normalises its own zero fields at the top of Run, before the
// ticker starts. A configured zero is never a usable value here: a zero batch
// size claims no rows, so the byte debt this worker exists to settle is never
// touched, nothing errors, and the worker looks alive while doing nothing.
//
// Observable without a database: Run writes the defaults onto the struct
// before handing off to RunTicker, and a cancelled context leaves that loop
// before the first tick — so Sweep never runs and the nil Pool is never
// dereferenced.
func TestPurgeDrainer_NormalisesZeroFieldsBeforeTicking(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	w := &PurgeDrainer{Interval: time.Minute} // BatchSize and MaxBackoff zero
	if err := w.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}

	if w.BatchSize != 100 {
		t.Errorf("BatchSize = %d, want the default 100 — a zero batch claims no "+
			"rows, so the debt is never settled and nothing reports it",
			w.BatchSize)
	}
	if w.MaxBackoff != time.Hour {
		t.Errorf("MaxBackoff = %v, want the default 1h — a zero cap retries a "+
			"failing row with no delay between attempts", w.MaxBackoff)
	}
}

// A zero Interval disables the drainer outright, which is a deliberate
// deployment choice (see the comment on Run). It must not be confused with
// the zero fields above, which mean "unset, use the default".
func TestPurgeDrainer_ZeroIntervalDisables(t *testing.T) {
	w := &PurgeDrainer{}
	if err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if w.BatchSize != 0 {
		t.Errorf("a disabled drainer normalised its fields (BatchSize=%d); "+
			"nothing ran, so nothing should have been written", w.BatchSize)
	}
}

// The tick runs on a transaction, so an unreachable database fails it at Begin,
// and the failure reaches RunTicker rather than only the log.
func TestPurgeDrainerSweepReturnsBeginFailure(t *testing.T) {
	pool := unreachablePool(t)
	w := &PurgeDrainer{Pool: pool, Q: sqlc.New(pool), BatchSize: purgeDrainerTestBatch, MaxBackoff: time.Hour}
	ctx, cancel := context.WithTimeout(context.Background(), sweepDeadline)
	defer cancel()
	if err := w.Sweep(ctx); err == nil {
		t.Error("Sweep = nil against an unreachable database, want the error")
	}
}

// The claim compares a debt's URL expiry with the write-settle grace as a
// Postgres interval: the grace must reach it whole, and a zero grace is a
// valid interval of zero, not a missing one that would match no debt.
func TestPurgeDrainerSettleGraceIsTheConfiguredInterval(t *testing.T) {
	for _, grace := range []time.Duration{0, 5 * time.Minute, 90 * time.Second} {
		got := (&PurgeDrainer{WriteSettleGrace: grace}).settleGrace()
		if !got.Valid || got.Microseconds != grace.Microseconds() || got.Days != 0 || got.Months != 0 {
			t.Errorf("settleGrace(%v) = %+v, want a valid interval of %d µs", grace, got, grace.Microseconds())
		}
	}
}

// purgeDrainerTestBatch is any positive claim size; the claim never runs.
const purgeDrainerTestBatch = 10
