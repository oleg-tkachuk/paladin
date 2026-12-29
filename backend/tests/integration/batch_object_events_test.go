//go:build integration

package integration

import (
	"encoding/json"
	"slices"
	"testing"
	"uuid"

	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/batchh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker/operations"
	"github.com/oleg-tkachuk/paladin/backend/tests/integration/pgharness"
)

// A batch tag update, a batch move to the trash and a batch restore announce
// each object they change as the single-object RPCs do, for the submitter of
// the batch, and nothing for an object they do not change: one that is not
// there, or one an earlier run changed already. On the app pool, as the
// runner runs them, under row-level security.
func TestBatchExecutors_AnnounceEachObjectTheyChange(t *testing.T) {
	const submitter = "user:submitter"
	h := pgharness.Setup(t)
	tenantID := mustCreateTenant(t, h.PoolMigrate, "batch-object-events")
	mustCreateCollection(t, h.PoolMigrate, tenantID, "docs")
	id := mustInsertAvailableObject(t, h.PoolMigrate, tenantID, "docs", "a")
	ids := []uuid.UUID{id, uuid.New()}

	objects := adapters.NewObjectRepo(sqlc.New(h.PoolApp), h.PoolApp)
	sm := statemachine.New(h.PoolApp)
	rec := worker.NewEventRecorder(zap.NewNop())
	trash := &operations.BatchDeleteExecutor{Objects: objects, Transitions: sm, Events: rec}
	trashArgs := batchh.BatchDeleteArgs{TenantID: tenantID, Collection: "docs", ObjectIDs: ids}

	recorded := func() []worker.Event {
		rows, err := h.PoolMigrate.Query(t.Context(),
			`SELECT event_payload FROM event_outbox WHERE tenant_id = $1 ORDER BY id`, tenantID)
		if err != nil {
			t.Fatalf("read the events: %v", err)
		}
		defer rows.Close()
		var out []worker.Event
		for rows.Next() {
			var evt worker.Event
			if err := rows.Scan(&evt); err != nil {
				t.Fatalf("scan an event: %v", err)
			}
			out = append(out, evt)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("read the events: %v", err)
		}
		return out
	}

	var want []string
	for _, step := range []struct {
		name string
		exec operations.Executor
		args any
		typ  string // "" announces nothing
		says func(payload map[string]any) bool
	}{
		{
			name: "tags", typ: eventtype.ObjectUpdated,
			exec: &operations.BatchUpdateTagsExecutor{Objects: objects, Events: rec},
			args: batchh.BatchUpdateTagsArgs{TenantID: tenantID, Collection: "docs", ObjectIDs: ids, Tags: map[string]string{"env": "prod"}},
			says: func(p map[string]any) bool {
				fields, _ := p[eventtype.PayloadUpdatedFields].([]any)
				return slices.Equal(fields, []any{"tags"})
			},
		},
		{
			name: "trash", exec: trash, args: trashArgs, typ: eventtype.ObjectDeleted,
			says: func(p map[string]any) bool { return p[eventtype.PayloadMode] == eventtype.DeleteModeSoft },
		},
		{name: "trash again", exec: trash, args: trashArgs},
		{
			name: "restore", typ: eventtype.ObjectRestored,
			exec: &operations.BatchRestoreExecutor{Objects: objects, Transitions: sm, Events: rec},
			args: batchh.BatchRestoreObjectsArgs{TenantID: tenantID, Collection: "docs", ObjectIDs: ids},
			says: func(map[string]any) bool { return true },
		},
	} {
		md, err := json.Marshal(step.args)
		if err != nil {
			t.Fatal(err)
		}
		body, err := step.exec.Execute(asTenant(tenantID), operationh.Operation{
			OperationID: uuid.New(), TenantID: tenantID, InitiatorSubject: submitter, Metadata: md,
		})
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got := decodeCounts(t, body); got.Succeeded != 1 || got.Failed != 1 {
			t.Fatalf("%s = %+v, want the object done and the missing one failed", step.name, got)
		}
		if step.typ != "" {
			want = append(want, step.typ)
		}
		events := recorded()
		var got []string
		for _, evt := range events {
			got = append(got, evt.Type)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("after %s the events are %v, want %v", step.name, got, want)
		}
		if step.typ == "" {
			continue
		}
		evt := events[len(events)-1]
		wantName := "storageBackends/primary/buckets/paladin-test/tenants/" + tenantID.String() + "/collections/docs/objects-by-key/a"
		if evt.ActorSubject != submitter || evt.ResourceName != wantName ||
			evt.Payload[eventtype.PayloadObjectID] != id.String() || !step.says(evt.Payload) {
			t.Errorf("%s announced %+v, want the object %s, by %s", step.name, evt, wantName, submitter)
		}
	}
}
