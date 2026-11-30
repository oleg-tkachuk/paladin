package operations

import (
	"context"
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/batchh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
)

// A batch copy reads each source at the path its row records and writes the
// copy at the one path chosen for the new row, which the row records
// (ADR-0052).
func TestCopyOneUsesTheRecordedPathsOfBothRows(t *testing.T) {
	st := &copyFakeStorage{}
	repo := &copyFakeRepo{created: objecth.Object{ObjectID: uuid.New()}}
	e := &BatchCopyExecutor{Objects: repo, Storage: st, Transitions: &copyFakeTransitioner{}}
	tenantID, src := uuid.New(), availableSrc()
	if err := e.copyOne(context.Background(), copyJob{args: batchh.BatchCopyArgs{TenantID: tenantID, DstCollection: "dst"}, src: src, dstKey: "k"}); err != nil {
		t.Fatalf("copyOne: %v", err)
	}
	if len(st.from) != 1 || st.from[0].Path.String() != src.StorageKey {
		t.Fatalf("copied from %+v, want the source's recorded %s", st.from, src.StorageKey)
	}
	want, err := objecth.NewObjectPath(tenantID, repo.args.ObjectID, "k")
	if err != nil {
		t.Fatal(err)
	}
	if repo.args.Path != want {
		t.Fatalf("the new row records %s, want %s", repo.args.Path, want)
	}
	if len(st.to) != 1 || st.to[0].Path != want {
		t.Fatalf("copied to %+v, want the new row's %s", st.to, want)
	}
}
