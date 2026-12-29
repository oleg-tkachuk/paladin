// Housekeeping workers — periodic background tasks that keep the IAM and
// audit tables tidy.
//
//   - RefreshTokenPurger — drops expired refresh-token rows so the table
//     stays bounded. Revoked-but-not-expired rows are kept for forensic
//     audit; expired ones can never be presented again.
//
//   - AuditLogPurger — deletes audit_log rows older than the configured
//     retention window. Disabled when AuditLogTTL == 0.
//
// Both share the same scheduler shape: tick on Interval, log errors,
// continue. They are NOT redundant with DB-side TTLs — running on Postgres
// 17 you'd use pg_cron or partitioning instead. We keep the worker form so
// Paladin runs identically on managed Postgres tiers without extensions.
package worker

import (
	"context"
	"errors"
	"time"

	"go.uber.org/zap"

	authstore "github.com/oleg-tkachuk/paladin/backend/internal/auth/store"
)

// RefreshTokenPurger removes expired refresh tokens.
type RefreshTokenPurger struct {
	Repo     authstore.RefreshTokenRepository
	Interval time.Duration
	Logger   *zap.Logger
}

func (r *RefreshTokenPurger) Run(ctx context.Context) error {
	if r.Interval <= 0 {
		r.Interval = 1 * time.Hour
	}
	return RunTicker(ctx, "refresh_token_reaper", r.Interval, func(ctx context.Context) error {
		n, err := r.Repo.PurgeExpired(ctx, time.Now().UTC())
		if err != nil {
			r.log().Warn("failed to purge refresh tokens", zap.Error(err))
			return err
		}
		if n > 0 {
			r.log().Info("purged expired refresh tokens", zap.Int64("rows", n))
		}
		return nil
	})
}

func (r *RefreshTokenPurger) log() *zap.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return zap.NewNop()
}

// OperationsReaper drops terminal-state operations older than TTL.
//
// Terminal states are SUCCEEDED / FAILED / CANCELLED — the row's `done_at`
// is set when the state machine transitions in. Active rows (PENDING /
// RUNNING) are never touched: they don't have a `done_at` to compare and
// the partial index `idx_operations_terminal_done_at` (the schema baseline (001_initial_schema.sql))
// excludes them anyway, so the reaper never reads them.
//
// Disabled when TTL == 0. TTL is worker.jobs.housekeeping.operations_ttl,
// 14 days by default (config/schema.cue), so support has a window to
// reconstruct what happened in the run-up to a failed batch.
type OperationsReaper struct {
	Repo OperationsReaperRepo
	// Erasures drops the tombstones permanent deletes leave (erased_objects)
	// on the same cutoff: a tombstone exists so a reissued operation can tell
	// its first run's erasures from ids that never existed, and is kept
	// exactly as long as that operation is. Optional.
	Erasures ErasuresReaperRepo
	TTL      time.Duration
	Interval time.Duration
	Logger   *zap.Logger
}

// OperationsReaperRepo is the narrow seam — one method on the operation
// store. Postgres adapter satisfies it via the bounded ctid-batched query
// in queries/operations.sql.
type OperationsReaperRepo interface {
	PurgeTerminalBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

// ErasuresReaperRepo is the seam onto the bounded tombstone purge.
type ErasuresReaperRepo interface {
	PurgeErasedBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

func (r *OperationsReaper) Run(ctx context.Context) error {
	if r.TTL <= 0 {
		// Disabled — return without ticking. Caller treats nil error as
		// "worker exited cleanly" and proceeds.
		return nil
	}
	if r.Interval <= 0 {
		r.Interval = 6 * time.Hour
	}
	return RunTicker(ctx, "operations_purger", r.Interval, func(ctx context.Context) error {
		return r.sweep(ctx, time.Now().UTC().Add(-r.TTL))
	})
}

// sweep is one tick: terminal operations, then the tombstones, on one cutoff.
// The tombstones are drained even when the operations drain failed; the first
// failure is returned.
func (r *OperationsReaper) sweep(ctx context.Context, cutoff time.Time) error {
	err := r.drain(ctx, cutoff)
	if r.Erasures != nil {
		keepFirst(&err, r.drainErasures(ctx, cutoff))
	}
	return err
}

// drain calls the bounded purge in a loop until it returns 0 rows. Each
// iteration is capped at 10k rows by the SQL — drain backs off on error so
// a transient DB hiccup doesn't pin the goroutine in a tight retry loop.
func (r *OperationsReaper) drain(ctx context.Context, cutoff time.Time) error {
	for iter := 0; ; iter++ {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		n, err := r.Repo.PurgeTerminalBefore(ctx, cutoff)
		if err != nil {
			r.log().Warn("failed to purge terminal operations",
				zap.Int("iter", iter), zap.Error(err))
			return err
		}
		if n == 0 {
			return nil
		}
		r.log().Info("purged terminal operations",
			zap.Int64("rows", n),
			zap.Time("older_than", cutoff))
	}
}

// drainErasures is drain for the tombstones: the bounded purge until it
// returns 0 rows, stopping on the first error.
func (r *OperationsReaper) drainErasures(ctx context.Context, cutoff time.Time) error {
	for iter := 0; ; iter++ {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		n, err := r.Erasures.PurgeErasedBefore(ctx, cutoff)
		if err != nil {
			r.log().Warn("failed to purge erased-object tombstones",
				zap.Int("iter", iter), zap.Error(err))
			return err
		}
		if n == 0 {
			return nil
		}
		r.log().Info("purged erased-object tombstones",
			zap.Int64("rows", n),
			zap.Time("older_than", cutoff))
	}
}

func (r *OperationsReaper) log() *zap.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return zap.NewNop()
}

// AuditLogPurger drops audit_log rows older than TTL. Disabled when TTL == 0.
type AuditLogPurger struct {
	Purger   AuditPurgerRepo
	TTL      time.Duration
	Interval time.Duration
	Logger   *zap.Logger
}

// AuditPurgerRepo is the narrow seam — one method on the audit store.
type AuditPurgerRepo interface {
	PurgeOlderThan(ctx context.Context, cutoff time.Time) (int64, error)
}

func (p *AuditLogPurger) Run(ctx context.Context) error {
	if p.TTL <= 0 {
		// Disabled — return without ticking. Caller treats nil error as
		// "worker exited cleanly" and proceeds.
		return nil
	}
	if p.Interval <= 0 {
		p.Interval = 24 * time.Hour
	}
	return RunTicker(ctx, "audit_purger", p.Interval, func(ctx context.Context) error {
		cutoff := time.Now().UTC().Add(-p.TTL)
		n, err := p.Purger.PurgeOlderThan(ctx, cutoff)
		if err != nil {
			p.log().Warn("failed to purge audit log", zap.Error(err))
			return err
		}
		if n > 0 {
			p.log().Info("purged audit log entries", zap.Int64("rows", n), zap.Time("older_than", cutoff))
		}
		return nil
	})
}

func (p *AuditLogPurger) log() *zap.Logger {
	if p.Logger != nil {
		return p.Logger
	}
	return zap.NewNop()
}

// DecisionLogPurger deletes authorization decisions recorded longer ago than
// Retention. PartitionMaintainer drops the days that are past it whole; this
// holds the rest to the hour.
type DecisionLogPurger struct {
	Purger    DecisionLogPurgerRepo
	Retention time.Duration
	Interval  time.Duration
	Logger    *zap.Logger
}

// DecisionLogPurgerRepo is the narrow seam over the decision log's store.
type DecisionLogPurgerRepo interface {
	PurgeOlderThan(ctx context.Context, cutoff time.Time) (int64, error)
}

func (p *DecisionLogPurger) Run(ctx context.Context) error {
	if p.Interval <= 0 {
		p.Interval = time.Hour
	}
	log := p.Logger
	if log == nil {
		log = zap.NewNop()
	}
	return RunTicker(ctx, "decision_log_purger", p.Interval, func(ctx context.Context) error {
		cutoff := time.Now().UTC().Add(-p.Retention)
		n, err := p.Purger.PurgeOlderThan(ctx, cutoff)
		if err != nil {
			log.Warn("failed to purge authorization decisions", zap.Error(err))
			return err
		}
		if n > 0 {
			log.Info("purged authorization decisions", zap.Int64("rows", n), zap.Time("older_than", cutoff))
		}
		return nil
	})
}

// idempotencyPurgeBatch MUST match the LIMIT in the
// PurgeExpiredIdempotencyKeys query (internal/store/postgres/queries/
// idempotency.sql). The drain loop uses it to decide "a full batch came
// back → there may be more". If the SQL LIMIT changes, change this too.
const idempotencyPurgeBatch = 10000

// IdempotencyKeyPurger drops idempotency_keys rows past their expires_at.
// Without it the table grows unbounded and the hot GetIdempotencyKey
// unique-index bloats. The query is self-bounding (batched DELETE by
// expires_at < now()); the purger loops until a sweep returns 0.
type IdempotencyKeyPurger struct {
	Purger   IdempotencyPurgerRepo
	Interval time.Duration
	Logger   *zap.Logger
}

// IdempotencyPurgerRepo is the narrow seam over the sqlc query.
type IdempotencyPurgerRepo interface {
	PurgeExpiredIdempotencyKeys(ctx context.Context) (int64, error)
	PurgeExpiredIdempotencyReservations(ctx context.Context) (int64, error)
}

func (p *IdempotencyKeyPurger) Run(ctx context.Context) error {
	if p.Interval <= 0 {
		p.Interval = 1 * time.Hour
	}
	return RunTicker(ctx, "idempotency_purger", p.Interval, func(ctx context.Context) error {
		// Drain the backlog in batches; the query caps each DELETE.
		var tickErr error
		for {
			n, err := p.Purger.PurgeExpiredIdempotencyKeys(ctx)
			if err != nil {
				p.log().Warn("failed to purge idempotency keys", zap.Error(err))
				tickErr = err
				break
			}
			if n > 0 {
				p.log().Info("purged idempotency keys", zap.Int64("rows", n))
			}
			if n < idempotencyPurgeBatch { // short batch → drained
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		// Only what replicas that died left behind, so no batches.
		if _, err := p.Purger.PurgeExpiredIdempotencyReservations(ctx); err != nil {
			p.log().Warn("failed to purge idempotency reservations", zap.Error(err))
			tickErr = errors.Join(tickErr, err)
		}
		return tickErr
	})
}

func (p *IdempotencyKeyPurger) log() *zap.Logger {
	if p.Logger != nil {
		return p.Logger
	}
	return zap.NewNop()
}
