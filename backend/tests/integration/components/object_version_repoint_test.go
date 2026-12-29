//go:build integration

package components

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
)

// twoVersions uploads first and then second to the fixture's key and returns
// the object and its two versions, oldest first.
func twoVersions(t *testing.T, v versionedFixture, first, second []byte) (uuid.UUID, []versionRow) {
	t.Helper()
	objectID := uploadThrough(t, v.ctx, v.h, v.f, first).Object.ObjectID
	uploadThrough(t, v.ctx, v.h, v.f, second)
	versions := objectVersions(t, v.ctx, v.pool, objectID)
	if len(versions) != 2 {
		t.Fatalf("versions = %+v, want two", versions)
	}
	return objectID, versions
}

// versionName is the resource name of one of the fixture's versions.
func (v versionedFixture) versionName(objectID, versionID uuid.UUID) string {
	return fmt.Sprintf("tenants/%s/collections/%s/objects/%s/versions/%s", v.f.tenantID, v.f.collection, objectID, versionID)
}

// rv is the object's resource_version as a request carries it.
func (v versionedFixture) rv(t *testing.T, objectID uuid.UUID) string {
	t.Helper()
	var rv int64
	if err := v.pool.QueryRow(v.ctx, `SELECT resource_version FROM objects WHERE id = $1`, objectID).Scan(&rv); err != nil {
		t.Fatalf("read resource_version: %v", err)
	}
	return fmt.Sprint(rv)
}

// events counts the events of type recorded for the fixture's tenant.
func (v versionedFixture) events(t *testing.T, eventType string) int {
	t.Helper()
	var n int
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM event_outbox WHERE tenant_id = $1 AND event_type = $2`,
		v.f.tenantID, eventType).Scan(&n); err != nil {
		t.Fatalf("count events: %v", err)
	}
	return n
}

// eventCurrentVersion is the current_version_id the one event of type names,
// wherever in its payload it is; "" when it names none.
func (v versionedFixture) eventCurrentVersion(t *testing.T, eventType string) string {
	t.Helper()
	var id *string
	if err := v.pool.QueryRow(v.ctx,
		`SELECT jsonb_path_query_first(event_payload, 'strict $.**.current_version_id') #>> '{}'
		   FROM event_outbox WHERE tenant_id = $1 AND event_type = $2`,
		v.f.tenantID, eventType).Scan(&id); err != nil {
		t.Fatalf("read the event: %v", err)
	}
	if id == nil {
		return ""
	}
	return *id
}

// A restored version is the one the object serves again, and says so.
func TestRestoringAVersionServesItsBytesAgain(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	first, second := []byte("first version"), []byte("second version, longer")
	objectID, versions := twoVersions(t, v, first, second)

	out, err := v.h.RestoreObjectVersion(v.ctx, v.versionName(objectID, versions[0].id), v.rv(t, objectID))
	if err != nil {
		t.Fatalf("RestoreObjectVersion: %v", err)
	}
	if out.CurrentVersionID != versions[0].id || out.SizeBytes != int64(len(first)) {
		t.Fatalf("the object reads as version %v of %d bytes, want %v of %d", out.CurrentVersionID, out.SizeBytes, versions[0].id, len(first))
	}
	if got := download(t, v.ctx, v.h, v.f, objectID); !bytes.Equal(got, first) {
		t.Fatalf("a download after the restore serves %q, want %q", got, first)
	}
	if got := downloadVersion(t, v.ctx, v.h, v.f, objectID, versions[1].id.String()); !bytes.Equal(got, second) {
		t.Fatalf("the newer version serves %q, want %q", got, second)
	}
	if n := v.events(t, eventtype.ObjectVersionRestored); n != 1 {
		t.Fatalf("%d %s events, want 1", n, eventtype.ObjectVersionRestored)
	}

	// Restoring the version the object already reads as changes nothing.
	if _, err := v.h.RestoreObjectVersion(v.ctx, v.versionName(objectID, versions[0].id), v.rv(t, objectID)); err != nil {
		t.Fatalf("a second restore: %v", err)
	}
	if n := v.events(t, eventtype.ObjectVersionRestored); n != 1 {
		t.Errorf("a restore that changed nothing announced it: %d events", n)
	}
	// A stale resource_version is the caller's to read again.
	if _, err := v.h.RestoreObjectVersion(v.ctx, v.versionName(objectID, versions[1].id), "1"); connect.CodeOf(err) != connect.CodeAborted {
		t.Errorf("a restore at a stale resource_version = %v, want Aborted", err)
	}
}

// Deleting the current version serves the previous one; deleting the last
// one with bytes is DeleteObject's.
func TestDeletingTheCurrentVersionServesThePreviousOne(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	first, second := []byte("first version"), []byte("second version, longer")
	objectID, versions := twoVersions(t, v, first, second)

	out, err := v.h.DeleteObjectVersion(v.ctx, v.versionName(objectID, versions[1].id), v.rv(t, objectID), false)
	if err != nil {
		t.Fatalf("DeleteObjectVersion: %v", err)
	}
	if out.CurrentVersionID != versions[0].id {
		t.Fatalf("the object reads as %v, want %v", out.CurrentVersionID, versions[0].id)
	}
	if got := download(t, v.ctx, v.h, v.f, objectID); !bytes.Equal(got, first) {
		t.Fatalf("a download after the delete serves %q, want %q", got, first)
	}
	if n := v.debts(t, versions[1].storageKey); n != 2 {
		t.Fatalf("%d debts for the deleted version's key, want 2: its bytes, and what its live URL may write", n)
	}
	if left := objectVersions(t, v.ctx, v.pool, objectID); len(left) != 1 || left[0].id != versions[0].id {
		t.Fatalf("versions left = %+v, want only %v", left, versions[0].id)
	}

	_, err = v.h.DeleteObjectVersion(v.ctx, v.versionName(objectID, versions[0].id), v.rv(t, objectID), false)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("deleting the last version = %v, want FailedPrecondition", err)
	}
	if got := download(t, v.ctx, v.h, v.f, objectID); !bytes.Equal(got, first) {
		t.Fatalf("after a refused delete the object serves %q, want %q", got, first)
	}
	if n := v.events(t, eventtype.ObjectVersionDeleted); n != 1 {
		t.Errorf("%d %s events after one delete and one refusal, want 1", n, eventtype.ObjectVersionDeleted)
	}
	if got := v.eventCurrentVersion(t, eventtype.ObjectVersionDeleted); got != versions[0].id.String() {
		t.Errorf("the event names %q as current, want %s", got, versions[0].id)
	}
	if n := v.events(t, eventtype.ObjectPurged); n != 0 {
		t.Errorf("deleting a version of a live object announced %d purges", n)
	}
}

// Deleting an older version leaves the object as it reads and owes the
// version's key.
func TestDeletingAnOlderVersionOwesItsKey(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	first, second := []byte("first version"), []byte("second version, longer")
	objectID, versions := twoVersions(t, v, first, second)

	out, err := v.h.DeleteObjectVersion(v.ctx, v.versionName(objectID, versions[0].id), v.rv(t, objectID), false)
	if err != nil {
		t.Fatalf("DeleteObjectVersion: %v", err)
	}
	if out.CurrentVersionID != versions[1].id {
		t.Fatalf("the object reads as %v, want %v", out.CurrentVersionID, versions[1].id)
	}
	if got := download(t, v.ctx, v.h, v.f, objectID); !bytes.Equal(got, second) {
		t.Fatalf("a download serves %q, want %q", got, second)
	}
	if n := v.debts(t, versions[0].storageKey); n != 1 {
		t.Fatalf("%d debts for the older version's key, want 1", n)
	}
	if n := v.debts(t, versions[1].storageKey); n != 0 {
		t.Fatalf("%d debts for the current key, want none", n)
	}
	if n := v.events(t, eventtype.ObjectVersionDeleted); n != 1 {
		t.Errorf("%d %s events, want 1", n, eventtype.ObjectVersionDeleted)
	}
	if got := v.eventCurrentVersion(t, eventtype.ObjectVersionDeleted); got != "" {
		t.Errorf("deleting a noncurrent version names %q as current", got)
	}
}

// A delete marker is RestoreObject's to drop: neither a restore nor a delete
// of one is allowed.
func TestADeleteMarkerIsNeitherRestoredNorDeleted(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID, _ := twoVersions(t, v, []byte("first"), []byte("second"))
	marker := uuid.NewV7()
	mustExec(t, v.ctx, v.pool, `INSERT INTO object_versions (id, tenant_id, object_id, is_delete_marker) VALUES ($1, $2, $3, true)`,
		marker, v.f.tenantID, objectID)
	if _, err := v.h.RestoreObjectVersion(v.ctx, v.versionName(objectID, marker), v.rv(t, objectID)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("restoring a delete marker = %v, want FailedPrecondition", err)
	}
	if _, err := v.h.DeleteObjectVersion(v.ctx, v.versionName(objectID, marker), v.rv(t, objectID), false); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("deleting a delete marker = %v, want FailedPrecondition", err)
	}
}

// A version's lock refuses its delete as it refuses DeleteObject's: a
// GOVERNANCE retention yields to the bypass role, COMPLIANCE and a legal hold
// do not.
func TestAVersionsLockRefusesItsDelete(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		lock    string
		bypass  bool
		deleted bool
	}{
		"a legal hold":           {lock: `legal_hold = true`},
		"a legal hold, bypassed": {lock: `legal_hold = true`, bypass: true},
		"COMPLIANCE, bypassed":   {lock: `mode = 'COMPLIANCE', retain_until = now() + interval '1 day'`, bypass: true},
		"GOVERNANCE":             {lock: `mode = 'GOVERNANCE', retain_until = now() + interval '1 day'`},
		"GOVERNANCE, bypassed":   {lock: `mode = 'GOVERNANCE', retain_until = now() + interval '1 day'`, bypass: true, deleted: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v := seedVersionedFixture(t)
			objectID, versions := twoVersions(t, v, []byte("first"), []byte("second"))
			mustExec(t, v.ctx, v.pool, `INSERT INTO object_locks (tenant_id, version_id) VALUES ($1, $2)`, v.f.tenantID, versions[0].id)
			mustExec(t, v.ctx, v.pool, `UPDATE object_locks SET `+tc.lock+` WHERE version_id = $1`, versions[0].id)
			ctx := auth.WithPrincipal(context.Background(), &auth.Principal{
				Subject: versionUploadSubject, TenantID: v.f.tenantID, Roles: []string{objecth.RoleLockGovernanceBypass},
			})
			_, err := v.h.DeleteObjectVersion(ctx, v.versionName(objectID, versions[0].id), v.rv(t, objectID), tc.bypass)
			if tc.deleted {
				if err != nil {
					t.Fatalf("DeleteObjectVersion: %v", err)
				}
				if left := objectVersions(t, v.ctx, v.pool, objectID); len(left) != 1 {
					t.Fatalf("versions left = %+v, want one", left)
				}
				return
			}
			if connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Fatalf("DeleteObjectVersion = %v, want FailedPrecondition", err)
			}
			if left := objectVersions(t, v.ctx, v.pool, objectID); len(left) != 2 {
				t.Fatalf("a refused delete left %+v, want both versions", left)
			}
			if n := v.debts(t, versions[0].storageKey); n != 0 {
				t.Fatalf("a refused delete owed the key %d times", n)
			}
		})
	}
}
