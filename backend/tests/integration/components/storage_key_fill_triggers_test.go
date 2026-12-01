//go:build integration

package components

import (
	"context"
	"strings"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// beforeFillTriggersDropped is the last migration under which an insert
// without a storage key was filled in the earlier layout (ADR-0052, stage 4).
const beforeFillTriggersDropped = 143

// fillTriggers are the triggers migration 144 drops.
var fillTriggers = []string{
	"objects_fill_storage_key", "multipart_uploads_fill_storage_key", "pending_purges_fill_storage_key",
}

// fillTriggerCount counts the fill triggers present.
func fillTriggerCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_trigger WHERE tgname = ANY($1)`, fillTriggers).Scan(&n); err != nil {
		t.Fatalf("count triggers: %v", err)
	}
	return n
}

// The migration is refused while a purge debt names a key a live object
// holds: without the referee the purge would delete that object's bytes. Once
// the debt is paid it applies, and the fill triggers are gone; down restores
// them.
func TestFillTriggersMigrationWaitsForSharedDebts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgresAt(t, beforeFillTriggersDropped)
	db := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = db.Close() })
	f := seedFixture(t, ctx, pool)
	live := insertObject(t, ctx, pool, f.tenantID, f.collectionID, "shared.txt", "")
	debt := uuid.NewV7()
	mustExec(t, ctx, pool, `INSERT INTO pending_purges (id, tenant_id, object_id, bucket_id, collection_name, path, storage_key)
		SELECT $1, o.tenant_id, $2, o.placement_bucket_id, $3, o.path, o.storage_key FROM objects o WHERE o.id = $4`,
		debt, uuid.NewV7(), f.collection, live)

	err := goose.Up(db, ".")
	if err == nil || !strings.Contains(err.Error(), "name a key a live object holds") {
		t.Fatalf("migrate up with a shared debt = %v, want the refusal", err)
	}
	if n := fillTriggerCount(t, ctx, pool); n != len(fillTriggers) {
		t.Fatalf("%d fill triggers after the refusal, want all %d", n, len(fillTriggers))
	}

	mustExec(t, ctx, pool, `DELETE FROM pending_purges WHERE id = $1`, debt)
	if err := goose.Up(db, "."); err != nil {
		t.Fatalf("migrate up once the debt is paid: %v", err)
	}
	if n := fillTriggerCount(t, ctx, pool); n != 0 {
		t.Errorf("%d fill triggers after up, want 0", n)
	}

	if err := goose.DownTo(db, ".", beforeFillTriggersDropped); err != nil {
		t.Fatalf("migrate down to %d: %v", beforeFillTriggersDropped, err)
	}
	if n := fillTriggerCount(t, ctx, pool); n != len(fillTriggers) {
		t.Errorf("%d fill triggers after down, want %d", n, len(fillTriggers))
	}
	filled := insertObject(t, ctx, pool, f.tenantID, f.collectionID, "filled.txt", "")
	if got, want := scanKey(t, ctx, pool, `SELECT storage_key FROM objects WHERE id = $1`, filled),
		compose(t, f.tenantID, f.collection, "filled.txt"); got != want {
		t.Errorf("down: a row inserted without a key got %q, want %q", got, want)
	}
}
