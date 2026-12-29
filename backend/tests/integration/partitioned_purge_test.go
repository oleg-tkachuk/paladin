//go:build integration

package integration

import (
	"context"
	"fmt"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/middleware"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/tests/integration/pgharness"
)

// A ctid addresses a row within one partition, so rows of different partitions
// share it. A purge that matches on ctid alone deletes the current row at the
// same position as an expired one. These tests put expired and current rows at
// the same positions of two partitions and require the current ones to survive.

const rowsPerPartition = 3

// addDayPartition gives table a partition holding exactly the UTC day of at.
func addDayPartition(t *testing.T, pool *pgxpool.Pool, table string, at time.Time) {
	t.Helper()
	from := at.UTC().Truncate(24 * time.Hour)
	name := pgx.Identifier{table + "_" + from.Format("20060102")}.Sanitize()
	if _, err := pool.Exec(context.Background(), fmt.Sprintf(
		`CREATE TABLE %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
		name, pgx.Identifier{table}.Sanitize(),
		from.Format(time.RFC3339), from.Add(24*time.Hour).Format(time.RFC3339),
	)); err != nil {
		t.Fatalf("create partition of %s: %v", table, err)
	}
}

// requireSharedCtids fails unless every expired row shares its ctid with a
// current one; without that the purge has nothing to get wrong.
func requireSharedCtids(t *testing.T, pool *pgxpool.Pool, table string) {
	t.Helper()
	var rows, positions int
	if err := pool.QueryRow(context.Background(), fmt.Sprintf(
		`SELECT count(*), count(DISTINCT ctid) FROM %s`, pgx.Identifier{table}.Sanitize(),
	)).Scan(&rows, &positions); err != nil {
		t.Fatalf("count ctids of %s: %v", table, err)
	}
	if rows != 2*rowsPerPartition || positions != rowsPerPartition {
		t.Fatalf("%s has %d rows at %d positions, want %d at %d",
			table, rows, positions, 2*rowsPerPartition, rowsPerPartition)
	}
}

func TestAuditPurge_KeepsCurrentRowsOfOtherPartitions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := pgharness.Setup(t)
	tenant := mustCreateTenant(t, h.PoolMigrate, "audit-purge")
	repo := adapters.NewAuditRepoV2(sqlc.New(h.PoolMigrate), nil)

	now := time.Now().UTC()
	expired := now.Add(-10 * 24 * time.Hour)
	var kept []uuid.UUID
	for _, at := range []time.Time{expired, now} {
		addDayPartition(t, h.PoolMigrate, "audit_log", at)
		for range rowsPerPartition {
			entry := auditFixture(tenant)
			entry.At = at
			if err := repo.Insert(ctx, entry); err != nil {
				t.Fatalf("insert audit entry: %v", err)
			}
			if at.Equal(now) {
				kept = append(kept, entry.EntryID)
			}
		}
	}
	requireSharedCtids(t, h.PoolMigrate, "audit_log")

	n, err := repo.PurgeOlderThan(ctx, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	if n != rowsPerPartition {
		t.Errorf("purge deleted %d rows, want the %d expired ones", n, rowsPerPartition)
	}
	for _, id := range kept {
		if _, err := repo.Get(ctx, id); err != nil {
			t.Errorf("current audit entry %s after the purge: %v", id, err)
		}
	}
}

func TestIdempotencyPurge_KeepsLiveKeysOfOtherPartitions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := pgharness.Setup(t)
	tenant := mustCreateTenant(t, h.PoolMigrate, "idempotency-purge")
	queries := sqlc.New(h.PoolMigrate)
	repo := adapters.NewIdempotencyRepo(queries)

	const method = "/paladin.test/Create"
	now := time.Now().UTC()
	live := now.Add(24 * time.Hour)
	for _, expiresAt := range []time.Time{now.Add(-10 * 24 * time.Hour), live} {
		addDayPartition(t, h.PoolMigrate, "idempotency_keys", expiresAt)
		for i := range rowsPerPartition {
			key := fmt.Sprintf("%d-%d", expiresAt.Unix(), i)
			rec := middleware.IdempotencyRecord{Response: []byte("response"), RequestHash: []byte("hash")}
			if err := repo.Put(ctx, middleware.IdempotencyKey{TenantID: tenant, Method: method, Key: key}, uuid.New(), rec, expiresAt); err != nil {
				t.Fatalf("put %s: %v", key, err)
			}
		}
	}
	requireSharedCtids(t, h.PoolMigrate, "idempotency_keys")

	n, err := queries.PurgeExpiredIdempotencyKeys(ctx)
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	if n != rowsPerPartition {
		t.Errorf("purge deleted %d rows, want the %d expired ones", n, rowsPerPartition)
	}
	for i := range rowsPerPartition {
		key := fmt.Sprintf("%d-%d", live.Unix(), i)
		_, found, err := repo.Get(ctx, middleware.IdempotencyKey{TenantID: tenant, Method: method, Key: key})
		if err != nil {
			t.Fatalf("get %s: %v", key, err)
		}
		if !found {
			t.Errorf("the purge deleted the live key %s", key)
		}
	}
}
