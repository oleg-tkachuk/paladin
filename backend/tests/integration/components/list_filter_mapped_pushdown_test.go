//go:build integration

package components

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	objectkey "github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/collectionh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/tenanth"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// Fields whose CEL value is not one column read verbatim — the derived
// `search`, a collection's `backend/bucket` pair, a bucket's backend name, an
// enum read as text — reach the table too, exclusions included. Each case
// seeds four rows that sort ahead of the one the filter keeps and reads a
// one-row page, so only a SQL predicate puts the kept row on it.

const (
	mappedSeedRows = 5
	mappedPageSize = 1
	hiddenDisplay  = "hide"
	keptDisplay    = "keep"
)

// keptIndex is the seed row every case keeps: the one that sorts last.
const keptIndex = mappedSeedRows - 1

func displayFor(i int) string {
	if i == keptIndex {
		return keptDisplay
	}
	return hiddenDisplay
}

func TestMappedPushdown_Collections(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	tenantID, _ := mkTenant(t, ctx, pool, "shared")
	repo := adapters.NewCollectionRepo(sqlc.New(pool), pool)

	backend := "pd-mc-" + uuid.New().String()[:8]
	mustExec(t, ctx, pool, `INSERT INTO storage_backends (name, kind) VALUES ($1, 's3-compatible')`, backend)
	const hiddenBucket, keptBucket = "bk-a", "bk-b"
	buckets := map[string]uuid.UUID{hiddenBucket: uuid.New(), keptBucket: uuid.New()}
	for name, id := range buckets {
		mustExec(t, ctx, pool,
			`INSERT INTO buckets (id, backend_id, name, owner_tenant_id)
			 SELECT $1, sb.id, $2, $3 FROM storage_backends sb WHERE sb.name = $4`,
			id, name, tenantID, backend)
	}
	prefix := "pd" + uuid.New().String()[:8]
	for i := range mappedSeedRows {
		bucket := hiddenBucket
		if i == keptIndex {
			bucket = keptBucket
		}
		mustExec(t, ctx, pool,
			`INSERT INTO collections (id, tenant_id, name, display_name, bucket_id) VALUES ($1, $2, $3, $4, $5)`,
			uuid.New(), tenantID, fmt.Sprintf("%s-%02d", prefix, i), displayFor(i), buckets[bucket])
	}
	kept := fmt.Sprintf("%s-%02d", prefix, keptIndex)
	keptPair := backend + "/" + keptBucket
	hiddenPair := backend + "/" + hiddenBucket

	for _, filter := range []string{
		// The CEL value is the pair, so an equality on it must match the pair.
		fmt.Sprintf(`storage_backend == %q`, keptPair),
		fmt.Sprintf(`storage_backend in [%q, "elsewhere/none"]`, keptPair),
		fmt.Sprintf(`storage_backend != %q`, hiddenPair),
		fmt.Sprintf(`!storage_backend.endsWith(%q)`, "/"+hiddenBucket),
		fmt.Sprintf(`!search.contains(%q)`, hiddenDisplay),
	} {
		t.Run(filter, func(t *testing.T) {
			got, _, err := repo.List(ctx, objectkey.ListCollectionsArgs{TenantID: tenantID, PageSize: mappedPageSize, Filter: filter})
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			if len(got) != 1 || got[0].Collection != kept {
				t.Fatalf("first page %v, want just %s", collectionNames(got), kept)
			}
		})
	}
}

func collectionNames(cs []objectkey.Collection) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Collection)
	}
	return out
}

func TestMappedPushdown_Buckets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	owner, _ := mkTenant(t, ctx, pool, "shared")
	repo := adapters.NewBucketRepoV2(sqlc.New(pool), pool)

	// Backends named so the hidden one sorts first: rows run in (backend, name).
	tag := uuid.New().String()[:8]
	hiddenBackend, keptBackend := "pd-mb-a-"+tag, "pd-mb-b-"+tag
	prefix := "pd" + tag
	for _, be := range []string{hiddenBackend, keptBackend} {
		mustExec(t, ctx, pool, `INSERT INTO storage_backends (name, kind) VALUES ($1, 's3-compatible')`, be)
	}
	for i := range mappedSeedRows {
		backend := hiddenBackend
		if i == keptIndex {
			backend = keptBackend
		}
		mustExec(t, ctx, pool,
			`INSERT INTO buckets (backend_id, name, display_name, owner_tenant_id)
			 SELECT id, $2, $3, $4 FROM storage_backends WHERE name = $1`,
			backend, fmt.Sprintf("%s-%02d", prefix, i), displayFor(i), owner)
	}
	kept := fmt.Sprintf("%s-%02d", prefix, keptIndex)

	for _, rest := range []string{
		fmt.Sprintf(`backend_id in [%q, "elsewhere"]`, keptBackend),
		fmt.Sprintf(`backend_id != %q`, hiddenBackend),
		fmt.Sprintf(`!backend_id.startsWith(%q)`, "pd-mb-a-"),
		fmt.Sprintf(`!search.contains(%q)`, hiddenDisplay),
	} {
		filter := fmt.Sprintf(`bucket_id.startsWith(%q) && %s`, prefix, rest)
		t.Run(rest, func(t *testing.T) {
			got, _, err := repo.List(ctx, admindomain.ListBucketsArgs{PageSize: mappedPageSize, Filter: filter})
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			if len(got) != 1 || got[0].BucketName != kept {
				t.Fatalf("first page %d rows, want just %s", len(got), kept)
			}
		})
	}
}

func TestMappedPushdown_Tenants(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	repo := adapters.NewTenantRepo(sqlc.New(pool), pool)

	// Rows run in id order: the kept tenant takes the largest id.
	ids := make([]uuid.UUID, mappedSeedRows)
	for i := range ids {
		ids[i] = uuid.New()
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	prefix := "pd" + uuid.New().String()[:8]
	for i, id := range ids {
		layout := tenanth.StorageLayoutShared
		if i == keptIndex {
			layout = tenanth.StorageLayoutDedicated
		}
		slug := fmt.Sprintf("%s-%02d", prefix, i)
		// A live tenant's display name is unique, so each carries its slug.
		mustExec(t, ctx, pool,
			`INSERT INTO tenants (id, slug, display_name, storage_layout) VALUES ($1, $2, $3, $4)`,
			id, slug, displayFor(i)+" "+slug, layout)
	}
	kept := fmt.Sprintf("%s-%02d", prefix, keptIndex)

	for _, rest := range []string{
		fmt.Sprintf(`storage_layout != %q`, tenanth.StorageLayoutShared),
		fmt.Sprintf(`!(storage_layout in [%q])`, tenanth.StorageLayoutShared),
		fmt.Sprintf(`!search.contains(%q)`, hiddenDisplay),
	} {
		filter := fmt.Sprintf(`slug.startsWith(%q) && %s`, prefix, rest)
		t.Run(rest, func(t *testing.T) {
			got, _, err := repo.List(ctx, tenanth.ListTenantsArgs{PageSize: mappedPageSize, Filter: filter})
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			if len(got) != 1 || got[0].Slug != kept {
				t.Fatalf("first page %d rows, want just %s", len(got), kept)
			}
		})
	}
}

func TestMappedPushdown_BackendSearch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	repo := adapters.NewBackendRepoV2(sqlc.New(pool), pool)

	prefix := "pd-ms-" + uuid.New().String()[:8]
	for i := range mappedSeedRows {
		mustExec(t, ctx, pool,
			`INSERT INTO storage_backends (name, kind, display_name) VALUES ($1, 's3-compatible', $2)`,
			fmt.Sprintf("%s-%02d", prefix, i), displayFor(i))
	}
	kept := fmt.Sprintf("%s-%02d", prefix, keptIndex)

	filter := fmt.Sprintf(`backend_id.startsWith(%q) && !search.contains(%q)`, prefix, hiddenDisplay)
	got, _, err := repo.List(ctx, mappedPageSize, "", filter)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 1 || got[0].BackendID != kept {
		t.Fatalf("first page %v, want just %s", names(got), kept)
	}
}
