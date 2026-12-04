package objecth

import (
	"context"
	"fmt"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
)

// missingCollectionRepo has no collection at all: the binding lookup finds
// none, as the store reports it, and every read under it would answer empty.
type missingCollectionRepo struct {
	aggregateRepo
}

func (*missingCollectionRepo) LookupBucket(_ context.Context, _ uuid.UUID, collection string, _ bucketgate.Access) (string, string, error) {
	return "", "", fmt.Errorf("collection %q %w", collection, apiutil.ErrNotFound)
}

func (*missingCollectionRepo) ListObjects(context.Context, ListObjectsArgs) ([]Object, string, error) {
	return nil, "", nil
}

// collectionReads are the reads over a whole collection: none has an object
// to prove the collection exists, so each must say when it does not.
func collectionReads(collection string) map[string]func(context.Context, *Handler) error {
	return map[string]func(context.Context, *Handler) error{
		opList: func(ctx context.Context, h *Handler) error {
			_, _, err := h.ListObjects(ctx, ListObjectsInput{Collection: collection})
			return err
		},
		opListFolders: func(ctx context.Context, h *Handler) error {
			_, _, err := h.ListCommonPrefixes(ctx, ListObjectsInput{Collection: collection, Delimiter: "/"})
			return err
		},
		opCount: func(ctx context.Context, h *Handler) error {
			_, err := h.CountObjects(ctx, CountObjectsInput{Collection: collection})
			return err
		},
		opCountFacets: func(ctx context.Context, h *Handler) error {
			_, err := h.CountObjectFacets(ctx, ListObjectsInput{Collection: collection})
			return err
		},
		opListTags: func(ctx context.Context, h *Handler) error {
			_, err := h.ListDistinctTags(ctx, collection, "", 0)
			return err
		},
	}
}

// A read over a collection that does not exist used to answer an empty
// success, indistinguishable from an empty collection. It answers not_found,
// and only once the caller is authorized: a denied caller learns nothing
// about which collections exist.
func TestCollectionReadsAnswerNotFoundForAMissingCollection(t *testing.T) {
	const collection = "no-such-collection"
	for _, tc := range []struct {
		name   string
		policy cedar.Authorizer
		want   connect.Code
	}{
		{"authorized", allowAll{}, connect.CodeNotFound},
		{"denied", denyAll{}, connect.CodePermissionDenied},
	} {
		for op, call := range collectionReads(collection) {
			t.Run(tc.name+"/"+op, func(t *testing.T) {
				ctx := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "u1", TenantID: uuid.New()})
				h := &Handler{repo: &missingCollectionRepo{}, policy: tc.policy, filter: cel.NewEvaluator()}
				err := call(ctx, h)
				if got := connect.CodeOf(err); got != tc.want {
					t.Fatalf("code = %v (%v), want %v", got, err, tc.want)
				}
			})
		}
	}
}

// A lookup that fails for any other reason stays best-effort: the read goes on
// and answers, rather than reporting a collection missing that may exist.
func TestCollectionReadsGoOnWhenTheBindingLookupFails(t *testing.T) {
	const collection = "docs"
	for op, call := range collectionReads(collection) {
		t.Run(op, func(t *testing.T) {
			ctx := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "u1", TenantID: uuid.New()})
			repo := &aggregateRepo{bucketErr: errBucketStore}
			h := &Handler{repo: &listingAggregateRepo{aggregateRepo: repo}, policy: allowAll{}, filter: cel.NewEvaluator()}
			if err := call(ctx, h); err != nil {
				t.Fatalf("err = %v, want the read to go on", err)
			}
		})
	}
}

// listingAggregateRepo is aggregateRepo that also lists (empty).
type listingAggregateRepo struct {
	*aggregateRepo
}

func (*listingAggregateRepo) ListObjects(context.Context, ListObjectsArgs) ([]Object, string, error) {
	return nil, "", nil
}
