//go:build integration

package integration

import (
	"encoding/json"
	"testing"
	"time"
	"uuid"

	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/batchh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/uploadpolicy"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker/operations"
	"github.com/oleg-tkachuk/paladin/backend/tests/integration/pgharness"
)

// A batch copy announces each object it creates as CopyObject does, naming
// the source, for the submitter of the batch; a reissue that finds the copy
// made announces nothing. On the app pool, as the runner runs it, so the
// reads and writes behind the event are ones row-level security admits.
func TestBatchExecutor_CopyAnnouncesEachObject(t *testing.T) {
	const submitter = "user:submitter"
	h := pgharness.Setup(t)
	tenantID := mustCreateTenant(t, h.PoolMigrate, "batch-copy-events")
	mustCreateCollection(t, h.PoolMigrate, tenantID, "src")
	mustCreateCollection(t, h.PoolMigrate, tenantID, "dst")
	src := mustInsertAvailableObject(t, h.PoolMigrate, tenantID, "src", "a")

	q := sqlc.New(h.PoolApp)
	objects := adapters.NewObjectRepo(q, h.PoolApp)
	exec := &operations.BatchCopyExecutor{
		Objects: objects, Pending: objects, Storage: &copyOnlyStorage{},
		Operations:  adapters.NewOperationRepo(q, h.PoolApp),
		Transitions: statemachine.New(h.PoolApp),
		Events:      worker.NewEventRecorder(zap.NewNop()),
		PendingTTL:  time.Minute,
		Limits: uploadpolicy.Limits{
			MaxObjectSize: 1 << 30, MaxMultipartSize: 1 << 40,
			MinPartSize: uploadpolicy.S3MinPartSize, MaxPartSize: uploadpolicy.S3MaxPartSize, MaxParts: uploadpolicy.S3MaxParts,
		},
	}
	md, err := json.Marshal(batchh.BatchCopyArgs{
		TenantID: tenantID, SrcCollection: "src", DstCollection: "dst", ObjectIDs: []uuid.UUID{src},
	})
	if err != nil {
		t.Fatal(err)
	}
	for run, want := range []batchCounts{{Total: 1, Succeeded: 1}, {Total: 1, Succeeded: 1, AlreadyApplied: 1}} {
		body, err := exec.Execute(asTenant(tenantID), operationh.Operation{
			OperationID: uuid.New(), TenantID: tenantID, InitiatorSubject: submitter, Metadata: md,
		})
		if err != nil {
			t.Fatalf("run %d: %v", run+1, err)
		}
		if got := decodeCounts(t, body); got != want {
			t.Fatalf("run %d = %+v, want %+v", run+1, got, want)
		}
	}

	var n int
	if err := h.PoolMigrate.QueryRow(t.Context(),
		`SELECT count(*) FROM event_outbox WHERE tenant_id = $1 AND event_type = $2`,
		tenantID, eventtype.ObjectUploaded).Scan(&n); err != nil {
		t.Fatalf("count the events: %v", err)
	}
	if n != 1 {
		t.Fatalf("%d upload events, want the one copy's", n)
	}
	var evt worker.Event
	if err := h.PoolMigrate.QueryRow(t.Context(),
		`SELECT event_payload FROM event_outbox WHERE tenant_id = $1 AND event_type = $2`,
		tenantID, eventtype.ObjectUploaded).Scan(&evt); err != nil {
		t.Fatalf("read the event: %v", err)
	}
	if evt.ActorSubject != submitter {
		t.Errorf("actor = %q, want the batch's submitter", evt.ActorSubject)
	}
	p := evt.Payload
	if p[eventtype.PayloadCollection] != "dst" || p[eventtype.PayloadKey] != "a" ||
		p[eventtype.PayloadSizeBytes] != float64(availableObjectSize) || p[eventtype.PayloadETag] != "etag" ||
		p[eventtype.PayloadSource] != eventtype.UploadSourceCopy ||
		p[eventtype.PayloadSourceCollection] != "src" || p[eventtype.PayloadSourceObjectID] != src.String() {
		t.Errorf("payload = %v, want the copy and its source", p)
	}
}
