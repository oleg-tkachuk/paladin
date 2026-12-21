package presignh

import (
	"testing"
	"uuid"
)

// A GET and a regenerated PUT are signed for the path the object's row
// records, not one composed from its collection and key (ADR-0052).
func TestURLsAreSignedForTheRecordedPath(t *testing.T) {
	tid := uuid.New()
	want := recorded(ObjectRef{Key: "phys-key"}, tid, uuid.MustParse(validObjectID)).StorageKey

	get := &fakeStorage{}
	if _, _, _, err := NewHandler(&fakeRepo{}, get, allowPolicy(), testConfig(t)).
		PresignGet(authedCtx(tid), "obj", validObjectID, "", 0, "", false); err != nil {
		t.Fatalf("PresignGet: %v", err)
	}
	if got := get.gotGet.Path.String(); got != want {
		t.Errorf("GET signed for %q, want %q", got, want)
	}

	put := &fakeStorage{}
	if _, err := NewHandler(pendingRepo(), put, allowPolicy(), testConfig(t)).
		RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0); err != nil {
		t.Fatalf("RegenerateUploadURL: %v", err)
	}
	if got, want := put.gotPut.Path.String(), recorded(ObjectRef{Key: "phys"}, tid, uuid.MustParse(validObjectID)).StorageKey; got != want {
		t.Errorf("PUT signed for %q, want %q", got, want)
	}
}
