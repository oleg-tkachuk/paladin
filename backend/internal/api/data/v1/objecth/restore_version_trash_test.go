package objecth

import (
	"context"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// fakeTrash records what RestoreVersion asks of the trash.
type fakeTrash struct {
	calls []string
	err   error
}

func (f *fakeTrash) RestoreObject(_ context.Context, collection, objectID, resourceVersion string) (*Object, error) {
	f.calls = append(f.calls, collection+"/"+objectID+"@"+resourceVersion)
	return nil, f.err
}

// Restoring a version of an object in the trash takes the object out of the
// trash through RestoreObject — its own authorization, retention and key
// checks — and only then makes the version current. Before, the pointer moved
// and the object stayed DELETED.
func TestRestoreVersionOfATrashedObject(t *testing.T) {
	const rv = "3"
	refused := connect.NewError(connect.CodeFailedPrecondition, "a live object already occupies docs/k")
	cases := []struct {
		name      string
		state     statemachine.State
		trash     *fakeTrash
		wantCalls int
		wantCode  connect.Code
		wantMoved bool
	}{
		{"a trashed object is restored first", statemachine.StateDeleted, &fakeTrash{}, 1, 0, true},
		{"a refused restore leaves the pointer", statemachine.StateDeleted, &fakeTrash{err: refused}, 1, connect.CodeFailedPrecondition, false},
		{"a live object is not restored", statemachine.StateAvailable, &fakeTrash{}, 0, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			objectID, versionID, older := uuid.NewV7(), uuid.NewV7(), uuid.NewV7()
			versions := newFakeVersionRepo()
			versions.fixedGet = map[uuid.UUID]ObjectVersion{versionID: {VersionID: versionID, ObjectID: objectID}}
			versions.current[objectID] = older
			parent := Object{ObjectID: objectID, Collection: "docs", State: tc.state, ResourceVersion: 3}
			h, ctx, tenantID := versionHandler(parent, versions)
			h.SetTrash(tc.trash)

			_, err := h.RestoreVersion(ctx, versionName(tenantID, objectID, versionID), rv)
			if tc.wantCode == 0 && err != nil {
				t.Fatalf("err = %v", err)
			}
			if tc.wantCode != 0 && connect.CodeOf(err) != tc.wantCode {
				t.Fatalf("err = %v, want %v", err, tc.wantCode)
			}
			if len(tc.trash.calls) != tc.wantCalls {
				t.Fatalf("trash calls = %v, want %d", tc.trash.calls, tc.wantCalls)
			}
			if tc.wantCalls == 1 && tc.trash.calls[0] != "docs/"+objectID.String()+"@"+rv {
				t.Errorf("restored %q", tc.trash.calls[0])
			}
			if moved := versions.current[objectID] == versionID; moved != tc.wantMoved {
				t.Errorf("pointer moved = %v, want %v", moved, tc.wantMoved)
			}
		})
	}
}

// Without a trash wired, a trashed object's version is refused rather than
// left current on an object nobody can read.
func TestRestoreVersionOfATrashedObjectWithNoTrash(t *testing.T) {
	objectID, versionID := uuid.NewV7(), uuid.NewV7()
	versions := newFakeVersionRepo()
	versions.fixedGet = map[uuid.UUID]ObjectVersion{versionID: {VersionID: versionID, ObjectID: objectID}}
	h, ctx, tenantID := versionHandler(Object{ObjectID: objectID, Collection: "docs", State: statemachine.StateDeleted, ResourceVersion: 1}, versions)

	_, err := h.RestoreVersion(ctx, versionName(tenantID, objectID, versionID), "1")
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("err = %v, want failed_precondition", err)
	}
	if versions.current[objectID] == versionID {
		t.Error("the pointer moved on an object left in the trash")
	}
}
