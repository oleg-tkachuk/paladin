package decisionlog

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
)

// Store keeps decisions in Postgres (migration 166).
type Store struct{ pool *pgxpool.Pool }

// NewStore is a store on pool. Writing needs the runtime role's pool, which
// row-level security scopes to the tenant written; purging one that bypasses
// it.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

var _ Writer = (*Store)(nil)

// refused reports whether the database would refuse the same rows again:
// SQLSTATE classes 22 (data exception), 23 (integrity constraint) and 54 (a value past a limit, such as an index row's size).
func refused(err error) bool {
	pg, ok := errors.AsType[*pgconn.PgError](err)
	return ok && (strings.HasPrefix(pg.Code, "22") || strings.HasPrefix(pg.Code, "23") || strings.HasPrefix(pg.Code, "54"))
}

// tenantGone reports whether the rows' tenant no longer exists: the one key
// they reference.
func tenantGone(err error) bool {
	pg, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pg.Code == pgerrcode.ForeignKeyViolation
}

// WriteTenant implements Writer.
func (s *Store) WriteTenant(ctx context.Context, role string, w *TenantWindow) error {
	ctx = auth.WithActingTenant(ctx, w.TenantID)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := insertGroups(ctx, tx, w); err != nil {
			return fmt.Errorf("decision groups: %w", err)
		}
		if err := insertInputs(ctx, tx, w); err != nil {
			return fmt.Errorf("decision inputs: %w", err)
		}
		if w.NotRecorded == 0 {
			return nil
		}
		_, err := tx.Exec(ctx, upsertCoverage, hourOf(w.First), role, w.TenantID, w.First, w.Last, w.NotRecorded)
		if err != nil {
			return fmt.Errorf("decision coverage: %w", err)
		}
		return nil
	})
}

// WriteHeartbeat implements Writer.
func (s *Store) WriteHeartbeat(ctx context.Context, role string, first, last time.Time, notRecorded int64) error {
	_, err := s.pool.Exec(ctx, upsertCoverage, hourOf(last), role, nil, first, last, notRecorded)
	return err
}

const upsertCoverage = `
INSERT INTO authz_recorder_coverage AS c (hour, role, tenant_id, first_at, last_at, not_recorded)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (hour, role, tenant_id) DO UPDATE
   SET first_at     = LEAST(c.first_at, EXCLUDED.first_at),
       last_at      = GREATEST(c.last_at, EXCLUDED.last_at),
       not_recorded = c.not_recorded + EXCLUDED.not_recorded`

func hourOf(t time.Time) time.Time { return t.UTC().Truncate(time.Hour) }

// sortedKeys is w's groups in one order for every replica, so two of them
// adding to the same rows cannot deadlock.
func sortedKeys(w *TenantWindow) []GroupKey {
	keys := make([]GroupKey, 0, len(w.Groups))
	for k := range w.Groups {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b GroupKey) int {
		return cmp.Or(
			cmp.Compare(a.Collection, b.Collection),
			cmp.Compare(a.Principal, b.Principal),
			cmp.Compare(a.Action, b.Action),
			cmp.Compare(boolRank(a.Allowed), boolRank(b.Allowed)),
		)
	})
	return keys
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

func insertGroups(ctx context.Context, tx pgx.Tx, w *TenantWindow) error {
	keys := sortedKeys(w)
	if len(keys) == 0 {
		return nil
	}
	n := len(keys)
	collections, principals, actions := make([]string, 0, n), make([]string, 0, n), make([]string, 0, n)
	allowed, calls := make([]bool, 0, n), make([]int64, 0, n)
	for _, k := range keys {
		collections = append(collections, k.Collection)
		principals = append(principals, k.Principal)
		actions = append(actions, k.Action)
		allowed = append(allowed, k.Allowed)
		calls = append(calls, w.Groups[k].Calls)
	}
	_, err := tx.Exec(ctx, `
INSERT INTO authz_decision_groups AS g (tenant_id, hour, collection, principal, action, allowed, calls)
SELECT $1, $2, u.collection, u.principal, u.action, u.allowed, u.calls
  FROM unnest($3::text[], $4::text[], $5::text[], $6::boolean[], $7::bigint[])
       WITH ORDINALITY AS u(collection, principal, action, allowed, calls, n)
 ORDER BY u.n
ON CONFLICT (tenant_id, hour, collection, principal, action, allowed) DO UPDATE
   SET calls = g.calls + EXCLUDED.calls`,
		w.TenantID, hourOf(w.First), collections, principals, actions, allowed, calls)
	return err
}

// inputBatch bounds one INSERT of inputs.
const inputBatch = 1_000

func insertInputs(ctx context.Context, tx pgx.Tx, w *TenantWindow) error {
	var b inputRows
	for _, k := range sortedKeys(w) {
		for _, s := range w.Groups[k].Samples {
			if err := b.add(k, s); err != nil {
				return err
			}
			if len(b.ids) == inputBatch {
				if err := b.insert(ctx, tx, w.TenantID); err != nil {
					return err
				}
				b = inputRows{}
			}
		}
	}
	return b.insert(ctx, tx, w.TenantID)
}

// inputRows is a batch of input rows, column by column.
type inputRows struct {
	ids                             []uuid.UUID
	collections, principals, action []string
	allowed, errored                []bool
	first, last                     []time.Time
	calls                           []int64
	hashes                          [][]byte
	inputs                          []string
}

func (b *inputRows) add(k GroupKey, s *Sample) error {
	in, err := EncodeInput(&s.Request)
	if err != nil {
		return err
	}
	// jsonb cannot hold a NUL. The group still counts the decision.
	if bytes.Contains(in, []byte(`\u0000`)) {
		return nil
	}
	b.ids = append(b.ids, uuid.NewV7())
	b.collections = append(b.collections, k.Collection)
	b.principals = append(b.principals, k.Principal)
	b.action = append(b.action, k.Action)
	b.allowed = append(b.allowed, k.Allowed)
	b.errored = append(b.errored, s.Errored)
	b.first = append(b.first, s.First)
	b.last = append(b.last, s.Last)
	b.calls = append(b.calls, s.Calls)
	b.hashes = append(b.hashes, s.PolicyHash[:])
	b.inputs = append(b.inputs, string(in))
	return nil
}

func (b *inputRows) insert(ctx context.Context, tx pgx.Tx, tenant uuid.UUID) error {
	if len(b.ids) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `
INSERT INTO authz_decision_inputs
       (id, tenant_id, collection, principal, action, allowed, errored,
        first_at, last_at, calls, policy_hash, input_version, input)
SELECT u.id, $1, u.collection, u.principal, u.action, u.allowed, u.errored,
       u.first_at, u.last_at, u.calls, u.policy_hash, $2, u.input::jsonb
  FROM unnest($3::uuid[], $4::text[], $5::text[], $6::text[], $7::boolean[], $8::boolean[],
              $9::timestamptz[], $10::timestamptz[], $11::bigint[], $12::bytea[], $13::text[])
       AS u(id, collection, principal, action, allowed, errored,
            first_at, last_at, calls, policy_hash, input)`,
		tenant, InputVersion, b.ids, b.collections, b.principals, b.action, b.allowed, b.errored,
		b.first, b.last, b.calls, b.hashes, b.inputs)
	return err
}

// PurgeOlderThan deletes what was recorded before cutoff. The partition
// maintainer drops whole expired days; this reclaims the rows of a day that
// never got a partition of its own.
func (s *Store) PurgeOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	var total int64
	tag, err := s.pool.Exec(ctx, `DELETE FROM authz_decision_inputs WHERE first_at < $1`, cutoff)
	if err != nil {
		return total, fmt.Errorf("purge decision inputs: %w", err)
	}
	total += tag.RowsAffected()
	// An hour goes once all of it is past.
	hour := hourOf(cutoff)
	if tag, err = s.pool.Exec(ctx, `DELETE FROM authz_decision_groups WHERE hour < $1`, hour); err != nil {
		return total, fmt.Errorf("purge decision groups: %w", err)
	}
	total += tag.RowsAffected()
	if tag, err = s.pool.Exec(ctx, `DELETE FROM authz_recorder_coverage WHERE hour < $1`, hour); err != nil {
		return total, fmt.Errorf("purge decision coverage: %w", err)
	}
	return total + tag.RowsAffected(), nil
}
