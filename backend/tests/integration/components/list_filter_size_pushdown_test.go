//go:build integration

package components

import (
	"context"
	"fmt"
	"testing"
	"unicode/utf8"
	"uuid"

	objectkey "github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/collectionh"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// A bound on size() reaches the table as runs of LIKE's `_`, which count
// characters as CEL does. The kept row's display name is three two-byte
// characters, shorter than the hidden rows' four ASCII ones in characters and
// longer in bytes, so a query counting bytes would drop it from a one-row page
// instead of putting it there.
const (
	sizeHiddenDisplay = "abcd"
	sizeKeptDisplay   = "ééé"
)

func TestSizePushdown_CountsCharactersNotBytes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	tenantID, _ := mkTenant(t, ctx, pool, "shared")
	repo := adapters.NewCollectionRepo(sqlc.New(pool), pool)

	backend := "pd-sz-" + uuid.New().String()[:8]
	mustExec(t, ctx, pool, `INSERT INTO storage_backends (name, kind) VALUES ($1, 's3-compatible')`, backend)
	bucketID := uuid.New()
	mustExec(t, ctx, pool,
		`INSERT INTO buckets (id, backend_id, name, owner_tenant_id)
		 SELECT $1, sb.id, 'bk', $2 FROM storage_backends sb WHERE sb.name = $3`,
		bucketID, tenantID, backend)
	prefix := "pd" + uuid.New().String()[:8]
	for i := range mappedSeedRows {
		display := sizeHiddenDisplay
		if i == keptIndex {
			display = sizeKeptDisplay
		}
		mustExec(t, ctx, pool,
			`INSERT INTO collections (id, tenant_id, name, display_name, bucket_id) VALUES ($1, $2, $3, $4, $5)`,
			uuid.New(), tenantID, fmt.Sprintf("%s-%02d", prefix, i), display, bucketID)
	}
	kept := fmt.Sprintf("%s-%02d", prefix, keptIndex)
	keptLen := utf8.RuneCountInString(sizeKeptDisplay)
	// search is the name and the display name, lower-cased, one per line.
	keptSearchLen := utf8.RuneCountInString(kept) + 1 + keptLen

	for _, filter := range []string{
		fmt.Sprintf(`size(display_name) == %d`, keptLen),
		fmt.Sprintf(`size(display_name) <= %d`, keptLen),
		fmt.Sprintf(`!(display_name.size() > %d)`, keptLen),
		fmt.Sprintf(`size(display_name) != %d`, len(sizeHiddenDisplay)),
		fmt.Sprintf(`size(search) <= %d`, keptSearchLen),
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
