package multiparth

import (
	"context"
	"slices"
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
)

// Every call a session makes reaches the store at the path its row records
// (ADR-0052), not at one composed from its collection and key: the test
// session records a path of the row's own layout, which no composition gives.
func TestASessionCallsTheStoreAtItsRecordedPath(t *testing.T) {
	tid := uuid.New()
	want := testRowPath(tid, testSessionObject).String()
	for _, tc := range []struct {
		op   string
		call func(h *Handler, ctx context.Context) error
	}{
		{"presign-part", func(h *Handler, ctx context.Context) error {
			_, _, _, err := h.PresignPart(ctx, "up-1", 1, 0, testPartChecksum, SessionRef{})
			return err
		}},
		{"list", func(h *Handler, ctx context.Context) error {
			_, _, err := h.ListParts(ctx, "up-1", 0, "", SessionRef{})
			return err
		}},
		{"complete", func(h *Handler, ctx context.Context) error {
			_, err := h.CompleteMultipartUpload(ctx, CompleteArgs{UploadID: "up-1", Parts: completeParts()})
			return err
		}},
		{"abort", func(h *Handler, ctx context.Context) error {
			return h.AbortMultipartUpload(ctx, "up-1", SessionRef{})
		}},
	} {
		t.Run(tc.op, func(t *testing.T) {
			storage := &fakeStorage{}
			h := NewHandler(sessionRepo(tid), storage, allow(), &fakeSM{}, testTTLPolicy(), testUploadLimits)
			if err := tc.call(h, authedCtx(tid)); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(storage.paths, tc.op+" "+want) {
				t.Errorf("the store was called %v; want %s at %s", storage.paths, tc.op, want)
			}
		})
	}
}

// Initiate chooses the object's path once — its row's own, for the id it
// mints first (objecth.NewObjectPath) — and uses it for the storage upload,
// the public URL and the row it records.
func TestInitiateUsesOnePathForTheUploadTheURLAndTheRow(t *testing.T) {
	tid := uuid.New()
	repo := &fakeRepo{public: true}
	storage := &fakeStorage{}
	args := InitiateArgs{Collection: "docs", ContentType: "application/pdf", SizeHint: 1024}
	if _, err := newHandler(repo, storage, allow()).InitiateMultipartUpload(authedCtx(tid), args); err != nil {
		t.Fatal(err)
	}
	recorded := repo.lastInitiate.args.Path
	want, err := objecth.NewObjectPath(tid, repo.lastInitiate.objectID, repo.lastInitiate.args.Key)
	if err != nil {
		t.Fatal(err)
	}
	if recorded != want {
		t.Fatalf("the row records %q, want %q", recorded, want)
	}
	for _, op := range []string{"public-url", "initiate"} {
		if !slices.Contains(storage.paths, op+" "+want.String()) {
			t.Errorf("the store was called %v; want %s at %s", storage.paths, op, want)
		}
	}
}
