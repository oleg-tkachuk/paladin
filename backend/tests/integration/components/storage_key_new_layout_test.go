//go:build integration

package components

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/checksum"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// newLayoutKey is the key a deleted object and a newer upload share.
const newLayoutKey = "shared/report.pdf"

// registerAt registers a PENDING upload of body at newLayoutKey as
// UploadObject does — the row's id minted, its own path chosen from it —
// and signs its PUT URL there.
func registerAt(t *testing.T, ctx context.Context, s urlKeyStore, repo *adapters.ObjectRepo, body []byte) (objecth.Object, signedPut) {
	t.Helper()
	id := uuid.NewV7()
	path, err := objecth.NewObjectPath(s.f.tenantID, id, newLayoutKey)
	if err != nil {
		t.Fatal(err)
	}
	size := int64(len(body))
	obj, err := repo.CreateObject(ctx, objecth.CreateObjectArgs{
		ObjectID: id, TenantID: s.f.tenantID, Collection: s.f.collection, Key: newLayoutKey, Path: path,
		ContentType: urlKeyContentType, SizeBytes: &size, PresignExpiresAt: time.Now().Add(urlKeyTTL),
		UploadBackendID: s.f.backend, UploadBucket: s.f.bucket,
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	sum := sha256.Sum256(body)
	u, h, exp, err := s.objects.PresignPut(ctx, objecth.PresignPutArgs{
		BackendID: s.f.backend, Bucket: s.f.bucket, Path: path, ContentType: urlKeyContentType,
		SizeBytes: size, ChecksumAlgo: checksum.SHA256,
		ChecksumValue: base64.StdEncoding.EncodeToString(sum[:]), TTL: urlKeyTTL,
	})
	if err != nil {
		t.Fatalf("presign put: %v", err)
	}
	return obj, signedPut{url: u, headers: h, body: body, expires: exp}
}

// sizeAt is the size the bucket holds at the row's path, -1 when nothing.
func sizeAt(t *testing.T, ctx context.Context, s urlKeyStore, obj objecth.Object) int64 {
	t.Helper()
	path, err := storagepath.StoredPath(obj.TenantID, obj.StorageKey)
	if err != nil {
		t.Fatal(err)
	}
	_, size, _, _, err := s.objects.Head(ctx, s.f.backend, s.f.bucket, path, "")
	if err != nil {
		return -1
	}
	return size
}

// A permanently deleted object's upload URL writes a path no newer upload at
// the same key reads (ADR-0052): whichever PUT lands first, the newer upload
// is accepted and its bytes are its own.
func TestADeletedObjectsURLCannotTakeANewerUploadsKey(t *testing.T) {
	t.Parallel()
	for _, deletedFirst := range []bool{true, false} {
		name := "the deleted object's URL writes first"
		if !deletedFirst {
			name = "the newer upload writes first"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			pool := startPostgres(t)
			f := seedFixture(t, ctx, pool)
			s := startURLKeyStore(t, ctx, f)
			repo := adapters.NewObjectRepo(sqlc.New(pool), pool)

			oldBody, newBody := []byte("bytes of the deleted object"), []byte("the newer upload's bytes, longer")
			deleted, oldPut := registerAt(t, ctx, s, repo, oldBody)
			mustExec(t, ctx, pool, `DELETE FROM objects WHERE id = $1`, deleted.ObjectID)
			newer, newPut := registerAt(t, ctx, s, repo, newBody)

			if deleted.StorageKey == newer.StorageKey ||
				!strings.HasSuffix(deleted.StorageKey, "/"+newLayoutKey) || !strings.HasSuffix(newer.StorageKey, "/"+newLayoutKey) {
				t.Fatalf("paths %q and %q; want each row's own, ending in the key", deleted.StorageKey, newer.StorageKey)
			}
			first, second := oldPut, newPut
			if !deletedFirst {
				first, second = newPut, oldPut
			}
			for _, p := range []signedPut{first, second} {
				if code, _ := p.put(t, ctx); code != http.StatusOK {
					t.Fatalf("PUT %d bytes = %d, want 200: neither URL can refuse the other", len(p.body), code)
				}
			}
			if got := sizeAt(t, ctx, s, newer); got != int64(len(newBody)) {
				t.Errorf("the newer row's path holds %d bytes, want its own %d", got, len(newBody))
			}
			if got := sizeAt(t, ctx, s, deleted); got != int64(len(oldBody)) {
				t.Errorf("the deleted row's path holds %d bytes, want the %d its URL wrote", got, len(oldBody))
			}
		})
	}
}
