//go:build integration

package components

import (
	"bytes"
	"errors"
	"testing"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
)

// A replica follows the version its object reads as (ADR-0054, decision 10):
// an overwrite, a restore of an older version and the delete of the current
// one each copy the now current bytes to the replica's one logical key, and
// no version's own key is copied, current or not.
func TestReplicationFollowsTheCurrentVersion(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	wr := newWorkerReplication(t, t.Context())
	ctx := auth.WithPrincipal(t.Context(), &auth.Principal{Subject: versionUploadSubject, TenantID: wr.f.tenantID})
	mustExec(t, ctx, wr.pool, `UPDATE buckets SET versioning_enabled = true WHERE name = $1`, wr.srcBucket)
	v := versionedFixture{f: wr.f, pool: wr.pool, h: versionUploadHandler(t, wr.pool, wr.router), ctx: ctx}

	first, second := []byte("the first version"), []byte("the second version")
	wr.enable(t, ctx)
	objectID, versions := twoVersions(t, v, first, second)
	older, newer := versions[0].id, versions[1].id
	wr.run(t, ctx)

	replica := wr.dst(versionUploadKey)
	follows := func(step string, want []byte) {
		t.Helper()
		wr.settled(t, ctx)
		if got := wr.read(t, replica); !bytes.Equal(got, want) {
			t.Errorf("after %s the replica holds %q, want %q", step, got, want)
		}
	}
	follows("the overwrite", second)

	if _, err := v.h.RestoreObjectVersion(ctx, v.versionName(objectID, older), v.rv(t, objectID)); err != nil {
		t.Fatalf("RestoreObjectVersion: %v", err)
	}
	follows("the restore", first)

	if _, err := v.h.DeleteObjectVersion(ctx, v.versionName(objectID, older), v.rv(t, objectID), false); err != nil {
		t.Fatalf("DeleteObjectVersion: %v", err)
	}
	follows("the delete of the current version", second)

	key := v.versionKey(t, newer)
	own, err := storagepath.StoredPath(wr.f.tenantID, key)
	if err != nil {
		t.Fatalf("StoredPath(%s): %v", key, err)
	}
	if _, _, _, _, err := wr.router.Head(ctx, wr.dstBackend, wr.dstBucket, own, ""); !errors.Is(err, objecth.ErrStoredObjectNotFound) {
		t.Errorf("HEAD of the current version's own key %s in the destination = %v, want not found", key, err)
	}
}
