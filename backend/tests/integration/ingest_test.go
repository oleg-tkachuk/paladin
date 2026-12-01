//go:build integration

// E2E for the ingest plane: SeaweedFS-shaped webhook payload → ingest
// worker → statemachine.PromoteToAvailable → row state flipped to
// AVAILABLE. Validates the full chain that the unit tests cover in
// pieces (parse, dedup, handler) against a real Postgres so the SQL
// columns, FK chain, and statemachine guards are exercised together.
//
// HTTP-layer (driver_webhook) coverage stays in the unit tests —
// HMAC verification, body cap, method-not-allowed are framework
// concerns that the integration harness wouldn't add value to.
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/eventingest"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/tests/integration/pgharness"
)

// TestIngest_SeaweedFSWebhookPromotesPending — the canonical flow:
//  1. seed a tenant, collection, PENDING object
//  2. parse a SeaweedFS-shape webhook payload through the source
//     adapter
//  3. dispatch through Worker (dedup row + handler call)
//  4. assert the object row flipped to AVAILABLE and the dedup
//     row exists exactly once
//  5. replay the same event — second call must be a no-op (dedup
//     kicks in)
func TestIngest_SeaweedFSWebhookPromotesPending(t *testing.T) {
	h := pgharness.Setup(t)
	ctx := context.Background()

	tenantID := mustCreateTenant(t, h.PoolMigrate, "ingest-tenant")
	mustCreateCollection(t, h.PoolMigrate, tenantID, "docs")
	objectID := mustInsertPendingObject(t, h.PoolMigrate, tenantID, "docs", "report.pdf")

	q := sqlc.New(h.PoolMigrate)
	worker := &eventingest.Worker{
		Driver: nil, // we drive Deliver directly; the HTTP layer is unit-tested
		Handler: &eventingest.PromoteHandler{
			Lookup:       q,
			Transitioner: statemachine.New(h.PoolMigrate),
		},
		Dedup: &eventingest.PgxDedupStore{Q: q},
	}

	source := &eventingest.SeaweedFSSource{
		BucketName: ingestTestBucket,
		URI:        "seaweedfs://primary",
	}
	payload := seaweedFSWebhook(tenantID, "create")

	evs, err := source.Parse(payload, "application/json")
	if err != nil || len(evs) != 1 {
		t.Fatalf("source parse: %d events, %v", len(evs), err)
	}
	ev := evs[0]
	if ev.SubjectFields.TenantID != tenantID.String() {
		t.Fatalf("parsed tenant_id = %s, want %s", ev.SubjectFields.TenantID, tenantID)
	}

	if err := worker.Deliver(ctx, ev); err != nil {
		t.Fatalf("worker.Deliver: %v", err)
	}

	if state := mustObjectState(t, h.PoolMigrate, objectID); state != "AVAILABLE" {
		t.Errorf("object state = %s, want AVAILABLE", state)
	}
	if n := mustCountIngested(t, h.PoolMigrate); n != 1 {
		t.Errorf("ingested_events = %d, want 1", n)
	}

	// Replay: same event id → dedup hit, handler not invoked again.
	if err := worker.Deliver(ctx, ev); err != nil {
		t.Fatalf("worker.Deliver replay: %v", err)
	}
	if n := mustCountIngested(t, h.PoolMigrate); n != 1 {
		t.Errorf("ingested_events after replay = %d, want 1 (dedup kicked in)", n)
	}
}

// ─── helpers (object lifecycle) ─────────────────────────────────────

func mustInsertPendingObject(t *testing.T, pool *pgxpool.Pool, tenantID uuid.UUID, collection, key string) uuid.UUID {
	t.Helper()
	objID := uuid.New()
	_, err := pool.Exec(context.Background(), `
        INSERT INTO objects (
            id, tenant_id, collection_id, upload_bucket_id, path, state,
            content_type, checksum_algorithm, presign_expires_at
        , storage_key)
        SELECT $1, $2, c.id, c.bucket_id, $4, 'PENDING',
               'application/octet-stream', 1, now() + interval '15 minutes', `+objectrow.EarlierKey("$2", "c.name", "$4")+`
          FROM collections c
         WHERE c.tenant_id = $2 AND c.name = $3
    `, objID, tenantID, collection, key)
	if err != nil {
		t.Fatalf("insert pending object: %v", err)
	}
	return objID
}

func mustObjectState(t *testing.T, pool *pgxpool.Pool, objectID uuid.UUID) string {
	t.Helper()
	var state string
	err := pool.QueryRow(context.Background(),
		`SELECT state::text FROM objects WHERE id = $1`,
		pgtype.UUID{Bytes: objectID, Valid: true},
	).Scan(&state)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("object %s not found", objectID)
		}
		t.Fatalf("query state: %v", err)
	}
	return state
}

func mustCountIngested(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM ingested_events`,
	).Scan(&n); err != nil {
		t.Fatalf("count ingested: %v", err)
	}
	return n
}

// bytesProbe answers a HEAD with a fixed presence.
// ingestTestBucket is the bucket the ingest tests' events name, and
// ingestTestSize the object size they report.
const (
	ingestTestBucket = "paladin-test"
	ingestTestSize   = 1024
)

// seaweedFSWebhook is a webhook body as the SeaweedFS filer posts it for
// docs/report.pdf of tenantID: the full filer path, and the entry the event
// is about — the new one, or for a delete the old one. A fresh commit time
// keeps each event's dedup id its own.
func seaweedFSWebhook(tenantID uuid.UUID, kind string) []byte {
	entry := map[string]any{
		"commit_ts_ns": time.Now().UnixNano(),
		"attributes":   map[string]any{"file_size": ingestTestSize},
	}
	side := "new_entry"
	if kind == "delete" {
		side = "old_entry"
	}
	payload, _ := json.Marshal(map[string]any{
		"key":        fmt.Sprintf("/buckets/%s/%s/docs/report.pdf", ingestTestBucket, tenantID),
		"event_type": kind,
		"message":    map[string]any{side: entry},
	})
	return payload
}

type bytesProbe struct{ found bool }

func (p bytesProbe) HeadPlaced(context.Context, uuid.UUID) (bool, error) {
	return p.found, nil
}

// TestIngest_DeleteEventTrashesAnObjectWhoseBytesAreGone — a delete from the
// bucket moves an available object to the trash once its bytes are missing,
// leaves it alone while they are there, and a later delete event for the
// same key finds nothing to settle.
func TestIngest_DeleteEventTrashesAnObjectWhoseBytesAreGone(t *testing.T) {
	h := pgharness.Setup(t)
	ctx := context.Background()

	tenantID := mustCreateTenant(t, h.PoolMigrate, "ingest-delete-tenant")
	mustCreateCollection(t, h.PoolMigrate, tenantID, "docs")
	objectID := mustInsertPendingObject(t, h.PoolMigrate, tenantID, "docs", "report.pdf")

	q := sqlc.New(h.PoolMigrate)
	sm := statemachine.New(h.PoolMigrate)
	newWorker := func(found bool) *eventingest.Worker {
		return &eventingest.Worker{
			Handler: &eventingest.PromoteHandler{
				Lookup: q, Transitioner: sm, Probe: bytesProbe{found: found}, Deleter: sm,
			},
			Dedup: &eventingest.PgxDedupStore{Q: q},
		}
	}
	source := &eventingest.SeaweedFSSource{BucketName: ingestTestBucket, URI: "seaweedfs://primary"}
	event := func(kind string) eventingest.CloudEvent {
		payload := seaweedFSWebhook(tenantID, kind)
		evs, err := source.Parse(payload, "application/json")
		if err != nil || len(evs) != 1 {
			t.Fatalf("source parse: %d events, %v", len(evs), err)
		}
		return evs[0]
	}

	if err := newWorker(true).Deliver(ctx, event("create")); err != nil {
		t.Fatalf("deliver create: %v", err)
	}
	if err := newWorker(true).Deliver(ctx, event("delete")); err != nil {
		t.Fatalf("deliver delete, bytes present: %v", err)
	}
	if state := mustObjectState(t, h.PoolMigrate, objectID); state != "AVAILABLE" {
		t.Fatalf("state = %s after a delete event with the bytes present, want AVAILABLE", state)
	}
	if err := newWorker(false).Deliver(ctx, event("delete")); err != nil {
		t.Fatalf("deliver delete, bytes gone: %v", err)
	}
	if state := mustObjectState(t, h.PoolMigrate, objectID); state != "DELETED" {
		t.Fatalf("state = %s after the bytes went, want DELETED", state)
	}
	if err := newWorker(false).Deliver(ctx, event("delete")); err != nil {
		t.Fatalf("a delete event for a trashed object: %v", err)
	}
	if state := mustObjectState(t, h.PoolMigrate, objectID); state != "DELETED" {
		t.Errorf("state = %s after a second delete event, want DELETED", state)
	}
}
