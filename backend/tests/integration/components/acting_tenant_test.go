//go:build integration

// The admin plane manages resources that belong to someone else. RLS scopes
// every connection to one tenant, so acting on another tenant's row requires
// swapping that scope — auth.WithActingTenant, read by the RLS pool.
//
// Both directions matter and they fail differently:
//   - a cross-tenant WRITE without the swap trips WITH CHECK and errors;
//   - a cross-tenant READ without it returns zero rows and does not error,
//     because RLS filters. That is the failure that shipped: the console
//     rendered an empty capability list over a populated table.
//
// This test pins both, plus the property that makes the mechanism safe: it
// grants access to exactly one tenant, not to all of them.
package components

import (
	"context"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres"
)

func TestActingTenantScopesRLS(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)

	tenantA, _ := mkTenant(t, ctx, admin, "shared")
	tenantB, _ := mkTenant(t, ctx, admin, "shared")
	seedBucketRow(t, ctx, admin)
	seedCollectionFor(t, ctx, admin, tenantA, "docs-a")
	seedCollectionFor(t, ctx, admin, tenantB, "docs-b")

	// A pool that behaves like the runtime's: RLS on, no BYPASSRLS.
	pool := rlsPool(t, ctx, admin)

	caller := &auth.Principal{TenantID: tenantA}
	base := auth.WithPrincipal(ctx, caller)

	count := func(c context.Context) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(c, `SELECT count(*) FROM collections`).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}

	// Without the swap the caller sees only its own tenant's row.
	if got := count(base); got != 1 {
		t.Errorf("caller's own scope sees %d collections, want 1", got)
	}

	// Acting as B, it sees B's — and still only one, not both.
	actingB := auth.WithActingTenant(base, tenantB)
	if got := count(actingB); got != 1 {
		t.Errorf("acting as B sees %d collections, want 1", got)
	}
	var name string
	if err := pool.QueryRow(actingB, `SELECT name FROM collections`).Scan(&name); err != nil {
		t.Fatalf("read as B: %v", err)
	}
	if name != "docs-b" {
		t.Errorf("acting as B read %q, want docs-b — the scope did not move", name)
	}

	// The write side: inserting B's row from A's context must be rejected
	// without the swap, and accepted with it.
	insert := func(c context.Context, tenant uuid.UUID, collection string) error {
		_, err := pool.Exec(c, `
			INSERT INTO collections (tenant_id, name, bucket_id)
			SELECT $1, $2, b.id FROM buckets b LIMIT 1`, tenant, collection)
		return err
	}
	if err := insert(base, tenantB, "sneaky"); err == nil {
		t.Error("SECURITY: wrote a row for tenant B from tenant A's scope")
	}
	if err := insert(actingB, tenantB, "legit-b"); err != nil {
		t.Errorf("acting as B could not write B's own row: %v", err)
	}

	// Acting as B grants B and nothing more: A's rows are now invisible.
	var visible int
	if err := pool.QueryRow(actingB,
		`SELECT count(*) FROM collections WHERE tenant_id = $1`, tenantA).Scan(&visible); err != nil {
		t.Fatalf("count A from B: %v", err)
	}
	if visible != 0 {
		t.Errorf("acting as B still sees %d of A's collections — the swap widened access "+
			"instead of moving it", visible)
	}
}

const (
	// rlsRolePrefix names the NOBYPASSRLS role rlsPool connects as; the
	// database name follows it.
	rlsRolePrefix = "rls_"
	// rlsRolePassword only has to match between CREATE ROLE and the pool.
	rlsRolePassword = "x"
)

// rlsPool opens a second pool on the same database as a NOBYPASSRLS role,
// mirroring how the runtime connects. The suite's own pool is a superuser,
// for which RLS never engages — which is exactly why this class of bug
// reached a cluster before a test saw it.
//
// Roles are server-wide and every test's database lives on one server, so
// the role is named after the database: parallel tests never share it, and it
// is never dropped — a role holding grants in another database cannot be, and
// the container takes them all with it.
func rlsPool(t *testing.T, ctx context.Context, admin *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	var db string
	if err := admin.QueryRow(ctx, `SELECT current_database()`).Scan(&db); err != nil {
		t.Fatalf("current database: %v", err)
	}
	role := rlsRolePrefix + db
	ident := pgx.Identifier{role}.Sanitize()
	mustExec(t, ctx, admin, `DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '`+role+`') THEN
			CREATE ROLE `+ident+` LOGIN PASSWORD '`+rlsRolePassword+`' NOBYPASSRLS;
		END IF;
	END $$`)
	mustExec(t, ctx, admin, `GRANT USAGE ON SCHEMA public TO `+ident)
	mustExec(t, ctx, admin, `GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO `+ident)
	// What migration 029 grants paladin_app: ListObjects reads through it.
	mustExec(t, ctx, admin, `GRANT EXECUTE ON FUNCTION search_object_ids TO `+ident)
	// What migration 089 grants paladin_app: a folder listing reads through it.
	mustExec(t, ctx, admin, `GRANT EXECUTE ON FUNCTION list_object_prefixes TO `+ident)
	// What migration 086 grants paladin_app: ListAuditLog reads through it.
	mustExec(t, ctx, admin, `GRANT EXECUTE ON FUNCTION list_audit_entry_ids TO `+ident)
	// What migration 139 grants paladin_app: a bucket's delete takes the
	// debts of its upload URLs through it.
	mustExec(t, ctx, admin, `GRANT EXECUTE ON FUNCTION drop_bucket_upload_url_debts TO `+ident)
	// The capabilities, their meter and the tenant budgets are pgstore's, in
	// the limes schema: granted as the migrate step grants paladin_app, by
	// pgstore itself — its tables and the functions its policies call.
	if err := postgres.MigrateLimes(ctx, admin.Config().ConnConfig, role); err != nil {
		t.Fatalf("grant limes to %s: %v", role, err)
	}

	cfg := admin.Config().Copy()
	cfg.ConnConfig.User = role
	cfg.ConnConfig.Password = rlsRolePassword
	p, err := pgxpool.NewWithConfig(ctx, postgres.EnableRLS(cfg))
	if err != nil {
		t.Fatalf("rls pool: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

// The backend and bucket every tenant of these tests binds into.
const (
	actingBackendName = "acting-be"
	actingBucketName  = "acting-bucket"
)

// seedBucketRow registers the bucket the tests' tenants share. Every bucket
// has an owner (ADR-0032); a tenant of its own owns this one, so none of the
// tenants under test owns what the others use, and seedCollectionFor grants
// each one its use.
func seedBucketRow(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	mustExec(t, ctx, pool,
		`INSERT INTO storage_backends (name, kind) VALUES ($1, 's3-compatible')
		 ON CONFLICT (name) DO NOTHING`, actingBackendName)
	owner, _ := mkTenant(t, ctx, pool, "shared")
	mustExec(t, ctx, pool,
		`INSERT INTO buckets (backend_id, name, owner_tenant_id)
		 SELECT sb.id, $2, $3 FROM storage_backends sb WHERE sb.name = $1
		 ON CONFLICT DO NOTHING`, actingBackendName, actingBucketName, owner)
}

func seedCollectionFor(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenant uuid.UUID, name string) {
	t.Helper()
	grantBucket(t, ctx, pool, tenant, actingBackendName, actingBucketName)
	mustExec(t, ctx, pool,
		`INSERT INTO collections (tenant_id, name, bucket_id)
		 SELECT $1, $2, b.id FROM buckets b LIMIT 1`, tenant, name)
}

// TestCrossTenantReadWidensSelectOnly pins the asymmetry that makes the
// escape hatch safe: the flag admits a platform-wide SELECT and has no
// effect on writes, because the policies consult it in USING and never in
// WITH CHECK. A misplaced flag can therefore show too much — never
// cross-write, which is the failure that would actually corrupt data.
func TestCrossTenantReadWidensSelectOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)

	tenantA, _ := mkTenant(t, ctx, admin, "shared")
	tenantB, _ := mkTenant(t, ctx, admin, "shared")
	seedBucketRow(t, ctx, admin)
	seedCollectionFor(t, ctx, admin, tenantA, "docs-a")
	seedCollectionFor(t, ctx, admin, tenantB, "docs-b")

	pool := rlsPool(t, ctx, admin)
	base := auth.WithPrincipal(ctx, &auth.Principal{TenantID: tenantA})

	count := func(c context.Context) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(c, `SELECT count(*) FROM collections`).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}

	if got := count(base); got != 1 {
		t.Errorf("without the flag the caller sees %d collections, want 1", got)
	}
	crossed := auth.WithCrossTenantRead(base)
	if got := count(crossed); got != 2 {
		t.Errorf("with the flag the caller sees %d collections, want both", got)
	}

	// The write side is unmoved: WITH CHECK still pins the row to the
	// connection's tenant, flag or no flag.
	_, err := pool.Exec(crossed, `
		INSERT INTO collections (tenant_id, name, bucket_id)
		SELECT $1, 'smuggled', b.id FROM buckets b LIMIT 1`, tenantB)
	if err == nil {
		t.Error("SECURITY: the cross-tenant READ flag also permitted a write")
	}

	// And it does not survive the connection going back to the pool: a
	// later request without the flag must see its own tenant again.
	if got := count(base); got != 1 {
		t.Errorf("after a flagged query the plain scope sees %d, want 1 — "+
			"the flag leaked across a checkout", got)
	}
}
