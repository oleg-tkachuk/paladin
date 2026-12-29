package presignh

import (
	"testing"
	"uuid"
)

// A regenerated PUT is signed for the path the object's row
// records, not one composed from its collection and key (ADR-0052).
func TestRegeneratedURLIsSignedForTheRecordedPath(t *testing.T) {
	tid := uuid.New()
	put := &fakeStorage{}
	if _, err := NewHandler(pendingRepo(), put, allowPolicy(), testConfig(t)).
		RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0); err != nil {
		t.Fatalf("RegenerateUploadURL: %v", err)
	}
	if got, want := put.gotPut.Path.String(), recorded(ObjectRef{Key: "phys"}, tid, uuid.MustParse(validObjectID)).StorageKey; got != want {
		t.Errorf("PUT signed for %q, want %q", got, want)
	}
}
