//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/batchh"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/tests/integration/pgharness"
	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"
)

// recordingSubmitter keeps the metadata of the one batch submitted.
type recordingSubmitter struct{ meta []byte }

func (r *recordingSubmitter) Submit(_ context.Context, _ string, md []byte) (uuid.UUID, error) {
	r.meta = md
	return uuid.NewV7(), nil
}

// A filter selection is read from the store on the runtime pool, as a
// listing is: the batch's collection only, its tenant only, and the one
// state the batch acts on — live objects for a delete, trashed ones for a
// restore, never one still uploading.
func TestBatchFilterSelection_OnTheAppPool(t *testing.T) {
	h := pgharness.Setup(t)
	tenant := mustCreateTenant(t, h.PoolMigrate, "batch-select")
	other := mustCreateTenant(t, h.PoolMigrate, "batch-select-other")
	mustCreateCollection(t, h.PoolMigrate, tenant, "docs")
	mustCreateCollection(t, h.PoolMigrate, tenant, "else")
	mustCreateCollection(t, h.PoolMigrate, other, "docs")
	insert := func(tid uuid.UUID, collection, key, state string) uuid.UUID {
		t.Helper()
		size := int64(availableObjectSize)
		row := objectrow.Row{TenantID: tid, Collection: collection, Path: key, State: state, ChecksumAlgorithm: 1}
		if state != objectrow.StatePending {
			row.SizeBytes, row.ETag, row.CommittedAt = &size, objectrow.Ptr("etag"), objectrow.Ptr(time.Now())
		}
		if state == objectrow.StateDeleted {
			row.TerminatedAt = objectrow.Ptr(time.Now())
		}
		id, err := objectrow.Insert(context.Background(), h.PoolMigrate, row)
		if err != nil {
			t.Fatalf("insert %s: %v", key, err)
		}
		return id
	}
	live1 := insert(tenant, "docs", "r/1", objectrow.StateAvailable)
	live2 := insert(tenant, "docs", "r/2", objectrow.StateAvailable)
	trashed := insert(tenant, "docs", "r/3", objectrow.StateDeleted)
	insert(tenant, "docs", "r/4", objectrow.StatePending)
	insert(tenant, "docs", "s/5", objectrow.StateAvailable)
	insert(tenant, "else", "r/6", objectrow.StateAvailable)
	insert(other, "docs", "r/7", objectrow.StateAvailable)

	objects := adapters.NewObjectRepo(sqlc.New(h.PoolApp), h.PoolApp)
	ctx := auth.WithActingTenant(
		auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "tester", TenantID: tenant}), tenant)
	selected := func(t *testing.T, submit func(*batchh.Handler) error) []uuid.UUID {
		t.Helper()
		sub := &recordingSubmitter{}
		if err := submit(batchh.NewHandler(sub, allowAll{}, objects, objects)); err != nil {
			t.Fatalf("submit: %v", err)
		}
		var md struct{ ObjectIDs []uuid.UUID }
		if err := json.Unmarshal(sub.meta, &md); err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(md.ObjectIDs, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
		return md.ObjectIDs
	}
	sorted := func(ids ...uuid.UUID) []uuid.UUID {
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
		return ids
	}

	got := selected(t, func(h *batchh.Handler) error {
		_, err := h.BatchDelete(ctx, batchh.BatchDeleteArgs{Collection: "docs", Filter: `key.startsWith("r/")`})
		return err
	})
	if want := sorted(live1, live2); !slices.Equal(got, want) {
		t.Fatalf("delete selected %v, want the live r/ objects %v", got, want)
	}
	got = selected(t, func(h *batchh.Handler) error {
		_, err := h.BatchRestoreObjects(ctx, batchh.BatchRestoreObjectsArgs{Collection: "docs", Filter: `key.startsWith("r/")`})
		return err
	})
	if want := []uuid.UUID{trashed}; !slices.Equal(got, want) {
		t.Fatalf("restore selected %v, want the trashed r/ object %v", got, want)
	}
}
