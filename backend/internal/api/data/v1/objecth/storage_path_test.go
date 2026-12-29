package objecth

import (
	"context"
	"strings"
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
)

// A copy reads its source at the path the source's row records and writes
// the destination at the one path chosen for its new row (ADR-0052).
func TestCopyUsesTheRecordedPathsOfBothRows(t *testing.T) {
	sm := &fakeStateMachine{changed: true}
	repo := &completeRepo{}
	storage := &sourceRecordingStorage{}
	h, _, _, _, ctx, tenantID := tailHandler(t, repo, storage, sm)
	repo.obj = placedAway(copySource(tenantID))
	if _, err := h.CopyObject(ctx, CopyObjectInput{
		SourceCollection: "src", SourceObjectID: repo.obj.ObjectID.String(), DestCollection: "dst",
	}); err != nil {
		t.Fatalf("CopyObject: %v", err)
	}
	if want := rowPath(t, repo.obj); storage.src == nil || storage.src.Path != want {
		t.Fatalf("copied from %+v, want the source's recorded %s", storage.src, want)
	}
	if repo.created == nil {
		t.Fatal("no destination row was created")
	}
	want, err := NewObjectPath(tenantID, repo.created.ObjectID, repo.obj.Key)
	if err != nil {
		t.Fatal(err)
	}
	if repo.created.Path != want {
		t.Fatalf("the destination row records %+v, want %s", repo.created, want)
	}
	if storage.dst == nil || storage.dst.Path != want {
		t.Fatalf("copied to %+v, want the destination row's %s", storage.dst, want)
	}
}

// A download is signed for the path the object's row records.
func TestDownloadSignsTheRecordedPath(t *testing.T) {
	h, storage, _, ctx := downloadHandler(t, statemachine.StateAvailable)
	if _, err := h.DownloadObject(ctx, "docs", uuid.New().String(), "", 0, "", false); err != nil {
		t.Fatalf("DownloadObject: %v", err)
	}
	if got := storage.got.Path.String(); !strings.Contains(got, "/_") || !strings.HasSuffix(got, "/report.pdf") {
		t.Fatalf("signed %q, want the row's own path, not one composed from docs/report.pdf", got)
	}
}

// pathDeleteStorage records the path of each delete.
type pathDeleteStorage struct {
	noopStorage
	deleted []storagepath.Path
}

func (s *pathDeleteStorage) DeleteObject(_ context.Context, _, _ string, path storagepath.Path) error {
	s.deleted = append(s.deleted, path)
	return nil
}

// A permanent delete owes, and deletes, the bytes at the path the row
// records.
func TestPermanentDeleteOwesTheRecordedPath(t *testing.T) {
	tenantID := uuid.New()
	repo := &purgeRepo{obj: recorded(Object{ObjectID: uuid.New(), TenantID: tenantID, Collection: "docs", Key: "a.txt"})}
	storage := &pathDeleteStorage{}
	h := newPurgeHandler(t, repo, storage)
	if err := h.DeleteObject(purgeCtx(tenantID), "docs", repo.obj.ObjectID.String(), "1", true, false); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	if len(repo.enqueued) != 1 || repo.enqueued[0].StorageKey != repo.obj.StorageKey {
		t.Fatalf("debts %+v, want one naming %s", repo.enqueued, repo.obj.StorageKey)
	}
	if want := rowPath(t, repo.obj); len(storage.deleted) != 1 || storage.deleted[0] != want {
		t.Fatalf("deleted %v, want %s", storage.deleted, want)
	}
}
