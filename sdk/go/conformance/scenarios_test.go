// Package conformance runs the shared SDK scenarios (sdk/testdata/scenarios.json)
// against the SDK's fake on every run, and, under the sdkconformance tag,
// against a live server — the compose stack backend/scripts/verify-stack.sh
// boots, phase sdk. The Python SDK runs the same scenarios against its own
// fake and the same server, so neither SDK nor either fake can disagree with
// the server and both pass.
//
//	PALADIN_SDK_DATA_URL=http://localhost:18080 PALADIN_SDK_TOKEN=… \
//	PALADIN_SDK_COLLECTION=tenants/…/collections/default \
//	go test -tags=sdkconformance ./conformance/...
package conformance

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"testing"

	"connectrpc.com/connect/v2"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	datav1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladintest"
)

const (
	scenariosFile = "../../testdata/scenarios.json"
	// multipartSize is over the threshold the scenario sets, so the upload
	// goes in parts.
	multipartThreshold = 5 << 20
	multipartSize      = 2*multipartThreshold + 7
	smallSize          = 4 << 10
)

type env struct {
	data       *paladin.DataPlane
	collection paladin.CollectionName
	// versioned is a collection on a bucket with versioning on.
	versioned paladin.CollectionName
}

// versionedCollection is the collection the fake keeps versions in.
const versionedCollection = "versioned"

func random(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func key(t *testing.T) string { return "sdk-conformance/" + t.Name() + "/" + rand.Text() }

func put(t *testing.T, e env, k string, body []byte, threshold int64) *datav1.Object {
	t.Helper()
	obj, err := upload(e, e.collection, k, body, threshold, false)
	if err != nil {
		t.Fatal(err)
	}
	return obj
}

func upload(e env, c paladin.CollectionName, k string, body []byte, threshold int64, replace bool) (*datav1.Object, error) {
	return paladin.Upload(context.Background(), e.data, paladin.UploadInput{
		Parent: c.String(), Key: k, ContentType: "application/octet-stream",
		Size: int64(len(body)), Body: bytes.NewReader(body), ReplaceExisting: replace,
	}, paladin.UploadOptions{MultipartThreshold: threshold})
}

// readVersion reads version id of the object name through a DownloadObject URL.
func readVersion(t *testing.T, e env, name, id string) []byte {
	t.Helper()
	resp, err := e.data.Object.DownloadObject(context.Background(), &datav1.DownloadObjectRequest{Name: name, VersionId: id})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, resp.GetDownloadUrl().GetUrl(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range resp.GetDownloadUrl().GetRequiredHeaders() {
		req.Header.Set(k, v)
	}
	got, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = got.Body.Close() }()
	b, err := io.ReadAll(got.Body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func versionsOf(t *testing.T, e env, name string) []*datav1.ObjectVersion {
	t.Helper()
	resp, err := e.data.Object.ListObjectVersions(context.Background(), &datav1.ListObjectVersionsRequest{Parent: name})
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetVersions()
}

func get(t *testing.T, e env, name string, opts paladin.DownloadOptions) []byte {
	t.Helper()
	r, err := paladin.Download(context.Background(), e.data, name, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

var scenarios = map[string]func(*testing.T, env){
	"upload_small": func(t *testing.T, e env) {
		body := random(t, smallSize)
		obj := put(t, e, key(t), body, 0)
		if !bytes.Equal(get(t, e, obj.GetName(), paladin.DownloadOptions{}), body) {
			t.Error("the content read back differs")
		}
	},
	"upload_multipart": func(t *testing.T, e env) {
		body := random(t, multipartSize)
		obj := put(t, e, key(t), body, multipartThreshold)
		// The server answered a completed multipart upload with the name
		// alone; it answers with the object as stored now.
		if obj.GetSizeBytes() != int64(len(body)) || obj.GetCollection() == "" {
			t.Errorf("Upload returned %v, want the stored object", obj)
		}
		if !bytes.Equal(get(t, e, obj.GetName(), paladin.DownloadOptions{}), body) {
			t.Error("the content read back differs")
		}
	},
	"range_read": func(t *testing.T, e env) {
		body := random(t, smallSize)
		obj := put(t, e, key(t), body, 0)
		if got := get(t, e, obj.GetName(), paladin.DownloadOptions{Offset: 100, Length: 50}); !bytes.Equal(got, body[100:150]) {
			t.Error("the range read back differs")
		}
	},
	"lookup_by_uri": func(t *testing.T, e env) {
		k := key(t)
		body := random(t, smallSize)
		put(t, e, k, body, 0)
		r, err := paladin.DownloadURI(context.Background(), e.data,
			paladin.ObjectURI{Collection: e.collection, Key: k}.String(), paladin.DownloadOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		if got, _ := io.ReadAll(r); !bytes.Equal(got, body) {
			t.Error("the object found by URI differs")
		}
	},
	"list_pages": func(t *testing.T, e env) {
		for range 3 {
			put(t, e, key(t), random(t, 1), 0)
		}
		// One per page, so following the pages is what finds them all.
		const pageSize = 1
		seen := 0
		for _, err := range paladin.Pages(context.Background(), e.data.Object.ListObjects,
			&datav1.ListObjectsRequest{Parent: e.collection.String(), Page: &commonv1.PageRequest{PageSize: pageSize}},
			(*datav1.ListObjectsResponse).GetObjects) {
			if err != nil {
				t.Fatal(err)
			}
			seen++
		}
		if seen < 3 {
			t.Errorf("listed %d objects, want at least the 3 just uploaded (page size %d)", seen, pageSize)
		}
	},
	"not_found_is_typed": func(t *testing.T, e env) {
		name := e.collection.String() + "/objects/00000000-0000-4000-8000-000000000000"
		_, err := e.data.Object.GetObject(context.Background(), &datav1.GetObjectRequest{Name: name})
		if !errors.Is(err, paladin.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	},
	"idempotent_replay": func(t *testing.T, e env) {
		ctx := paladin.WithIdempotencyKey(context.Background(), rand.Text())
		// The upload is never sent: the request only has to be one the
		// server accepts, which means a checksum to bind its URL to.
		body := []byte("x")
		sum, err := paladin.Checksum(paladin.ChecksumSHA256, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req := &datav1.UploadObjectRequest{
			Parent: e.collection.String(), Key: key(t), ContentType: "text/plain",
			SizeHintBytes: int64(len(body)), ChecksumValue: sum,
		}
		first, err := e.data.Object.UploadObject(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		again, err := e.data.Object.UploadObject(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if again.GetObject().GetName() != first.GetObject().GetName() {
			t.Errorf("a repeat with the same key made %s, want the first response's %s",
				again.GetObject().GetName(), first.GetObject().GetName())
		}
	},
	"replace_existing": func(t *testing.T, e env) {
		k := key(t)
		first := put(t, e, k, random(t, smallSize), 0)
		if _, err := upload(e, e.collection, k, random(t, smallSize), 0, false); connect.CodeOf(err) != connect.CodeAlreadyExists {
			t.Fatalf("an upload to a key taken = %v, want already_exists", err)
		}
		body := random(t, smallSize)
		replaced, err := upload(e, e.collection, k, body, 0, true)
		if err != nil {
			t.Fatal(err)
		}
		if replaced.GetObjectId() != first.GetObjectId() || !bytes.Equal(get(t, e, first.GetName(), paladin.DownloadOptions{}), body) {
			t.Errorf("the replacement is %v, want object %s reading as the new bytes", replaced, first.GetObjectId())
		}
	},
	"versions_kept_and_restored": func(t *testing.T, e env) {
		k := key(t)
		v1, v2 := random(t, smallSize), random(t, smallSize)
		if _, err := upload(e, e.versioned, k, v1, 0, false); err != nil {
			t.Fatal(err)
		}
		obj, err := upload(e, e.versioned, k, v2, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		vs := versionsOf(t, e, obj.GetName())
		if len(vs) != 2 || !vs[0].GetIsCurrent() || vs[1].GetIsCurrent() || !vs[1].GetHasBytes() {
			t.Fatalf("versions = %v, want the new one current over the first", vs)
		}
		if !bytes.Equal(readVersion(t, e, obj.GetName(), vs[1].GetVersionId()), v1) {
			t.Error("the first version reads back differently")
		}
		restored, err := e.data.Object.RestoreObjectVersion(context.Background(), &datav1.RestoreObjectVersionRequest{
			Name: vs[1].GetName(), ResourceVersion: obj.GetResourceVersion(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(get(t, e, obj.GetName(), paladin.DownloadOptions{}), v1) {
			t.Error("after the restore the object does not read as the first version")
		}
		if _, err := e.data.Object.DeleteObject(context.Background(), &datav1.DeleteObjectRequest{
			Name: obj.GetName(), ResourceVersion: restored.GetResourceVersion(),
		}); err != nil {
			t.Fatal(err)
		}
		if vs := versionsOf(t, e, obj.GetName()); len(vs) != 3 || !vs[0].GetIsDeleteMarker() || !vs[0].GetIsCurrent() || vs[0].GetHasBytes() {
			t.Errorf("after the delete versions = %v, want a current delete marker on top", vs)
		}
	},
	"error_names_the_release": func(t *testing.T, e env) {
		name := e.collection.String() + "/objects/00000000-0000-4000-8000-000000000000"
		_, err := e.data.Object.GetObject(context.Background(), &datav1.GetObjectRequest{Name: name})
		var pe *paladin.Error
		if !errors.As(err, &pe) || pe.ServerVersion == "" {
			t.Errorf("err = %v; want a *paladin.Error naming the server's release", err)
		}
	},
}

func TestEveryScenarioIsImplemented(t *testing.T) {
	raw, err := os.ReadFile(scenariosFile)
	if err != nil {
		t.Fatal(err)
	}
	var listed struct{ Scenarios []string }
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	var have []string
	for name := range scenarios {
		have = append(have, name)
	}
	sort.Strings(have)
	sort.Strings(listed.Scenarios)
	if fmt.Sprint(have) != fmt.Sprint(listed.Scenarios) {
		t.Fatalf("this runner implements %v, the shared list is %v", have, listed.Scenarios)
	}
}

// The fake answers every scenario as the server does, so a consumer's unit
// tests against it hold to what the stack gate holds the server to.
func TestScenariosAgainstTheFake(t *testing.T) {
	fake := paladintest.New(t)
	versioned := fake.Collection(versionedCollection)
	fake.SetVersioning(versioned, true)
	e := env{data: fake.Connect().Data, collection: fake.Collection(), versioned: versioned}
	for name, run := range scenarios {
		t.Run(name, func(t *testing.T) { run(t, e) })
	}
}
