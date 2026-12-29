package operations

import (
	"context"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// Transitioner is the slice of *statemachine.Transitioner the batch
// executors use. Extracted as an interface so the compensation /
// state-transition branches are unit-testable with a fake — production
// passes the concrete *statemachine.Transitioner, which satisfies this.
type Transitioner interface {
	PromoteToAvailableInTx(ctx context.Context, objectID uuid.UUID, placed *statemachine.Placement, etag string, sizeBytes int64, checksum, sequencer string, source statemachine.Source, onPromoted func(ctx context.Context, tx pgx.Tx) error) (changed bool, err error)
	DiscardFailed(ctx context.Context, objectID uuid.UUID, reason statemachine.FailureReason) error
	SoftDeleteInTx(ctx context.Context, objectID uuid.UUID, resourceVersion int64, onDeleted func(ctx context.Context, tx pgx.Tx) error) error
	RestoreInTx(ctx context.Context, objectID uuid.UUID, onRestored func(ctx context.Context, tx pgx.Tx) error) error
}

// Compile-time guard: the concrete type must satisfy the seam.
var _ Transitioner = (*statemachine.Transitioner)(nil)
