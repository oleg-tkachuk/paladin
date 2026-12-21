package objecth

import (
	"context"
	"errors"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// versionGetterFunc is a VersionGetter answering what get returns.
type versionGetterFunc func(uuid.UUID) (ObjectVersion, error)

func (f versionGetterFunc) Get(_ context.Context, id uuid.UUID) (ObjectVersion, error) { return f(id) }

// The object a version read is of, and the key its current bytes are at.
var (
	readObjectID   = uuid.MustParse("0190a3b2-7c4d-7e8f-9a0b-cccccccccccc")
	readVersionID  = uuid.MustParse("0190a3b2-7c4d-7e8f-9a0b-dddddddddddd")
	readCurrentKey = "t/_" + readObjectID.String() + "/report.pdf"
	readVersionKey = "t/_" + readVersionID.String() + "/report.pdf"
)

// versionOf answers one version of readObjectID with bytes at readVersionKey.
func versionOf(v ObjectVersion) versionGetterFunc {
	return func(id uuid.UUID) (ObjectVersion, error) {
		if id != readVersionID {
			return ObjectVersion{}, ErrVersionNotFound
		}
		return v, nil
	}
}

func TestReadAsVersion(t *testing.T) {
	current := Object{ObjectID: readObjectID, StorageKey: readCurrentKey, ETag: "etag-current"}
	withBytes := ObjectVersion{VersionID: readVersionID, ObjectID: readObjectID, StorageKey: readVersionKey, ETag: "etag-old"}
	marker := withBytes
	marker.IsDeleteMarker, marker.StorageKey = true, ""
	keyless := withBytes
	keyless.StorageKey = ""
	otherObject := withBytes
	otherObject.ObjectID = uuid.New()

	for name, tc := range map[string]struct {
		versions  VersionGetter
		versionID string
		want      connect.Code
		wantKey   string
		wantETag  string
	}{
		"current":             {nil, "", 0, readCurrentKey, "etag-current"},
		"older version":       {versionOf(withBytes), readVersionID.String(), 0, readVersionKey, "etag-old"},
		"not an id":           {versionOf(withBytes), "v1", connect.CodeInvalidArgument, "", ""},
		"no version store":    {nil, readVersionID.String(), connect.CodeInternal, "", ""},
		"no such version":     {versionOf(withBytes), uuid.New().String(), connect.CodeNotFound, "", ""},
		"delete marker":       {versionOf(marker), readVersionID.String(), connect.CodeNotFound, "", ""},
		"no bytes of its own": {versionOf(keyless), readVersionID.String(), connect.CodeNotFound, "", ""},
		"another object's":    {versionOf(otherObject), readVersionID.String(), connect.CodeNotFound, "", ""},
		"store fails": {versionGetterFunc(func(uuid.UUID) (ObjectVersion, error) {
			return ObjectVersion{}, errors.New("db down")
		}), readVersionID.String(), connect.CodeInternal, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ReadAsVersion(context.Background(), tc.versions, current, tc.versionID)
			if tc.wantKey == "" {
				if connect.CodeOf(err) != tc.want {
					t.Fatalf("err = %v, want %v", err, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatalf("ReadAsVersion: %v", err)
			}
			if got.StorageKey != tc.wantKey || got.ETag != tc.wantETag || got.ObjectID != readObjectID {
				t.Fatalf("read as key %q etag %q, want %q %q", got.StorageKey, got.ETag, tc.wantKey, tc.wantETag)
			}
		})
	}
}

func TestVersionHasBytes(t *testing.T) {
	for name, tc := range map[string]struct {
		v    ObjectVersion
		want bool
	}{
		"with a key":    {ObjectVersion{StorageKey: readVersionKey}, true},
		"without a key": {ObjectVersion{}, false},
		"delete marker": {ObjectVersion{IsDeleteMarker: true, StorageKey: readVersionKey}, false},
	} {
		if got := tc.v.HasBytes(); got != tc.want {
			t.Errorf("%s: HasBytes = %v, want %v", name, got, tc.want)
		}
	}
}

// versionReadRepo is downloadRepo with one known object at readCurrentKey.
type versionReadRepo struct{ downloadRepo }

func (r *versionReadRepo) FindByName(ctx context.Context, tenantID uuid.UUID, collection, name string) (Object, error) {
	obj, err := r.downloadRepo.FindByName(ctx, tenantID, collection, name)
	obj.ObjectID = readObjectID
	obj.StorageKey = tenantID.String() + "/_" + readObjectID.String() + "/report.pdf"
	return obj, err
}

// A download that names an older version signs that version's key, bound to
// its ETag, and answers the object as it is.
func TestDownloadObjectReadsTheVersionItNames(t *testing.T) {
	h, storage, _, ctx := downloadHandler(t, statemachine.StateAvailable)
	h.repo = &versionReadRepo{downloadRepo{state: statemachine.StateAvailable, bucket: "bucket-7", etag: "etag-current"}}
	tenantID, err := auth.EffectiveTenant(ctx)
	if err != nil {
		t.Fatal(err)
	}
	versionKey := tenantID.String() + "/_" + readVersionID.String() + "/report.pdf"
	h.SetVersionHandler(NewVersionHandler(h.repo, &readVersions{fakeVersionRepo: &fakeVersionRepo{}, get: versionOf(ObjectVersion{
		VersionID: readVersionID, ObjectID: readObjectID, StorageKey: versionKey, ETag: "etag-old",
	})}))

	out, err := h.DownloadObject(ctx, "docs", "report.pdf", readVersionID.String(), 0, "", true)
	if err != nil {
		t.Fatalf("DownloadObject: %v", err)
	}
	if storage.got.Path.String() != versionKey || storage.got.IfMatch != "etag-old" {
		t.Fatalf("signed %q if-match %q, want the version's key %q and ETag", storage.got.Path, storage.got.IfMatch, versionKey)
	}
	if out.Object.ETag != "etag-current" || out.Object.StorageKey == versionKey {
		t.Fatalf("answered object %+v, want the object as it is", out.Object)
	}

	_, err = h.DownloadObject(ctx, "docs", "report.pdf", uuid.New().String(), 0, "", false)
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("a download of no such version = %v, want NotFound", err)
	}
}

// readVersions is fakeVersionRepo whose Get answers get.
type readVersions struct {
	*fakeVersionRepo
	get versionGetterFunc
}

func (r *readVersions) Get(_ context.Context, id uuid.UUID) (ObjectVersion, error) { return r.get(id) }

func TestVersionReadFields(t *testing.T) {
	if f := VersionReadFields(""); len(f) != 0 {
		t.Errorf("a read of the current version names %v", f)
	}
	f := VersionReadFields(readVersionID.String())
	if len(f) != 1 || f[0].Key != fieldVersionID || f[0].String != readVersionID.String() {
		t.Errorf("fields = %v, want version_id %s", f, readVersionID)
	}
}

// An object soft-deleted in a versioned bucket is refused before any version
// is read: its versions are read again once it is restored.
func TestDownloadObjectOfADeletedObjectReadsNoVersion(t *testing.T) {
	h, storage, _, ctx := downloadHandler(t, statemachine.StateDeleted)
	h.SetVersionHandler(NewVersionHandler(h.repo, &readVersions{fakeVersionRepo: &fakeVersionRepo{}, get: versionOf(ObjectVersion{
		VersionID: readVersionID, ObjectID: readObjectID, StorageKey: readVersionKey,
	})}))
	_, err := h.DownloadObject(ctx, "docs", "report.pdf", readVersionID.String(), 0, "", false)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || storage.got.Bucket != "" {
		t.Fatalf("err = %v, signed %+v; want FailedPrecondition and nothing signed", err, storage.got)
	}
}
