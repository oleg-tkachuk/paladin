package presignh

import (
	"context"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
)

// versionsOf is a VersionGetter holding the versions given, by id.
type versionsOf map[uuid.UUID]objecth.ObjectVersion

func (v versionsOf) Get(_ context.Context, id uuid.UUID) (objecth.ObjectVersion, error) {
	got, ok := v[id]
	if !ok {
		return objecth.ObjectVersion{}, objecth.ErrVersionNotFound
	}
	return got, nil
}

// A GET of a version is signed for that version's key and bound to its
// ETag; one of a version with no bytes is NotFound, and a refused one is
// signed for nothing.
func TestPresignGetOfAVersion(t *testing.T) {
	tid := uuid.New()
	objectID := uuid.MustParse(validObjectID)
	older, marker := uuid.NewV7(), uuid.NewV7()
	olderKey := tid.String() + "/_" + older.String() + "/phys-key"
	versions := versionsOf{
		older:  {VersionID: older, ObjectID: objectID, StorageKey: olderKey, ETag: "etag-old"},
		marker: {VersionID: marker, ObjectID: objectID, IsDeleteMarker: true},
	}

	st := &fakeStorage{}
	h := NewHandler(&fakeRepo{}, st, allowPolicy(), testConfig(t))
	h.SetVersionGetter(versions)
	if _, _, _, err := h.PresignGet(authedCtx(tid), "obj", validObjectID, older.String(), 0, "", true); err != nil {
		t.Fatalf("PresignGet of an older version: %v", err)
	}
	if got := st.gotGet.Path.String(); got != olderKey || st.gotIfMatch != "etag-old" {
		t.Fatalf("signed %q if-match %q, want %q and the version's ETag", got, st.gotIfMatch, olderKey)
	}

	for name, versionID := range map[string]string{
		"a delete marker": marker.String(),
		"no such version": uuid.NewV7().String(),
	} {
		st := &fakeStorage{}
		h := NewHandler(&fakeRepo{}, st, allowPolicy(), testConfig(t))
		h.SetVersionGetter(versions)
		_, _, _, err := h.PresignGet(authedCtx(tid), "obj", validObjectID, versionID, 0, "", false)
		if connect.CodeOf(err) != connect.CodeNotFound || st.getCalled {
			t.Errorf("%s: err = %v, signed = %v; want NotFound and nothing signed", name, err, st.getCalled)
		}
	}
}

// A refused read of a version says which version it asked for.
func TestPresignGetOfAVersionLogsTheVersion(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	h := NewHandler(&fakeRepo{}, &fakeStorage{}, allowPolicy(), testConfig(t))
	h.SetLogger(zap.New(core))
	h.SetVersionGetter(versionsOf{})
	versionID := uuid.NewV7().String()
	if _, _, _, err := h.PresignGet(authedCtx(uuid.New()), "obj", validObjectID, versionID, 0, "", false); err == nil {
		t.Fatal("a read of no such version succeeded")
	}
	if logs.FilterField(zap.String("version_id", versionID)).Len() == 0 {
		t.Fatalf("no line names version %s: %v", versionID, logs.All())
	}
}
