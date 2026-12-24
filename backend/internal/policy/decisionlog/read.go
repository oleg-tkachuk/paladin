package decisionlog

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
)

// ErrNoLayer is a tenant, bucket or collection that does not exist.
var ErrNoLayer = errors.New("policy layer not found")

// Interval is whole hours: From included, To not.
type Interval struct{ From, To time.Time }

// WholeHours is the interval from..to widened to whole hours.
func WholeHours(from, to time.Time) Interval {
	return Interval{From: hourOf(from), To: hourOf(to.Add(time.Hour - time.Nanosecond))}
}

// Scope is the part of one tenant's decisions a policy layer governs.
type Scope struct {
	TenantID uuid.UUID
	// Collections are the collections it covers; nil is the whole tenant,
	// decisions on no collection included.
	Collections []string
}

// CollectionScope is a collection's scope, ErrNoLayer without the collection.
func (s *Store) CollectionScope(ctx context.Context, tenant uuid.UUID, collection string) (Scope, error) {
	var found bool
	if err := s.pool.QueryRow(auth.WithActingTenant(ctx, tenant),
		`SELECT EXISTS (SELECT 1 FROM collections WHERE tenant_id = $1 AND name = $2)`, tenant, collection).Scan(&found); err != nil {
		return Scope{}, fmt.Errorf("replay scope: %w", err)
	}
	if !found {
		return Scope{}, ErrNoLayer
	}
	return Scope{TenantID: tenant, Collections: []string{collection}}, nil
}

// TenantScope is a whole tenant's scope, ErrNoLayer without the tenant.
func (s *Store) TenantScope(ctx context.Context, tenant uuid.UUID) (Scope, error) {
	var found bool
	if err := s.pool.QueryRow(auth.WithActingTenant(ctx, tenant),
		`SELECT EXISTS (SELECT 1 FROM tenants WHERE id = $1)`, tenant).Scan(&found); err != nil {
		return Scope{}, fmt.Errorf("replay scope: %w", err)
	}
	if !found {
		return Scope{}, ErrNoLayer
	}
	return Scope{TenantID: tenant}, nil
}

// BucketScopes are the collections now bound to a bucket, by tenant, of every
// tenant: only for a caller that may read across them. ErrNoLayer without the
// bucket.
func (s *Store) BucketScopes(ctx context.Context, backend, bucket string) ([]Scope, error) {
	rows, err := s.pool.Query(auth.WithCrossTenantRead(ctx), `
SELECT c.tenant_id, COALESCE(array_agg(c.name ORDER BY c.name) FILTER (WHERE c.name IS NOT NULL), '{}')
  FROM buckets b
  JOIN storage_backends sb ON sb.id = b.backend_id
  LEFT JOIN collections c ON c.bucket_id = b.id
 WHERE sb.name = $1 AND b.name = $2
 GROUP BY c.tenant_id
 ORDER BY c.tenant_id`, backend, bucket)
	if err != nil {
		return nil, fmt.Errorf("replay scope: %w", err)
	}
	defer rows.Close()
	var scopes []Scope
	found := false
	for rows.Next() {
		found = true
		var tenant *uuid.UUID
		var names []string
		if err := rows.Scan(&tenant, &names); err != nil {
			return nil, fmt.Errorf("replay scope: %w", err)
		}
		if tenant != nil {
			scopes = append(scopes, Scope{TenantID: *tenant, Collections: names})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("replay scope: %w", err)
	}
	if !found {
		return nil, ErrNoLayer
	}
	return scopes, nil
}

// RecordedGroup is one group's decisions over an interval.
type RecordedGroup struct {
	GroupKey
	Calls int64
	// Exists: its collection does, or it names none.
	Exists bool
}

// Recorded is what was recorded of a scope over an interval.
type Recorded struct {
	// Groups are the busiest first, at most the number asked for.
	Groups []RecordedGroup
	// TotalGroups and Calls are of every group, and From the hour of the
	// first: nil without one.
	TotalGroups int
	Calls       int64
	From        *time.Time
}

// RecordedInput is an input as it was stored.
type RecordedInput struct {
	// Group is its index in the groups asked for.
	Group      int
	Version    int16
	Input      []byte
	First      time.Time
	Last       time.Time
	PolicyHash [32]byte
}

// Decode is the request, and false for an input this version cannot read: a
// newer one wrote it, or an action it names is gone.
func (i *RecordedInput) Decode() (cedar.DecisionRequest, bool) {
	if i.Version != InputVersion {
		return cedar.DecisionRequest{}, false
	}
	req, err := DecodeInput(i.Input)
	return req, err == nil
}

// Reader reads one tenant's record as of one moment.
type Reader struct {
	tx    pgx.Tx
	scope Scope
	in    Interval
}

// Read has f read scope's record over in.
func (s *Store) Read(ctx context.Context, scope Scope, in Interval, f func(ctx context.Context, r *Reader) error) error {
	ctx = auth.WithActingTenant(ctx, scope.TenantID)
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly},
		func(tx pgx.Tx) error { return f(ctx, &Reader{tx: tx, scope: scope, in: in}) })
}

// Groups returns the scope's groups, at most limit of them.
func (r *Reader) Groups(ctx context.Context, limit int) (*Recorded, error) {
	rows, err := r.tx.Query(ctx, `
SELECT g.collection, g.principal, g.action, g.allowed, sum(g.calls)::bigint,
       g.collection = '' OR EXISTS (SELECT 1 FROM collections c WHERE c.tenant_id = $1 AND c.name = g.collection),
       count(*) OVER (), (sum(sum(g.calls)) OVER ())::bigint, min(min(g.hour)) OVER ()
  FROM authz_decision_groups g
 WHERE g.tenant_id = $1 AND g.hour >= $2 AND g.hour < $3
   AND ($4::text[] IS NULL OR g.collection = ANY ($4))
 GROUP BY g.collection, g.principal, g.action, g.allowed
 ORDER BY sum(g.calls) DESC, g.collection, g.principal, g.action, g.allowed
 LIMIT $5`, r.scope.TenantID, r.in.From, r.in.To, r.scope.Collections, limit)
	if err != nil {
		return nil, fmt.Errorf("recorded groups: %w", err)
	}
	defer rows.Close()
	out := &Recorded{}
	for rows.Next() {
		var g RecordedGroup
		if err := rows.Scan(&g.Collection, &g.Principal, &g.Action, &g.Allowed, &g.Calls, &g.Exists,
			&out.TotalGroups, &out.Calls, &out.From); err != nil {
			return nil, fmt.Errorf("recorded groups: %w", err)
		}
		out.Groups = append(out.Groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("recorded groups: %w", err)
	}
	return out, nil
}

// Inputs calls f with groups' inputs, the newest of each group first and at
// most limit in all. Every group gets an equal share before any gets more.
func (r *Reader) Inputs(ctx context.Context, groups []GroupKey, limit int, f func(*RecordedInput) error) error {
	left := make([]int, len(groups))
	for i := range left {
		left[i] = i
	}
	for offset := 0; limit > 0 && len(left) > 0; {
		share := max(1, limit/len(left))
		left = left[:min(len(left), limit)]
		got, err := r.inputs(ctx, groups, left, offset, share, f)
		if err != nil {
			return err
		}
		more := left[:0]
		for _, i := range left {
			limit -= got[i]
			if got[i] == share {
				more = append(more, i)
			}
		}
		left = more
		offset += share
	}
	return nil
}

// inputs calls f with up to share inputs past offset of each of groups' which,
// and returns how many each had.
func (r *Reader) inputs(ctx context.Context, groups []GroupKey, which []int, offset, share int, f func(*RecordedInput) error) (map[int]int, error) {
	n := len(which)
	collections, principals, actions := make([]string, 0, n), make([]string, 0, n), make([]string, 0, n)
	allowed := make([]bool, 0, n)
	for _, i := range which {
		collections = append(collections, groups[i].Collection)
		principals = append(principals, groups[i].Principal)
		actions = append(actions, groups[i].Action)
		allowed = append(allowed, groups[i].Allowed)
	}
	rows, err := r.tx.Query(ctx, `
SELECT g.n, i.input_version, i.input, i.first_at, i.last_at, i.policy_hash
  FROM unnest($4::text[], $5::text[], $6::text[], $7::boolean[])
       WITH ORDINALITY AS g(collection, principal, action, allowed, n)
 CROSS JOIN LATERAL (
       SELECT d.input_version, d.input, d.first_at, d.last_at, d.policy_hash
         FROM authz_decision_inputs d
        WHERE d.tenant_id = $1 AND d.first_at >= $2 AND d.first_at < $3
          AND d.collection = g.collection AND d.principal = g.principal
          AND d.action = g.action AND d.allowed = g.allowed
        ORDER BY d.first_at DESC, d.id
       OFFSET $8 LIMIT $9) i`,
		r.scope.TenantID, r.in.From, r.in.To, collections, principals, actions, allowed, offset, share)
	if err != nil {
		return nil, fmt.Errorf("recorded inputs: %w", err)
	}
	defer rows.Close()
	got := map[int]int{}
	for rows.Next() {
		var in RecordedInput
		var ordinal int
		var hash []byte
		if err := rows.Scan(&ordinal, &in.Version, &in.Input, &in.First, &in.Last, &hash); err != nil {
			return nil, fmt.Errorf("recorded inputs: %w", err)
		}
		in.Group = which[ordinal-1]
		copy(in.PolicyHash[:], hash)
		got[in.Group]++
		if err := f(&in); err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("recorded inputs: %w", err)
	}
	return got, nil
}

// NotRecorded is how many of the tenant's decisions the record lacks.
func (r *Reader) NotRecorded(ctx context.Context) (int64, error) {
	var n int64
	err := r.tx.QueryRow(ctx, `
SELECT COALESCE(sum(not_recorded), 0)::bigint FROM authz_recorder_coverage
 WHERE tenant_id = $1 AND hour >= $2 AND hour < $3`, r.scope.TenantID, r.in.From, r.in.To).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("recorder coverage: %w", err)
	}
	return n, nil
}

// RolesCoverage is what the recording roles report of themselves: the
// decisions they lost without knowing whose they were, and the hours of in
// already over at now in which one of them did not record. Only a role that
// recorded within in is missed; with none, every hour is.
func (s *Store) RolesCoverage(ctx context.Context, in Interval, now time.Time) (lost int64, missed int, err error) {
	end := in.To
	// The last window of an hour is written up to a window after it.
	if h := hourOf(now.Add(-2 * window)); h.Before(end) {
		end = h
	}
	var covered int
	hours := max(0, int(end.Sub(in.From)/time.Hour))
	err = s.pool.QueryRow(ctx, `
WITH seen AS (
     SELECT hour, count(DISTINCT role) AS roles, sum(not_recorded) AS lost
       FROM authz_recorder_coverage
      WHERE tenant_id IS NULL AND hour >= $1 AND hour < $2
      GROUP BY hour),
     expected AS (
     SELECT count(DISTINCT role) AS roles
       FROM authz_recorder_coverage
      WHERE tenant_id IS NULL AND hour >= $1 AND hour < $2)
SELECT COALESCE(sum(s.lost), 0)::bigint,
       (count(*) FILTER (WHERE s.hour < $3 AND s.roles = e.roles))::int
  FROM seen s CROSS JOIN expected e`, in.From, in.To, end).Scan(&lost, &covered)
	if err != nil {
		return 0, 0, fmt.Errorf("recorder coverage: %w", err)
	}
	return lost, hours - covered, nil
}
