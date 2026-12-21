package data

import (
	"context"
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
)

// An upload that creates its object answers no version id; one that makes a
// new version of an existing object answers the version's (ADR-0054).
func TestVersionIDProto(t *testing.T) {
	if got := versionIDProto(uuid.Nil()); got != "" {
		t.Errorf("versionIDProto(nil) = %q, want empty", got)
	}
	id := uuid.NewV7()
	if got := versionIDProto(id); got != id.String() {
		t.Errorf("versionIDProto(%v) = %q", id, got)
	}
}

// completeRecorder keeps the CompleteObject input the shim built.
type completeRecorder struct {
	failingHandler
	completed *objecth.CompleteObjectInput
}

func (r *completeRecorder) CompleteObject(ctx context.Context, in objecth.CompleteObjectInput) (*objecth.Object, error) {
	r.completed = &in
	return r.failingHandler.CompleteObject(ctx, in)
}

func TestCompleteObjectCarriesTheVersionID(t *testing.T) {
	tenant, objectID, versionID := uuid.New(), uuid.New(), uuid.NewV7().String()
	h := &completeRecorder{failingHandler: failingHandler{err: errBoom}}
	_, _ = (&ObjectServer{H: h}).CompleteObject(ctxTenant(tenant), &pb.CompleteObjectRequest{
		Name: name(tenant, "docs", objectID), VersionId: versionID,
	})
	if h.completed == nil || h.completed.VersionID != versionID {
		t.Fatalf("handler got %+v, want version %q", h.completed, versionID)
	}
}
