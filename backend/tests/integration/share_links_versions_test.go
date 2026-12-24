//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"testing"
	"uuid"

	pbcommon "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	pbdata "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
)

const (
	// shareVersionedKey is the key the versioned test writes twice.
	shareVersionedKey = "versioned.txt"
	// shareVersionedDownloads is more downloads than the test redeems.
	shareVersionedDownloads = 10
)

// versioned turns versioning on for the bucket of the plane's collection.
func (p *sharePlane) versioned(t *testing.T) {
	t.Helper()
	if _, err := p.pool.Exec(context.Background(), `UPDATE buckets b SET versioning_enabled = true
		  FROM collections c WHERE c.bucket_id = b.id AND c.tenant_id = $1 AND c.name = $2`,
		p.tenant, shareCollection); err != nil {
		t.Fatalf("turn versioning on: %v", err)
	}
}

// upload writes body at shareVersionedKey through the data plane, as a
// client does, and returns the object as its completion left it, reading as
// the version the upload made.
func (p *sharePlane) upload(t *testing.T, body []byte) *pbdata.Object {
	t.Helper()
	up, err := p.signUpload(body, false)
	if err != nil {
		t.Fatalf("UploadObject: %v", err)
	}
	p.put(t, up, body)
	obj, err := p.completeUpload(up)
	if err != nil {
		t.Fatalf("CompleteObject: %v", err)
	}
	return obj
}

// signUpload asks for the URL of an upload of body at shareVersionedKey,
// replacing the object there when replace is set.
func (p *sharePlane) signUpload(body []byte, replace bool) (*pbdata.UploadObjectResponse, error) {
	sum := sha256.Sum256(body)
	return p.objects.UploadObject(withIdempotencyKey(p.call(context.Background()), uuid.NewV7().String()), &pbdata.UploadObjectRequest{
		Parent: fmt.Sprintf("tenants/%s/collections/%s", p.tenant, shareCollection), Key: shareVersionedKey,
		ContentType: "text/plain", SizeHintBytes: int64(len(body)),
		ChecksumAlgorithm: pbcommon.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256,
		ChecksumValue:     base64.StdEncoding.EncodeToString(sum[:]),
		ReplaceExisting:   replace,
	})
}

// completeUpload completes the upload up signed.
func (p *sharePlane) completeUpload(up *pbdata.UploadObjectResponse) (*pbdata.Object, error) {
	return p.objects.CompleteObject(p.call(context.Background()), &pbdata.CompleteObjectRequest{
		Name: up.GetObject().GetName(), VersionId: up.GetVersionId(),
	})
}

// put sends body through the URL up signed, as a client does.
func (p *sharePlane) put(t *testing.T, up *pbdata.UploadObjectResponse, body []byte) {
	t.Helper()
	ctx := context.Background()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, up.GetUploadUrl().GetUrl(), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range up.GetUploadUrl().GetRequiredHeaders() {
		req.Header.Set(k, v)
	}
	req.ContentLength = int64(len(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("signed PUT answered %d", resp.StatusCode)
	}
}

// fetch redeems path and reads what the redirect serves; a redemption that
// does not redirect answers its status and no body.
func (p *sharePlane) fetch(t *testing.T, path string) (int, []byte) {
	t.Helper()
	r := p.redeem(t, path)
	if r.status != http.StatusFound {
		return r.status, nil
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, r.location, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET the redirect: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET the redirect: %d", resp.StatusCode)
	}
	return r.status, body
}

func (p *sharePlane) current(t *testing.T, name string) *pbdata.Object {
	t.Helper()
	obj, err := p.objects.GetObject(p.call(context.Background()), &pbdata.GetObjectRequest{Name: name})
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	return obj
}

func (p *sharePlane) wantOrphaned(t *testing.T, step, name string) {
	t.Helper()
	if l := p.get(t, name); l.GetState() != pbdata.ShareLinkState_SHARE_LINK_STATE_ORPHANED {
		t.Errorf("after %s the link is %s, want orphaned", step, l.GetState())
	}
}

// A link in a versioned bucket serves the version it was made on through an
// overwrite, and goes ORPHANED once that version is deleted or its object
// goes to the trash; a restore from the trash does not bring it back
// (ADR-0054, decision 12).
func TestShareLinkServesItsVersionThroughAnOverwrite(t *testing.T) {
	p := newSharePlane(t, nil)
	p.versioned(t)
	first, second := []byte("the first version"), []byte("the second version")
	obj := p.upload(t, first)
	firstVersion := p.current(t, obj.GetName()).GetCurrentVersionId()
	link, path := p.createOn(t, obj.GetName(), shareVersionedDownloads)

	p.upload(t, second)
	if status, body := p.fetch(t, path); status != http.StatusFound || !bytes.Equal(body, first) {
		t.Fatalf("after an overwrite the link answered %d with %q, want 302 and %q", status, body, first)
	}

	if p.get(t, link.GetName()).GetVersionCurrent() {
		t.Error("after an overwrite the link still reports its version as current")
	}
	// Made current again, the version still serves through the link.
	if _, err := p.objects.RestoreObjectVersion(p.call(context.Background()), &pbdata.RestoreObjectVersionRequest{
		Name: obj.GetName() + "/versions/" + firstVersion, ResourceVersion: p.current(t, obj.GetName()).GetResourceVersion(),
	}); err != nil {
		t.Fatalf("RestoreObjectVersion: %v", err)
	}
	if status, body := p.fetch(t, path); status != http.StatusFound || !bytes.Equal(body, first) {
		t.Fatalf("after its version was restored the link answered %d with %q, want 302 and %q", status, body, first)
	}
	// And written over again, so the link's version is noncurrent once more.
	p.upload(t, second)

	newer, newerPath := p.createOn(t, obj.GetName(), shareVersionedDownloads)
	if !p.get(t, newer.GetName()).GetVersionCurrent() {
		t.Error("a link made on the current version reports it as not current")
	}
	if _, err := p.objects.DeleteObjectVersion(p.call(context.Background()), &pbdata.DeleteObjectVersionRequest{
		Name: obj.GetName() + "/versions/" + firstVersion, ResourceVersion: p.current(t, obj.GetName()).GetResourceVersion(),
	}); err != nil {
		t.Fatalf("DeleteObjectVersion: %v", err)
	}
	p.wantOrphaned(t, "the delete of its version", link.GetName())
	if status, _ := p.fetch(t, path); status != http.StatusGone {
		t.Errorf("after its version was deleted the link answered %d, want 410", status)
	}
	if status, body := p.fetch(t, newerPath); status != http.StatusFound || !bytes.Equal(body, second) {
		t.Fatalf("the link on the current version answered %d with %q, want 302 and %q", status, body, second)
	}

	ctx := p.call(context.Background())
	if _, err := p.objects.DeleteObject(ctx, &pbdata.DeleteObjectRequest{
		Name: obj.GetName(), ResourceVersion: p.current(t, obj.GetName()).GetResourceVersion(),
	}); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	// Orphaned by the trash itself, with no redemption in between: the
	// restore that follows does not bring the link back.
	if _, err := p.objects.RestoreObject(p.call(context.Background()), &pbdata.RestoreObjectRequest{
		Name: obj.GetName(), ResourceVersion: p.current(t, obj.GetName()).GetResourceVersion(),
	}); err != nil {
		t.Fatalf("RestoreObject: %v", err)
	}
	if status, _ := p.fetch(t, newerPath); status != http.StatusGone {
		t.Errorf("after a restore from the trash the link answered %d, want 410", status)
	}
	p.wantOrphaned(t, "the trash and a restore", newer.GetName())
}

// A taint orphans every link to the object as it is set, so clearing it
// later serves nothing again.
func TestATaintOrphansShareLinksForGood(t *testing.T) {
	p := newSharePlane(t, nil)
	link, path := p.create(t, shareVersionedDownloads)
	for _, taint := range []string{`{malware}`, `{}`} {
		if _, err := p.pool.Exec(context.Background(), `UPDATE objects SET taint = $2::text[]
			WHERE id = (SELECT object_id FROM share_links WHERE tenant_id = $1 LIMIT 1)`, p.tenant, taint); err != nil {
			t.Fatalf("set taint %s: %v", taint, err)
		}
	}
	p.wantOrphaned(t, "a taint set and cleared", link.GetName())
	if status, _ := p.fetch(t, path); status != http.StatusGone {
		t.Errorf("after a taint set and cleared the link answered %d, want 410", status)
	}
}
