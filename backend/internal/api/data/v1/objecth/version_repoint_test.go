package objecth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth/captest"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
)

// The object and versions a repoint test acts on.
var (
	repointTenant  = uuid.MustParse("0190a3b2-7c4d-7e8f-9a0b-eeeeeeeeeeee")
	repointObject  = uuid.MustParse("0190a3b2-7c4d-7e8f-9a0b-ffffffffffff")
	repointOlder   = uuid.MustParse("0190a3b2-7c4d-7e8f-9a0b-000000000001")
	repointNext    = uuid.MustParse("0190a3b2-7c4d-7e8f-9a0b-000000000002")
	repointOlderAt = repointTenant.String() + "/_" + repointOlder.String() + "/doc.txt"
	repointNextAt  = repointTenant.String() + "/_" + repointNext.String() + "/doc.txt"
)

const repointObjectRV = 9

// repointOlderSize is the bytes the older version stores.
const repointOlderSize = 42

// fakeRepointer records the repoints asked of it and answers err.
type fakeRepointer struct {
	restored []uuid.UUID
	deleted  []uuid.UUID
	bypass   bool
	rv       int64
	err      error
	// replacement is the key the delete would move the object to; empty
	// when the deleted version is not the current one.
	replacement string
}

func (f *fakeRepointer) RestoreVersionInTx(ctx context.Context, _, versionID uuid.UUID, rv int64, onRestored func(context.Context, pgx.Tx) error) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	f.restored, f.rv = append(f.restored, versionID), rv
	return true, onRestored(ctx, nil)
}

func (f *fakeRepointer) DeleteVersionInTx(ctx context.Context, _, versionID uuid.UUID, rv int64, bypass bool, check func(context.Context, string) error, onDeleted func(context.Context, pgx.Tx, statemachine.VersionDeletion) error) (statemachine.VersionDeletion, error) {
	if f.err != nil {
		return statemachine.VersionDeletion{}, f.err
	}
	if f.replacement != "" {
		if err := check(ctx, f.replacement); err != nil {
			return statemachine.VersionDeletion{}, err
		}
	}
	f.deleted, f.bypass, f.rv = append(f.deleted, versionID), bypass, rv
	d := statemachine.VersionDeletion{StorageKey: repointOlderAt}
	if f.replacement != "" {
		d.CurrentVersionID = repointNext
	}
	return d, onDeleted(ctx, nil, d)
}

// keyedHead answers a HEAD of a path naming one of missing as not found,
// and records every path it was asked about.
type keyedHead struct {
	noopStorage
	missing []string
	heads   *[]string
}

func (s keyedHead) Head(_ context.Context, _, _ string, p storagepath.Path, _ string) (string, int64, string, string, error) {
	*s.heads = append(*s.heads, p.String())
	for _, m := range s.missing {
		if strings.Contains(p.String(), m) {
			return "", 0, "", "", fmt.Errorf("head: %w", ErrStoredObjectNotFound)
		}
	}
	return "", 0, "", "", nil
}

// owingRepo records the objects a delete owed migration copies for, and
// answers err.
type owingRepo struct {
	restoreParentStub
	owed []uuid.UUID
	err  error
}

func (r *owingRepo) OweMigrationCopiesTx(_ context.Context, _ pgx.Tx, _, objectID uuid.UUID) error {
	r.owed = append(r.owed, objectID)
	return r.err
}

type repointFixture struct {
	h      *Handler
	sm     *fakeRepointer
	events *eventLog
	quota  *fakeQuota
	heads  *[]string
}

// newRepointFixture is a handler over one AVAILABLE object whose versions
// are versions and whose locks answer lock.
func newRepointFixture(versions map[uuid.UUID]ObjectVersion, lock ObjectLock, missing ...string) repointFixture {
	vr := newFakeVersionRepo()
	vr.fixedGet = versions
	f := repointFixture{sm: &fakeRepointer{}, events: &eventLog{}, quota: &fakeQuota{}, heads: new([]string)}
	f.h = &Handler{
		policy: allowAll{},
		repo: &owingRepo{restoreParentStub: restoreParentStub{obj: Object{
			ObjectID: repointObject, TenantID: repointTenant, Collection: "docs", Key: "doc.txt",
			State: statemachine.StateAvailable, ResourceVersion: repointObjectRV,
			Stored: storedIn("backend-7", "bucket-7"),
		}}},
		storage:  keyedHead{missing: missing, heads: f.heads},
		events:   f.events,
		versions: &VersionHandler{versions: vr, locks: &lockRepoStub{getOut: lock}},
	}
	f.h.SetVersionRepoints(f.sm)
	f.h.SetQuotaUpdater(f.quota)
	return f
}

func olderWithBytes() ObjectVersion {
	return ObjectVersion{VersionID: repointOlder, ObjectID: repointObject, StorageKey: repointOlderAt, ETag: "etag-old", SizeBytes: repointOlderSize}
}

func repointCtx(roles ...string) context.Context {
	return auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "u1", TenantID: repointTenant, Roles: roles})
}

func repointVersionName(id uuid.UUID) string {
	return fmt.Sprintf("tenants/%s/collections/docs/objects/%s/versions/%s", repointTenant, repointObject, id)
}

// A restore makes the version current, at the resource_version asked, and
// announces it on the same transaction, once the version's bytes are found.
func TestRestoreObjectVersionMakesTheVersionCurrent(t *testing.T) {
	t.Parallel()
	f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: olderWithBytes()}, ObjectLock{})
	if _, err := f.h.RestoreObjectVersion(repointCtx(), repointVersionName(repointOlder), fmt.Sprint(repointObjectRV)); err != nil {
		t.Fatalf("RestoreObjectVersion: %v", err)
	}
	if len(f.sm.restored) != 1 || f.sm.restored[0] != repointOlder || f.sm.rv != repointObjectRV {
		t.Fatalf("restored %v at %d, want %v at %d", f.sm.restored, f.sm.rv, repointOlder, repointObjectRV)
	}
	if len(*f.heads) != 1 || !strings.Contains((*f.heads)[0], repointOlderAt) {
		t.Errorf("HEADs = %v, want one of %s", *f.heads, repointOlderAt)
	}
	if len(f.events.events) != 1 || f.events.events[0].Type != eventtype.ObjectVersionRestored {
		t.Fatalf("events = %+v, want one %s", f.events.events, eventtype.ObjectVersionRestored)
	}
	if got := f.events.events[0].Payload[payloadVersionID]; got != repointOlder.String() {
		t.Errorf("event version_id = %v, want %s", got, repointOlder)
	}
}

func TestRestoreObjectVersionRefusals(t *testing.T) {
	t.Parallel()
	marker := olderWithBytes()
	marker.IsDeleteMarker, marker.StorageKey = true, ""
	keyless := olderWithBytes()
	keyless.StorageKey = ""
	another := olderWithBytes()
	another.ObjectID = uuid.New()
	for name, tc := range map[string]struct {
		version ObjectVersion
		rv      string
		missing []string
		smErr   error
		want    connect.Code
	}{
		"no resource_version":     {olderWithBytes(), "", nil, nil, connect.CodeInvalidArgument},
		"a delete marker":         {marker, "9", nil, nil, connect.CodeFailedPrecondition},
		"no bytes of its own":     {keyless, "9", nil, nil, connect.CodeFailedPrecondition},
		"another object's":        {another, "9", nil, nil, connect.CodeNotFound},
		"bytes not in the bucket": {olderWithBytes(), "9", []string{repointOlderAt}, nil, connect.CodeFailedPrecondition},
		"the object moved on":     {olderWithBytes(), "9", nil, statemachine.ErrConflict, connect.CodeAborted},
		"the object was trashed":  {olderWithBytes(), "9", nil, statemachine.ErrObjectNotAvailable, connect.CodeFailedPrecondition},
		"the store fails":         {olderWithBytes(), "9", nil, errors.New("db down"), connect.CodeInternal},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: tc.version}, ObjectLock{}, tc.missing...)
			f.sm.err = tc.smErr
			_, err := f.h.RestoreObjectVersion(repointCtx(), repointVersionName(repointOlder), tc.rv)
			if got := connect.CodeOf(err); got != tc.want {
				t.Fatalf("code = %v, want %v (%v)", got, tc.want, err)
			}
			if len(f.events.events) != 0 {
				t.Errorf("a refused restore announced %+v", f.events.events)
			}
		})
	}
}

// No lock blocks a restore: it changes which version is current, not a
// version's bytes.
func TestRestoreObjectVersionIgnoresLocks(t *testing.T) {
	t.Parallel()
	f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: olderWithBytes()}, ObjectLock{LegalHold: true})
	if _, err := f.h.RestoreObjectVersion(repointCtx(), repointVersionName(repointOlder), "9"); err != nil {
		t.Fatalf("RestoreObjectVersion under a legal hold: %v", err)
	}
}

// A delete removes the version at the resource_version asked; deleting the
// current one first checks the bytes of the version that becomes current.
func TestDeleteObjectVersion(t *testing.T) {
	t.Parallel()
	f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: olderWithBytes()}, ObjectLock{})
	f.sm.replacement = repointNextAt
	if _, err := f.h.DeleteObjectVersion(repointCtx(), repointVersionName(repointOlder), "9", false); err != nil {
		t.Fatalf("DeleteObjectVersion: %v", err)
	}
	if len(f.sm.deleted) != 1 || f.sm.deleted[0] != repointOlder || f.sm.rv != repointObjectRV || f.sm.bypass {
		t.Fatalf("deleted %v at %d (bypass %v)", f.sm.deleted, f.sm.rv, f.sm.bypass)
	}
	if len(*f.heads) != 1 || !strings.Contains((*f.heads)[0], repointNextAt) {
		t.Errorf("HEADs = %v, want one of %s", *f.heads, repointNextAt)
	}
	if len(f.events.events) != 1 || f.events.events[0].Type != eventtype.ObjectVersionDeleted {
		t.Fatalf("events = %+v, want one %s", f.events.events, eventtype.ObjectVersionDeleted)
	}
	p := f.events.events[0].Payload
	if p[payloadVersionID] != repointOlder.String() || p[payloadCurrentVersionID] != repointNext.String() {
		t.Errorf("payload = %v, want version %s and current %s", p, repointOlder, repointNext)
	}
}

// Deleting a noncurrent version announces it too, naming no new current
// version: the object reads as it did.
func TestDeletingANoncurrentVersionNamesNoNewCurrent(t *testing.T) {
	t.Parallel()
	f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: olderWithBytes()}, ObjectLock{})
	if _, err := f.h.DeleteObjectVersion(repointCtx(), repointVersionName(repointOlder), "9", false); err != nil {
		t.Fatalf("DeleteObjectVersion: %v", err)
	}
	if len(f.events.events) != 1 {
		t.Fatalf("events = %+v, want one", f.events.events)
	}
	if _, moved := f.events.events[0].Payload[payloadCurrentVersionID]; moved {
		t.Errorf("payload %v names a new current version", f.events.events[0].Payload)
	}
	if len(f.quota.credited) != 1 || f.quota.credited[0] != repointOlderSize {
		t.Errorf("quota credited %v, want the deleted version's %d bytes", f.quota.credited, repointOlderSize)
	}
}

// A version with no bytes of its own was never charged, so its delete
// credits nothing.
func TestDeletingAKeylessVersionCreditsNothing(t *testing.T) {
	t.Parallel()
	keyless := olderWithBytes()
	keyless.StorageKey = ""
	f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: keyless}, ObjectLock{})
	if _, err := f.h.DeleteObjectVersion(repointCtx(), repointVersionName(repointOlder), "9", false); err != nil {
		t.Fatalf("DeleteObjectVersion: %v", err)
	}
	if len(f.quota.credited) != 0 {
		t.Errorf("quota credited %v for a keyless version", f.quota.credited)
	}
}

func TestDeleteObjectVersionRefusals(t *testing.T) {
	t.Parallel()
	future := time.Now().Add(time.Hour)
	marker := olderWithBytes()
	marker.IsDeleteMarker, marker.StorageKey = true, ""
	for name, tc := range map[string]struct {
		version ObjectVersion
		lock    ObjectLock
		bypass  bool
		roles   []string
		missing []string
		smErr   error
		want    connect.Code
	}{
		"a delete marker":         {version: marker, want: connect.CodeFailedPrecondition},
		"a legal hold":            {version: olderWithBytes(), lock: ObjectLock{LegalHold: true}, want: connect.CodeFailedPrecondition},
		"a legal hold, bypassed":  {version: olderWithBytes(), lock: ObjectLock{LegalHold: true}, bypass: true, roles: []string{RoleLockGovernanceBypass}, want: connect.CodeFailedPrecondition},
		"COMPLIANCE, bypassed":    {version: olderWithBytes(), lock: ObjectLock{Mode: "COMPLIANCE", RetainUntil: &future}, bypass: true, roles: []string{RoleLockGovernanceBypass}, want: connect.CodeFailedPrecondition},
		"GOVERNANCE":              {version: olderWithBytes(), lock: ObjectLock{Mode: "GOVERNANCE", RetainUntil: &future}, want: connect.CodeFailedPrecondition},
		"a bypass without a role": {version: olderWithBytes(), bypass: true, want: connect.CodePermissionDenied},
		"the last version":        {version: olderWithBytes(), smErr: statemachine.ErrLastVersionWithBytes, want: connect.CodeFailedPrecondition},
		"locked in SQL":           {version: olderWithBytes(), smErr: statemachine.ErrVersionLocked, want: connect.CodeFailedPrecondition},
		"the object moved on":     {version: olderWithBytes(), smErr: statemachine.ErrConflict, want: connect.CodeAborted},
		"the next version's bytes are gone": {
			version: olderWithBytes(), missing: []string{repointNextAt}, want: connect.CodeFailedPrecondition,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: tc.version}, tc.lock, tc.missing...)
			f.sm.err, f.sm.replacement = tc.smErr, repointNextAt
			_, err := f.h.DeleteObjectVersion(repointCtx(tc.roles...), repointVersionName(repointOlder), "9", tc.bypass)
			if got := connect.CodeOf(err); got != tc.want {
				t.Fatalf("code = %v, want %v (%v)", got, tc.want, err)
			}
			if len(f.sm.deleted) != 0 {
				t.Errorf("a refused delete deleted %v", f.sm.deleted)
			}
		})
	}
}

// GOVERNANCE yields to a caller holding the bypass role, and the bypass
// reaches the delete's transaction.
func TestDeleteObjectVersionBypassesGovernanceWithTheRole(t *testing.T) {
	t.Parallel()
	future := time.Now().Add(time.Hour)
	f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: olderWithBytes()},
		ObjectLock{Mode: "GOVERNANCE", RetainUntil: &future})
	if _, err := f.h.DeleteObjectVersion(repointCtx(RoleLockGovernanceBypass), repointVersionName(repointOlder), "9", true); err != nil {
		t.Fatalf("DeleteObjectVersion with the bypass role: %v", err)
	}
	if !f.sm.bypass {
		t.Error("the bypass did not reach the delete's transaction")
	}
}

// Unwired, both refuse as the server's defect rather than acting unchecked.
func TestVersionRepointsUnwired(t *testing.T) {
	t.Parallel()
	f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: olderWithBytes()}, ObjectLock{})
	f.h.SetVersionRepoints(nil)
	if _, err := f.h.RestoreObjectVersion(repointCtx(), repointVersionName(repointOlder), "9"); connect.CodeOf(err) != connect.CodeInternal {
		t.Errorf("restore = %v, want Internal", err)
	}
	if _, err := f.h.DeleteObjectVersion(repointCtx(), repointVersionName(repointOlder), "9", false); connect.CodeOf(err) != connect.CodeInternal {
		t.Errorf("delete = %v, want Internal", err)
	}
}

// A restore is authorized as a write of the object and a delete as a delete
// of it; a denial moves nothing.
func TestVersionRepointsAskCedarForTheirAction(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		call func(*Handler) error
		want cedar.Action
	}{
		"restore": {func(h *Handler) error {
			_, err := h.RestoreObjectVersion(repointCtx(), repointVersionName(repointOlder), "9")
			return err
		}, cedar.ActionPutObject},
		"delete": {func(h *Handler) error {
			_, err := h.DeleteObjectVersion(repointCtx(), repointVersionName(repointOlder), "9", false)
			return err
		}, cedar.ActionDeleteObject},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: olderWithBytes()}, ObjectLock{})
			rec := &recordingAuthorizer{}
			f.h.policy = rec
			if err := tc.call(f.h); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if rec.lastAction != tc.want {
				t.Errorf("asked Cedar about %v, want %v", rec.lastAction, tc.want)
			}

			f = newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: olderWithBytes()}, ObjectLock{})
			f.h.policy = denyAll{}
			wantPermissionDenied(t, name, tc.call(f.h))
			if len(f.sm.restored)+len(f.sm.deleted) != 0 {
				t.Errorf("a denied %s moved the object", name)
			}
		})
	}
}

// A capability narrows what Cedar allows: one limited to reads restores and
// deletes no version.
func TestAReadCapabilityRepointsNoVersion(t *testing.T) {
	t.Parallel()
	f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: olderWithBytes()}, ObjectLock{})
	ctx := auth.WithCapability(repointCtx(), captest.Verified(t, limes.Capability{
		Subject: limes.Principal{TenantID: repointTenant, Type: limes.PrincipalTypeAgent},
		Caveats: limes.Caveats{Ops: []limes.Op{limes.OpGet, limes.OpList}},
	}))
	_, err := f.h.RestoreObjectVersion(ctx, repointVersionName(repointOlder), "9")
	wantPermissionDenied(t, "RestoreObjectVersion", err)
	_, err = f.h.DeleteObjectVersion(ctx, repointVersionName(repointOlder), "9", false)
	wantPermissionDenied(t, "DeleteObjectVersion", err)
	if len(f.sm.restored)+len(f.sm.deleted) != 0 {
		t.Error("a read capability moved the object")
	}
}

// A version of an object in the trash is RestoreObject's first.
func TestATrashedObjectsVersionIsNotRepointed(t *testing.T) {
	t.Parallel()
	f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: olderWithBytes()}, ObjectLock{})
	f.h.repo.(*owingRepo).obj.State = statemachine.StateDeleted
	_, err := f.h.RestoreObjectVersion(repointCtx(), repointVersionName(repointOlder), "9")
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("restore = %v, want FailedPrecondition", err)
	}
	_, err = f.h.DeleteObjectVersion(repointCtx(), repointVersionName(repointOlder), "9", false)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("delete = %v, want FailedPrecondition", err)
	}
	if len(f.sm.restored)+len(f.sm.deleted) != 0 {
		t.Error("a trashed object was moved")
	}
}

// A version delete owes, on its own transaction, the copies a storage
// migration in flight left in its other bucket; failing to owe them fails
// the delete, which then announces and credits nothing.
func TestDeleteObjectVersionOwesTheMigrationsCopies(t *testing.T) {
	t.Parallel()
	f := newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: olderWithBytes()}, ObjectLock{})
	repo := f.h.repo.(*owingRepo)
	if _, err := f.h.DeleteObjectVersion(repointCtx(), repointVersionName(repointOlder), "9", false); err != nil {
		t.Fatalf("DeleteObjectVersion: %v", err)
	}
	if len(repo.owed) != 1 || repo.owed[0] != repointObject {
		t.Fatalf("owed migration copies for %v, want the object", repo.owed)
	}

	f = newRepointFixture(map[uuid.UUID]ObjectVersion{repointOlder: olderWithBytes()}, ObjectLock{})
	f.h.repo.(*owingRepo).err = errors.New("store down")
	if _, err := f.h.DeleteObjectVersion(repointCtx(), repointVersionName(repointOlder), "9", false); err == nil {
		t.Fatal("a delete that could not owe its copies succeeded")
	}
	if len(f.events.events) != 0 || len(f.quota.credited) != 0 {
		t.Errorf("a failed delete announced %v and credited %v", f.events.events, f.quota.credited)
	}
}
