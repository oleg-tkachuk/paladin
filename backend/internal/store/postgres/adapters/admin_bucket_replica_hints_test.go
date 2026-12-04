package adapters

import (
	"fmt"
	"testing"
	"time"

	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
)

// Each bound lands on its own field and side; a disjunction narrows nothing,
// since the listing runs one query.
func TestFailedReplicaHintsOf(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ts := fmt.Sprintf("timestamp(%q)", at.Format(time.RFC3339))
	h := failedReplicaHintsOf(hints(cel.FailedReplicaSchema,
		`attempts > 2 && attempts <= 2 * 5 && updated_at >= `+ts+` && next_attempt_at <= `+ts))
	if h.attemptsGTE == nil || *h.attemptsGTE != 3 || h.attemptsLTE == nil || *h.attemptsLTE != 10 {
		t.Errorf("attempts = (%v, %v), want [3, 10]", h.attemptsGTE, h.attemptsLTE)
	}
	if !h.updatedGTE.Valid || !h.updatedGTE.Time.Equal(at) || h.updatedLTE.Valid {
		t.Errorf("updated_at = (%+v, %+v), want only a lower bound", h.updatedGTE, h.updatedLTE)
	}
	if h.nextAttemptGTE.Valid || !h.nextAttemptLTE.Valid || !h.nextAttemptLTE.Time.Equal(at) {
		t.Errorf("next_attempt_at = (%+v, %+v), want only an upper bound", h.nextAttemptGTE, h.nextAttemptLTE)
	}

	if h := failedReplicaHintsOf(hints(cel.FailedReplicaSchema, `attempts > 2 || in_flight`)); h != (failedReplicaHints{}) {
		t.Errorf("a disjunction narrowed: %+v", h)
	}
}
