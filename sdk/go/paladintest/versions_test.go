package paladintest_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"connectrpc.com/connect/v2"

	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	datav1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladintest"
)

// The server's answers the fake must give, word for word.
const (
	wantKeyTaken      = "an object already exists at this key in the collection"
	wantNoBytes       = "the object has no version by that id with bytes to read"
	wantNotOfObject   = "version does not belong to the named object"
	wantNotFound      = "object version not found"
	wantLastVersion   = "the version is the object's last one with bytes; delete the object with DeleteObject"
	wantTrashed       = "the object is in the trash; restore it with RestoreObject first"
	wantMalformedPage = "page_token: malformed page token"
	versionedKey      = "docs/versioned.txt"
	// absentVersion is a version id no object has.
	absentVersion = "0190b0c5-7f4e-7a2b-9c3d-4e5f60718293"
)

type versionEnv struct {
	srv  *paladintest.Server
	p    *paladin.Paladin
	data *paladin.DataPlane
}

func newVersionEnv(t *testing.T, versioned bool) versionEnv {
	t.Helper()
	srv := paladintest.New(t)
	srv.SetVersioning(srv.Collection(), versioned)
	p := srv.Connect()
	return versionEnv{srv: srv, p: p, data: p.Data}
}

// upload puts body at versionedKey through the SDK, in parts at threshold
// when it is set.
func (e versionEnv) upload(t *testing.T, body []byte, replace bool, threshold int64) (*datav1.Object, error) {
	t.Helper()
	return paladin.Upload(context.Background(), e.data, paladin.UploadInput{
		Parent: e.srv.Collection().String(), Key: versionedKey, ContentType: testContentType,
		Size: int64(len(body)), Body: bytes.NewReader(body), ReplaceExisting: replace,
	}, paladin.UploadOptions{MultipartThreshold: threshold})
}

func (e versionEnv) mustUpload(t *testing.T, body []byte) *datav1.Object {
	t.Helper()
	obj, err := e.upload(t, body, false, 0)
	if err != nil {
		t.Fatalf("upload %q: %v", body, err)
	}
	return obj
}

func (e versionEnv) versions(t *testing.T, name string) []*datav1.ObjectVersion {
	t.Helper()
	resp, err := e.data.Object.ListObjectVersions(context.Background(), &datav1.ListObjectVersionsRequest{Parent: name})
	if err != nil {
		t.Fatalf("ListObjectVersions: %v", err)
	}
	return resp.GetVersions()
}

func (e versionEnv) object(t *testing.T, name string) *datav1.Object {
	t.Helper()
	obj, err := e.data.Object.GetObject(context.Background(), &datav1.GetObjectRequest{Name: name})
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	return obj
}

// readVersion reads version id of the object name through a DownloadObject
// URL.
func (e versionEnv) readVersion(t *testing.T, name, id string) ([]byte, error) {
	t.Helper()
	resp, err := e.data.Object.DownloadObject(context.Background(), &datav1.DownloadObjectRequest{Name: name, VersionId: id})
	if err != nil {
		return nil, err
	}
	got, err := http.Get(resp.GetDownloadUrl().GetUrl()) // #nosec G107 -- the fake's own URL
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = got.Body.Close() }()
	return io.ReadAll(got.Body)
}

func wantCode(t *testing.T, err error, code connect.Code, msg string) {
	t.Helper()
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != code || (msg != "" && ce.Message() != msg) {
		t.Fatalf("err = %v, want %v %q", err, code, msg)
	}
}

func TestAnUploadToATakenKeyNeedsVersioningOrReplace(t *testing.T) {
	e := newVersionEnv(t, false)
	e.mustUpload(t, []byte("v1"))
	_, err := e.upload(t, []byte("v2"), false, 0)
	wantCode(t, err, connect.CodeAlreadyExists, wantKeyTaken)
}

func TestReplaceExistingKeepsOneVersion(t *testing.T) {
	e := newVersionEnv(t, false)
	first := e.mustUpload(t, []byte("v1"))
	replaced, err := e.upload(t, []byte("v2"), true, 0)
	if err != nil {
		t.Fatalf("replace: %v", err)
	}
	if replaced.GetObjectId() != first.GetObjectId() {
		t.Fatalf("the replacement is object %s, want %s", replaced.GetObjectId(), first.GetObjectId())
	}
	if got, _ := e.srv.Content(first.GetName()); string(got) != "v2" {
		t.Fatalf("the object reads %q, want the replacement", got)
	}
	if vs := e.versions(t, first.GetName()); len(vs) != 1 || !vs[0].GetIsCurrent() {
		t.Fatalf("versions = %v, want the replacement only, current", vs)
	}
}

func TestVersioningKeepsEveryVersion(t *testing.T) {
	cases := []struct {
		name      string
		threshold int64
	}{
		{"one PUT", 0},
		{"multipart", paladintest.PartSize},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newVersionEnv(t, true)
			first := e.mustUpload(t, []byte("v1"))
			second := bytes.Repeat([]byte("2"), 2*paladintest.PartSize+1)
			obj, err := e.upload(t, second, false, tc.threshold)
			if err != nil {
				t.Fatalf("new version: %v", err)
			}
			if obj.GetObjectId() != first.GetObjectId() || obj.GetResourceVersion() == first.GetResourceVersion() {
				t.Fatalf("the new version made %s at %s, want %s moved on", obj.GetObjectId(), obj.GetResourceVersion(), first.GetObjectId())
			}
			vs := e.versions(t, first.GetName())
			if len(vs) != 2 || !vs[0].GetIsCurrent() || vs[1].GetIsCurrent() || !vs[0].GetHasBytes() || !vs[1].GetHasBytes() {
				t.Fatalf("versions = %v, want the new one current, then the first, both with bytes", vs)
			}
			got, err := e.readVersion(t, first.GetName(), vs[1].GetVersionId())
			if err != nil || string(got) != "v1" {
				t.Fatalf("the first version reads %q, %v; want v1", got, err)
			}
			if now, _ := e.srv.Content(first.GetName()); !bytes.Equal(now, second) {
				t.Fatal("the object does not read as its new version")
			}
		})
	}
}

func TestAVersionReadIsRefusedAsTheServerRefusesIt(t *testing.T) {
	e := newVersionEnv(t, true)
	obj := e.mustUpload(t, []byte("v1"))
	other, err := paladin.Upload(context.Background(), e.data, paladin.UploadInput{
		Parent: e.srv.Collection().String(), Key: "docs/other.txt", ContentType: testContentType,
		Size: 1, Body: bytes.NewReader([]byte("o")),
	}, paladin.UploadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	othersVersion := e.versions(t, other.GetName())[0].GetVersionId()
	for name, tc := range map[string]struct {
		id   string
		code connect.Code
		msg  string
	}{
		"not an id":        {"v1", connect.CodeInvalidArgument, ""},
		"no such version":  {absentVersion, connect.CodeNotFound, wantNoBytes},
		"another object's": {othersVersion, connect.CodeNotFound, wantNoBytes},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.readVersion(t, obj.GetName(), tc.id)
			wantCode(t, err, tc.code, tc.msg)
		})
	}
	t.Run("GetObjectVersion of another object's", func(t *testing.T) {
		_, err := e.data.Object.GetObjectVersion(context.Background(), &datav1.GetObjectVersionRequest{
			Name: obj.GetName() + "/versions/" + othersVersion,
		})
		wantCode(t, err, connect.CodeNotFound, wantNotOfObject)
	})
	t.Run("GetObjectVersion of none", func(t *testing.T) {
		_, err := e.data.Object.GetObjectVersion(context.Background(), &datav1.GetObjectVersionRequest{
			Name: obj.GetName() + "/versions/0190b0c5-7f4e-7a2b-9c3d-4e5f60718293",
		})
		wantCode(t, err, connect.CodeNotFound, wantNotFound)
	})
}

func TestRestoreAndDeleteAVersion(t *testing.T) {
	e := newVersionEnv(t, true)
	obj := e.mustUpload(t, []byte("v1"))
	e.mustUpload(t, []byte("v2"))
	vs := e.versions(t, obj.GetName())
	newest, oldest := vs[0], vs[1]
	rv := e.object(t, obj.GetName()).GetResourceVersion()

	_, err := e.data.Object.RestoreObjectVersion(context.Background(), &datav1.RestoreObjectVersionRequest{
		Name: oldest.GetName(), ResourceVersion: rv + "0",
	})
	wantCode(t, err, connect.CodeAborted, "")
	_, err = e.data.Object.RestoreObjectVersion(context.Background(), &datav1.RestoreObjectVersionRequest{
		Name: oldest.GetName(), ResourceVersion: "0",
	})
	wantCode(t, err, connect.CodeInvalidArgument, "resource_version is required")
	_, err = e.data.Object.DeleteObject(context.Background(), &datav1.DeleteObjectRequest{
		Name: obj.GetName(), ResourceVersion: "0",
	})
	wantCode(t, err, connect.CodeInvalidArgument, "resource_version is required")
	restored, err := e.data.Object.RestoreObjectVersion(context.Background(), &datav1.RestoreObjectVersionRequest{
		Name: oldest.GetName(), ResourceVersion: rv,
	})
	if err != nil {
		t.Fatalf("RestoreObjectVersion: %v", err)
	}
	if got, _ := e.srv.Content(obj.GetName()); string(got) != "v1" || restored.GetResourceVersion() == rv {
		t.Fatalf("after the restore the object reads %q at %s, want v1 moved on from %s", got, restored.GetResourceVersion(), rv)
	}

	// Deleting the current version makes the newest other one current.
	deleted, err := e.data.Object.DeleteObjectVersion(context.Background(), &datav1.DeleteObjectVersionRequest{
		Name: oldest.GetName(), ResourceVersion: restored.GetResourceVersion(),
	})
	if err != nil {
		t.Fatalf("DeleteObjectVersion: %v", err)
	}
	if got, _ := e.srv.Content(obj.GetName()); string(got) != "v2" {
		t.Fatalf("after the delete the object reads %q, want v2", got)
	}
	_, err = e.data.Object.DeleteObjectVersion(context.Background(), &datav1.DeleteObjectVersionRequest{
		Name: newest.GetName(), ResourceVersion: deleted.GetObject().GetResourceVersion(),
	})
	wantCode(t, err, connect.CodeFailedPrecondition, wantLastVersion)
}

func TestASoftDeleteRecordsADeleteMarker(t *testing.T) {
	e := newVersionEnv(t, true)
	obj := e.mustUpload(t, []byte("v1"))
	if _, err := e.data.Object.DeleteObject(context.Background(), &datav1.DeleteObjectRequest{
		Name: obj.GetName(), ResourceVersion: obj.GetResourceVersion(),
	}); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	vs := e.versions(t, obj.GetName())
	if len(vs) != 2 || !vs[0].GetIsDeleteMarker() || !vs[0].GetIsCurrent() || vs[0].GetHasBytes() || !vs[1].GetHasBytes() {
		t.Fatalf("versions = %v, want a current delete marker over the bytes", vs)
	}
	for name, tc := range map[string]struct {
		version string
		msg     string
	}{
		"the bytes in the trash": {vs[1].GetName(), wantTrashed},
		"the marker":             {vs[0].GetName(), wantTrashed},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.data.Object.RestoreObjectVersion(context.Background(), &datav1.RestoreObjectVersionRequest{
				Name: tc.version, ResourceVersion: "1",
			})
			wantCode(t, err, connect.CodeFailedPrecondition, tc.msg)
		})
	}
}

func TestVersionsPageNewestFirst(t *testing.T) {
	e := newVersionEnv(t, true)
	obj := e.mustUpload(t, []byte("v1"))
	e.mustUpload(t, []byte("v2"))
	e.mustUpload(t, []byte("v3"))
	const pageSize = 2
	first, err := e.data.Object.ListObjectVersions(context.Background(), &datav1.ListObjectVersionsRequest{
		Parent: obj.GetName(), Page: &commonv1.PageRequest{PageSize: pageSize},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.GetVersions()) != pageSize || first.GetPage().GetNextPageToken() == "" {
		t.Fatalf("first page = %v, want %d and a next one", first, pageSize)
	}
	rest, err := e.data.Object.ListObjectVersions(context.Background(), &datav1.ListObjectVersionsRequest{
		Parent: obj.GetName(), Page: &commonv1.PageRequest{PageSize: pageSize, PageToken: first.GetPage().GetNextPageToken()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rest.GetVersions()) != 1 || rest.GetPage().GetNextPageToken() != "" {
		t.Fatalf("last page = %v, want the oldest only", rest)
	}
	got, err := e.readVersion(t, obj.GetName(), rest.GetVersions()[0].GetVersionId())
	if err != nil || string(got) != "v1" {
		t.Fatalf("the oldest reads %q, %v; want v1", got, err)
	}
	_, err = e.data.Object.ListObjectVersions(context.Background(), &datav1.ListObjectVersionsRequest{
		Parent: obj.GetName(), Page: &commonv1.PageRequest{PageToken: "nonsense"},
	})
	wantCode(t, err, connect.CodeInvalidArgument, wantMalformedPage)
}

func TestAbortingANewVersionKeepsTheObject(t *testing.T) {
	e := newVersionEnv(t, true)
	obj := e.mustUpload(t, []byte("v1"))
	up, err := e.data.MultipartUpload.InitiateMultipartUpload(context.Background(), &datav1.InitiateMultipartUploadRequest{
		Parent: e.srv.Collection().String(), Key: versionedKey, ContentType: testContentType,
		SizeBytes: paladintest.PartSize + 1, ChecksumAlgorithm: commonv1.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256,
	})
	if err != nil {
		t.Fatalf("InitiateMultipartUpload: %v", err)
	}
	if _, err := e.data.MultipartUpload.AbortMultipartUpload(context.Background(), &datav1.AbortMultipartUploadRequest{
		ObjectName: up.GetObject().GetName(), UploadId: up.GetUploadId(),
	}); err != nil {
		t.Fatalf("AbortMultipartUpload: %v", err)
	}
	if got, ok := e.srv.Content(obj.GetName()); !ok || string(got) != "v1" {
		t.Fatalf("after the abort the object reads %q, %v; want v1", got, ok)
	}
}

func TestAnUnversionedCollectionRecordsNoVersions(t *testing.T) {
	e := newVersionEnv(t, false)
	obj := e.mustUpload(t, []byte("v1"))
	if vs := e.versions(t, obj.GetName()); len(vs) != 0 {
		t.Fatalf("versions = %v, want none with versioning off", vs)
	}
	_, err := e.readVersion(t, obj.GetName(), absentVersion)
	wantCode(t, err, connect.CodeNotFound, wantNoBytes)
}
