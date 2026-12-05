package objecth

import (
	"context"
	"errors"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
)

// The versioning RPCs ran with no Cedar check and no capability check: inside
// its tenant, any authenticated caller — a read-only capability included —
// could list and read versions. These pin the double gate the other object
// RPCs apply.

type versionFixture struct {
	h         *VersionHandler
	versions  *fakeVersionRepo
	ctx       context.Context
	tenantID  uuid.UUID
	objectID  uuid.UUID
	currentID uuid.UUID
	olderID   uuid.UUID
}

// newVersionFixture is an object with two versions, the first current.
func newVersionFixture(t *testing.T, pe cedar.Authorizer) versionFixture {
	t.Helper()
	f := versionFixture{
		objectID:  uuid.NewV7(),
		currentID: uuid.NewV7(),
		olderID:   uuid.NewV7(),
	}
	f.versions = newFakeVersionRepo()
	f.versions.fixedGet = map[uuid.UUID]ObjectVersion{
		f.currentID: {VersionID: f.currentID, ObjectID: f.objectID},
		f.olderID:   {VersionID: f.olderID, ObjectID: f.objectID},
	}
	f.versions.fixedList = []ObjectVersion{f.versions.fixedGet[f.currentID], f.versions.fixedGet[f.olderID]}
	f.versions.current[f.objectID] = f.currentID
	f.h, f.ctx, f.tenantID = versionHandler(Object{
		ObjectID: f.objectID, Collection: "docs", Key: "a.txt",
	}, f.versions)
	f.h.SetAuthorizer(pe)
	return f
}

func (f versionFixture) list() error {
	_, _, err := f.h.ListVersions(f.ctx, ListVersionsInput{Collection: "docs", ObjectID: f.objectID.String()})
	return err
}

func (f versionFixture) get() error {
	_, err := f.h.GetVersion(f.ctx, versionName(f.tenantID, f.objectID, f.olderID))
	return err
}

func wantPermissionDenied(t *testing.T, rpc string, err error) {
	t.Helper()
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodePermissionDenied {
		t.Errorf("%s: err = %v, want PermissionDenied", rpc, err)
	}
}

func TestVersionRPCsAreRefusedWhenPolicyDenies(t *testing.T) {
	f := newVersionFixture(t, denyAll{})
	wantPermissionDenied(t, "ListVersions", f.list())
	wantPermissionDenied(t, "GetVersion", f.get())
}

func TestVersionRPCsAreRefusedWithoutAnAuthorizer(t *testing.T) {
	f := newVersionFixture(t, nil)
	wantPermissionDenied(t, "ListVersions", f.list())
	wantPermissionDenied(t, "GetVersion", f.get())
}

func TestVersionRPCsAskCedarForTheObjectActions(t *testing.T) {
	cases := []struct {
		name   string
		call   func(versionFixture) error
		action cedar.Action
	}{
		{"ListVersions", versionFixture.list, cedar.ActionGetObject},
		{"GetVersion", versionFixture.get, cedar.ActionGetObject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &actionRecorder{}
			f := newVersionFixture(t, rec)
			if err := tc.call(f); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if rec.last != tc.action {
				t.Errorf("Cedar asked about %q, want %q", rec.last, tc.action)
			}
		})
	}
}
