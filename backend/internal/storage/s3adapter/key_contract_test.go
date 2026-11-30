package s3adapter

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/multiparth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
)

// pathOf is the path a test object of (tenantID, collection, key) is at.
func pathOf(tenantID uuid.UUID, collection, key string) storagepath.Path {
	p, err := storagepath.ComposePath(tenantID, collection, key)
	if err != nil {
		panic(err)
	}
	return p
}

// Every call that addresses an object refuses one that names no path, and
// sends nothing: the adapter composes no path of its own (ADR-0052).
func TestEveryObjectCallRefusesTheZeroPath(t *testing.T) {
	f := newFakeS3(t)
	c := newTestClient(t, f.srv.URL)
	var none storagepath.Path
	ok := objecth.Location{Bucket: "b", Path: pathOf(testTenant, "ok", "k")}
	bad := objecth.Location{Bucket: "b"}

	calls := map[string]func() error{
		"PresignPut": func() error {
			_, _, _, err := c.PresignPut(testCtx, objecth.PresignPutArgs{Bucket: "b"})
			return err
		},
		"PresignPost": func() error {
			_, _, _, err := c.PresignPost(testCtx, objecth.PresignPostArgs{Bucket: "b", ChecksumAlgo: "SHA256"})
			return err
		},
		"PresignGet": func() error {
			_, _, _, err := c.PresignGet(testCtx, objecth.PresignGetArgs{Bucket: "b"})
			return err
		},
		"Head": func() error {
			_, _, _, _, err := c.Head(testCtx, "b", none, "")
			return err
		},
		"CopyObject destination": func() error { return c.CopyObject(testCtx, ok, bad) },
		"CopyObject source":      func() error { return c.CopyObject(testCtx, bad, ok) },
		"GetStream": func() error {
			_, _, err := c.GetStream(testCtx, "b", none)
			return err
		},
		"DeleteObject": func() error { return c.DeleteObject(testCtx, "b", none) },
		"InitiateMultipart": func() error {
			_, err := c.InitiateMultipart(testCtx, "b", none, "", "", "")
			return err
		},
		"CompleteMultipart": func() error {
			_, _, err := c.CompleteMultipart(testCtx, "b", none, fakeUploadID, "", nil)
			return err
		},
		"ListMultipartParts": func() error {
			_, _, err := c.ListMultipartParts(testCtx, "b", none, fakeUploadID, 0, 0)
			return err
		},
		"AbortMultipart": func() error { return c.AbortMultipart(testCtx, "b", none, fakeUploadID) },
		"PresignPart": func() error {
			_, _, _, err := c.PresignPart(testCtx, "b", none, fakeUploadID, multiparth.PartBinding{Number: 1}, 0)
			return err
		},
		"Open": func() error {
			_, err := c.Open(testCtx, "b", none, "", 0)
			return err
		},
		"PublicURL": func() error {
			_, err := c.PublicURL(testCtx, "b", "", none)
			return err
		},
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, ErrNoPath) {
			t.Errorf("%s: err = %v, want ErrNoPath", name, err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) != 0 {
		t.Errorf("%d requests reached the store for calls naming no path", len(f.reqs))
	}
}

// The adapter reads and writes at the path it is given, whatever layout
// composed it: a row's own layout reaches the store verbatim.
func TestTheAdapterUsesThePathItIsGiven(t *testing.T) {
	f := newFakeS3(t)
	c := newTestClient(t, f.srv.URL)
	own := testTenant.String() + "/_0190a3b2-7c4d-7e8f-9a0b-1c2d3e4f5a6b/a/b.pdf"
	path, err := storagepath.StoredPath(testTenant, own)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteObject(testCtx, "b", path); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	if reqs := f.requestsFor(http.MethodDelete, own); len(reqs) != 1 {
		t.Errorf("requests = %+v, want one DELETE at %s", f.reqs, own)
	}
}

// ListMultipartParts reads back what the store recorded: each part's number,
// etag, size and whichever checksum it carries, and the marker to page from.
func TestListMultipartParts(t *testing.T) {
	const (
		sha256Part, crc32cPart = 1, 2
		partSize               = 5242880
	)
	f := newFakeS3(t)
	f.route = func(w http.ResponseWriter, r *http.Request, _, _ string) bool {
		if r.Method != http.MethodGet || !r.URL.Query().Has("uploadId") {
			return false
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<ListPartsResult><IsTruncated>true</IsTruncated>`+
			`<Part><PartNumber>%d</PartNumber><ETag>&quot;e1&quot;</ETag><Size>%d</Size><LastModified>2026-01-01T00:00:00Z</LastModified><ChecksumSHA256>s1</ChecksumSHA256></Part>`+
			`<Part><PartNumber>%d</PartNumber><ETag>&quot;e2&quot;</ETag><Size>%d</Size><ChecksumCRC32C>c2</ChecksumCRC32C></Part>`+
			`</ListPartsResult>`, sha256Part, partSize, crc32cPart, partSize))
		return true
	}
	c := newTestClient(t, f.srv.URL)
	parts, next, err := c.ListMultipartParts(testCtx, "b", pathOf(testTenant, "ok", "k"), fakeUploadID, 2, 0)
	if err != nil {
		t.Fatalf("ListMultipartParts: %v", err)
	}
	if len(parts) != 2 || next != crc32cPart {
		t.Fatalf("parts = %+v, next = %d", parts, next)
	}
	if p := parts[0]; p.PartNumber != sha256Part || p.ETag != "e1" || p.SizeBytes != partSize || p.Checksum != "s1" || p.UploadedAt.IsZero() {
		t.Errorf("first part = %+v", p)
	}
	if p := parts[1]; p.Checksum != "c2" {
		t.Errorf("second part = %+v", p)
	}
	reqs := f.requestsFor(http.MethodGet, pathOf(testTenant, "ok", "k").String())
	if len(reqs) != 1 || reqs[0].Query.Get("max-parts") != "2" {
		t.Errorf("requests = %+v, want one ListParts with max-parts", reqs)
	}
}
