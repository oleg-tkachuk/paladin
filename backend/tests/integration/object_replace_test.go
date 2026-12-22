//go:build integration

package integration

import (
	"bytes"
	"context"
	"net/http"
	"testing"

	"connectrpc.com/connect/v2"
)

// An upload with replace_existing to a key taken in a bucket with
// versioning off becomes the object's bytes, and the ones it had go
// (ADR-0054, stage 5c): their key is owed to the purge drainer, the version
// that held them is deleted and announced as deleted by an upload, and a
// share link made on them is orphaned. Without the flag the key stays
// taken.
func TestUploadReplacesTheObjectInAnUnversionedBucket(t *testing.T) {
	p := newSharePlane(t, nil)
	ctx := context.Background()
	first, second := []byte("the first bytes"), []byte("the second bytes")
	obj := p.upload(t, first)
	oldKey := p.storageKey(t, obj.GetObjectId())
	link, path := p.createOn(t, obj.GetName(), shareVersionedDownloads)

	if _, err := p.signUpload(second, false); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("an upload to a taken key without replace_existing = %v, want AlreadyExists", err)
	}
	up, err := p.signUpload(second, true)
	if err != nil {
		t.Fatalf("UploadObject with replace_existing: %v", err)
	}
	if up.GetVersionId() == "" || up.GetObject().GetObjectId() != obj.GetObjectId() {
		t.Fatalf("a replace answered version %q of object %q, want a new version of %q",
			up.GetVersionId(), up.GetObject().GetObjectId(), obj.GetObjectId())
	}
	p.put(t, up, second)
	if _, err := p.completeUpload(up); err != nil {
		t.Fatalf("CompleteObject: %v", err)
	}

	_, newerPath := p.createOn(t, obj.GetName(), shareVersionedDownloads)
	if status, body := p.fetch(t, newerPath); status != http.StatusFound || !bytes.Equal(body, second) {
		t.Fatalf("the object after a replace served %d %q, want 302 and %q", status, body, second)
	}
	p.wantOrphaned(t, "a replace of its bytes", link.GetName())
	if status, _ := p.fetch(t, path); status != http.StatusGone {
		t.Errorf("a link on the replaced bytes answered %d, want 410", status)
	}

	var versions, owed, announced int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM object_versions WHERE object_id = $1`, obj.GetObjectId()).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM pending_purges WHERE object_id = $1 AND storage_key = $2`, obj.GetObjectId(), oldKey).Scan(&owed); err != nil {
		t.Fatal(err)
	}
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM event_outbox
		 WHERE event_type = 'paladin.object.version_deleted'
		   AND event_payload->'payload'->>'object_id' = $1
		   AND event_payload->'payload'->>'source' = 'upload'`, obj.GetObjectId()).Scan(&announced); err != nil {
		t.Fatal(err)
	}
	if versions != 1 || owed != 1 || announced != 1 {
		t.Errorf("after a replace: %d versions, the old key owed %d times, announced %d times; want 1, 1, 1", versions, owed, announced)
	}
}

// A replace is refused while the current version is under a legal hold:
// at the upload, and at the completion of an upload signed before the hold
// was placed. The object keeps its bytes. A lock needs a version to hold,
// which an object in a bucket with versioning off has once a replace made
// one.
func TestUploadReplaceRefusedUnderALegalHold(t *testing.T) {
	p := newSharePlane(t, nil)
	first, held, refused := []byte("first bytes"), []byte("held bytes"), []byte("refused bytes")
	obj := p.upload(t, first)
	up, err := p.signUpload(held, true)
	if err != nil {
		t.Fatalf("UploadObject with replace_existing: %v", err)
	}
	p.put(t, up, held)
	if _, err := p.completeUpload(up); err != nil {
		t.Fatalf("CompleteObject: %v", err)
	}

	late, err := p.signUpload(refused, true)
	if err != nil {
		t.Fatalf("UploadObject with replace_existing before the hold: %v", err)
	}
	p.put(t, late, refused)
	if _, err := p.pool.Exec(context.Background(), `INSERT INTO object_locks (tenant_id, version_id, legal_hold)
		SELECT tenant_id, current_version_id, true FROM objects WHERE id = $1`, obj.GetObjectId()); err != nil {
		t.Fatalf("place a legal hold: %v", err)
	}
	if _, err := p.completeUpload(late); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("CompleteObject of a replace under a hold placed since = %v, want FailedPrecondition", err)
	}
	if _, err := p.signUpload(refused, true); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("UploadObject with replace_existing under a hold = %v, want FailedPrecondition", err)
	}
	_, path := p.createOn(t, obj.GetName(), shareVersionedDownloads)
	if status, body := p.fetch(t, path); status != http.StatusFound || !bytes.Equal(body, held) {
		t.Fatalf("the held object served %d %q, want 302 and %q", status, body, held)
	}
}

// storageKey reads the key the object's bytes are at.
func (p *sharePlane) storageKey(t *testing.T, objectID string) string {
	t.Helper()
	var key string
	if err := p.pool.QueryRow(context.Background(), `SELECT storage_key FROM objects WHERE id = $1`, objectID).Scan(&key); err != nil {
		t.Fatalf("read the storage key of %s: %v", objectID, err)
	}
	return key
}
