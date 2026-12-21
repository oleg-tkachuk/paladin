//go:build integration

package components

import (
	"context"
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"
)

// A version records the key of its bytes (ADR-0054). A delete marker has
// none, and a later promote under the same key takes it from the version
// whose bytes it replaced, so a key belongs to one version at most.
func TestObjectVersion_RecordsItsStorageKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	tenant, _ := mkTenant(t, ctx, admin, "shared")
	seedBucketRow(t, ctx, admin)
	seedCollectionFor(t, ctx, admin, tenant, "docs")
	var (
		objectID uuid.UUID
		key      string
	)
	if err := admin.QueryRow(ctx, `
		INSERT INTO objects (tenant_id, collection_id, path, state, content_type, placement_bucket_id, storage_key)
		SELECT $1, c.id, 'report.txt', 'AVAILABLE', 'text/plain', c.bucket_id, `+objectrow.EarlierKey("$1", "c.name", "'report.txt'")+`
		  FROM collections c WHERE c.tenant_id = $1 AND c.name = 'docs'
		RETURNING id, storage_key`, tenant).Scan(&objectID, &key); err != nil {
		t.Fatal(err)
	}

	repo := adapters.NewObjectVersionRepo(sqlc.New(rlsPool(t, ctx, admin)))
	asTenant := auth.WithPrincipal(ctx, &auth.Principal{TenantID: tenant})
	insert := func(marker bool) uuid.UUID {
		t.Helper()
		id := uuid.NewV7()
		if err := repo.Insert(asTenant, objecth.ObjectVersion{VersionID: id, ObjectID: objectID, IsDeleteMarker: marker}); err != nil {
			t.Fatalf("insert version (marker %v): %v", marker, err)
		}
		return id
	}
	keyOf := func(id uuid.UUID) string {
		t.Helper()
		v, err := repo.Get(asTenant, id)
		if err != nil {
			t.Fatalf("get version %s: %v", id, err)
		}
		return v.StorageKey
	}

	first := insert(false)
	if got := keyOf(first); got != key {
		t.Fatalf("first version's key = %q, want the object's %q", got, key)
	}
	marker := insert(true)
	if got := keyOf(marker); got != "" {
		t.Fatalf("delete marker's key = %q, want none", got)
	}
	if got := keyOf(first); got != key {
		t.Fatalf("first version's key after a marker = %q, want %q", got, key)
	}
	second := insert(false)
	if got := keyOf(second); got != key {
		t.Fatalf("second version's key = %q, want %q", got, key)
	}
	if got := keyOf(first); got != "" {
		t.Fatalf("replaced version's key = %q, want none", got)
	}
}
