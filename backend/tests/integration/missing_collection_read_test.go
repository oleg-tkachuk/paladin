//go:build integration

package integration

import (
	"testing"

	"connectrpc.com/connect/v2"

	objectpkg "github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/tests/integration/pgharness"
)

// Listing or counting a collection that does not exist answers not_found
// under the runtime role, while an empty collection that does exist still
// answers an empty success. Before, both answered the same empty success.
func TestCollectionReadsTellAMissingCollectionFromAnEmptyOne(t *testing.T) {
	t.Parallel()
	h := pgharness.Setup(t)
	tenant := mustCreateTenant(t, h.PoolMigrate, "missing-collection-read")
	const existing, missing = "docs", "no-such-collection"
	mustCreateCollection(t, h.PoolMigrate, tenant, existing)

	repo := adapters.NewObjectRepo(sqlc.New(h.PoolApp), h.PoolApp)
	objects := objectpkg.NewHandler(repo, presentStorage{}, allowAll{}, nil,
		statemachine.New(h.PoolApp), objectpkg.PresignConfig{})
	ctx := ctxAdmin(t, tenant)

	for _, tc := range []struct {
		collection string
		exists     bool
	}{
		{existing, true},
		{missing, false},
	} {
		_, _, listErr := objects.ListObjects(ctx, objectpkg.ListObjectsInput{Collection: tc.collection})
		_, countErr := objects.CountObjects(ctx, objectpkg.CountObjectsInput{Collection: tc.collection})
		for rpc, err := range map[string]error{"list": listErr, "count": countErr} {
			if tc.exists && err != nil {
				t.Errorf("%s %q: %v, want success", rpc, tc.collection, err)
			}
			if !tc.exists && connect.CodeOf(err) != connect.CodeNotFound {
				t.Errorf("%s %q: %v, want not_found", rpc, tc.collection, err)
			}
		}
	}
}
