//go:build integration

package components

import (
	"context"
	"errors"
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// A version row is written by the request's tenant through the RLS pool, so
// its tenant has to be the object's. The insert named no tenant, and every
// promotion under RLS failed the policy: no version was ever recorded.
func TestObjectVersion_RecordedUnderRLS(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	tenantA, _ := mkTenant(t, ctx, admin, "shared")
	tenantB, _ := mkTenant(t, ctx, admin, "shared")
	seedBucketRow(t, ctx, admin)
	objectOf := func(tenant uuid.UUID) uuid.UUID {
		t.Helper()
		seedCollectionFor(t, ctx, admin, tenant, "docs")
		var id uuid.UUID
		if err := admin.QueryRow(ctx, `
			INSERT INTO objects (tenant_id, collection_id, path, state, content_type, placement_bucket_id, storage_key)
			SELECT $1, c.id, 'report.txt', 'AVAILABLE', 'text/plain', c.bucket_id, `+objectrow.EarlierKey("$1", "c.name", "'report.txt'")+`
			  FROM collections c WHERE c.tenant_id = $1 AND c.name = 'docs'
			RETURNING id`, tenant).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mine, theirs := objectOf(tenantA), objectOf(tenantB)

	pool := rlsPool(t, ctx, admin)
	repo := adapters.NewObjectVersionRepo(sqlc.New(pool))
	asA := auth.WithPrincipal(ctx, &auth.Principal{TenantID: tenantA})

	if err := repo.Insert(asA, objecth.ObjectVersion{ObjectID: mine, ContentType: "text/plain"}); err != nil {
		t.Fatalf("insert a version of the tenant's own object: %v", err)
	}
	got, _, err := repo.List(asA, mine, 10, "")
	if err != nil || len(got) != 1 {
		t.Fatalf("list: %d versions, err %v; want 1", len(got), err)
	}
	var tenant uuid.UUID
	if err := admin.QueryRow(ctx, `SELECT tenant_id FROM object_versions WHERE object_id = $1`, mine).Scan(&tenant); err != nil || tenant != tenantA {
		t.Fatalf("version's tenant = %s (err %v), want the object's %s", tenant, err, tenantA)
	}

	// Another tenant's object is not there for this tenant: no row, and a
	// refusal rather than a silent success.
	err = repo.Insert(asA, objecth.ObjectVersion{ObjectID: theirs})
	if !errors.Is(err, objecth.ErrObjectNotFound) {
		t.Fatalf("insert a version of another tenant's object: err = %v, want ErrObjectNotFound", err)
	}
	var n int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM object_versions WHERE object_id = $1`, theirs).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d versions of another tenant's object (err %v), want 0", n, err)
	}
}
