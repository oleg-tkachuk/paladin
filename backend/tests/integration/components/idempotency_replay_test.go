//go:build integration

// Regression guard for the FR-008 idempotency-replay bug.
//
// Range-partitioning idempotency_keys on expires_at (now in
// `001_initial_schema.sql`) widened its unique key to
// (tenant_id, method, key, expires_at). But
// PutIdempotencyKey's ON CONFLICT still targeted the old 3-column
// (tenant_id, method, key) tuple — no longer a unique constraint on a
// partitioned table — so every write raised 42P10 ("no unique or exclusion
// constraint matching the ON CONFLICT"). The idempotency interceptor
// swallows Put errors, so memoization silently never happened and admin
// double-submits (CapabilityService.IssueCapability, CreateTenant, …) duplicated
// resources.
//
// A memStore unit test cannot catch this — the failure lives in the SQL
// against the real partitioned schema. This drives the PRODUCTION adapter
// (the exact code path the interceptor uses) against a fully-migrated
// Postgres and proves Put lands and a subsequent Get replays it.
package components

import (
	"context"
	"database/sql"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/tests/testimage"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/oleg-tkachuk/paladin/backend/internal/middleware"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/migrations"
)

func TestIdempotencyReplayAgainstPartitionedTable(t *testing.T) {
	// Not parallel: sets goose's package-level dialect and filesystem.
	ctx := context.Background()

	if err := testimage.Ensure(ctx, testimage.Postgres); err != nil {
		t.Fatalf("ensure image: %v", err)
	}
	pgC, err := tcpostgres.Run(ctx,
		testimage.Postgres,
		tcpostgres.WithDatabase("paladin"),
		tcpostgres.WithUsername("paladin_migrate"),
		tcpostgres.WithPassword("paladin"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).WithStartupTimeout(60*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("postgres start: %v", err)
	}
	t.Cleanup(func() { _ = pgC.Terminate(context.Background()) })

	dsn, err := pgC.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("dsn: %v", err)
	}

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	// 023/024 re-set BYPASSRLS on paladin_migrate; grant it up front so the RLS
	// migrations apply and the tenant seed is not gated.
	if _, err := pool.Exec(ctx, `ALTER ROLE paladin_migrate BYPASSRLS`); err != nil {
		t.Fatalf("bypassrls: %v", err)
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatalf("dialect: %v", err)
	}
	goose.SetBaseFS(migrations.FS)
	// Apply EVERY migration — including the baseline's partitioning — so the schema
	// matches production exactly.
	migrateLimes(t, dsn)
	if err := goose.Up(db, "."); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	tenant := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenants (id, display_name, slug) VALUES ($1, 'Test', 't-idem')`,
		tenant); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}

	repo := adapters.NewIdempotencyRepo(sqlc.New(pool))
	const method = "/paladin.admin.v1.CapabilityService/IssueCapability"
	key := uuid.New().String()
	rec := middleware.IdempotencyRecord{
		Response:    []byte("capability-response-bytes"),
		RequestHash: []byte("request-fingerprint-32-bytes----"),
	}
	exp := time.Now().Add(time.Hour)
	named := func(key string) middleware.IdempotencyKey {
		return middleware.IdempotencyKey{TenantID: tenant, Method: method, Principal: "user:alice", Key: key}
	}
	holder := uuid.New()

	// First write. Before the fix this raised 42P10 and the row never landed.
	if err := repo.Put(ctx, named(key), holder, rec, exp); err != nil {
		t.Fatalf("Put must succeed against the partitioned table; got %v", err)
	}

	// The second submit (same Idempotency-Key) must read the memoized
	// response — this is the replay that collapses a double-submit — and the
	// fingerprint the interceptor compares before replaying.
	got, found, err := repo.Get(ctx, named(key))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !found {
		t.Fatal("memoized response must be found on replay — Put silently failed (the FR-008 bug)")
	}
	if string(got.Response) != string(rec.Response) || string(got.RequestHash) != string(rec.RequestHash) {
		t.Fatalf("replayed record mismatch: response=%q request_hash=%q", got.Response, got.RequestHash)
	}

	// A racing first-writer (same key, same expiry) must be a no-op, not an
	// error — DO NOTHING on the full-PK conflict.
	if err := repo.Put(ctx, named(key), holder, rec, exp); err != nil {
		t.Fatalf("repeat Put must be a no-op, not an error; got %v", err)
	}

	bob := named(key)
	bob.Principal = "user:bob"
	if _, found, err := repo.Get(ctx, bob); err != nil || found {
		t.Errorf("another principal's Get = (found %v, %v), want a miss", found, err)
	}

	// A row written before the principal was recorded matches no one.
	legacyKey := uuid.New().String()
	if _, err := pool.Exec(ctx,
		`INSERT INTO idempotency_keys (tenant_id, method, key, response, response_sha, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		tenant, method, legacyKey, rec.Response, []byte("sha"), exp); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	if _, found, err := repo.Get(ctx, named(legacyKey)); err != nil || found {
		t.Errorf("legacy Get = (found %v, %v), want a miss", found, err)
	}

	checkReservations(t, repo, named)
}

// checkReservations drives one key through what the interceptor does with it.
func checkReservations(t *testing.T, repo *adapters.IdempotencyRepo, named func(string) middleware.IdempotencyKey) {
	t.Helper()
	ctx := context.Background()
	k, first, second := named("reserved"), uuid.New(), uuid.New()
	reserve := func(holder uuid.UUID, ttl time.Duration, want bool) {
		t.Helper()
		got, err := repo.Reserve(ctx, k, holder, ttl)
		if err != nil || got != want {
			t.Fatalf("Reserve = (%v, %v), want %v", got, err, want)
		}
	}
	release := func(holder uuid.UUID) {
		t.Helper()
		if err := repo.Release(ctx, k, holder); err != nil {
			t.Fatalf("Release: %v", err)
		}
	}

	reserve(first, time.Hour, true)
	reserve(second, time.Hour, false)
	release(second) // not its own
	reserve(second, time.Hour, false)
	release(first)

	// A lapsed one is taken over, and its first holder cannot release it.
	reserve(first, -time.Second, true)
	reserve(second, time.Hour, true)
	release(first)
	reserve(first, time.Hour, false)

	// Keeping the response releases the key.
	rec := middleware.IdempotencyRecord{Response: []byte("response")}
	if err := repo.Put(ctx, k, second, rec, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if _, found, err := repo.Get(ctx, k); err != nil || !found {
		t.Fatalf("Get after Put = (found %v, %v)", found, err)
	}
	reserve(first, time.Hour, true)
}
