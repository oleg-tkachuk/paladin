//go:build integration

package components

import (
	"bytes"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"
)

// A download may name one of the object's versions (ADR-0054, stage 3a): it
// reads that version's own bytes; a version with none to read is NotFound.
func TestADownloadReadsTheVersionItNames(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	first, second := []byte("first version"), []byte("second version, longer")
	objectID := uploadThrough(t, v.ctx, v.h, v.f, first).Object.ObjectID
	uploadThrough(t, v.ctx, v.h, v.f, second)
	versions := objectVersions(t, v.ctx, v.pool, objectID)
	if len(versions) != 2 {
		t.Fatalf("versions = %+v, want two", versions)
	}

	if got := downloadVersion(t, v.ctx, v.h, v.f, objectID, versions[0].id.String()); !bytes.Equal(got, first) {
		t.Fatalf("the older version serves %q, want %q", got, first)
	}
	if got := downloadVersion(t, v.ctx, v.h, v.f, objectID, versions[1].id.String()); !bytes.Equal(got, second) {
		t.Fatalf("the current version by id serves %q, want %q", got, second)
	}
	if got := download(t, v.ctx, v.h, v.f, objectID); !bytes.Equal(got, second) {
		t.Fatalf("no version named serves %q, want the current %q", got, second)
	}

	// A delete marker and a version recorded with no key have no bytes; a
	// version of another object is not this one's.
	marker, keyless := uuid.NewV7(), uuid.NewV7()
	mustExec(t, v.ctx, v.pool, `INSERT INTO object_versions (id, tenant_id, object_id, is_delete_marker) VALUES ($1, $2, $3, true)`,
		marker, v.f.tenantID, objectID)
	mustExec(t, v.ctx, v.pool, `INSERT INTO object_versions (id, tenant_id, object_id) VALUES ($1, $2, $3)`,
		keyless, v.f.tenantID, objectID)
	otherID := insertObject(t, v.ctx, v.pool, v.f.tenantID, v.f.collectionID, "other.txt", v.f.tenantID.String()+"/_other/other.txt")
	other := uuid.NewV7()
	mustExec(t, v.ctx, v.pool, `INSERT INTO object_versions (id, tenant_id, object_id, storage_key) VALUES ($1, $2, $3, $4)`,
		other, v.f.tenantID, otherID, v.f.tenantID.String()+"/_other/other.txt")
	for name, id := range map[string]uuid.UUID{"a delete marker": marker, "a keyless version": keyless, "another object's version": other} {
		_, err := v.h.DownloadObject(v.ctx, v.f.collection, objectID.String(), id.String(), urlKeyTTL, "", false)
		if connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("a download of %s = %v, want NotFound", name, err)
		}
	}
}
