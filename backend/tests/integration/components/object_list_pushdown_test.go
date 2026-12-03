//go:build integration

package components

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/keyset"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// What the object walker never pushed — exclusions, endsWith, a set of keys,
// size(), the literals a `matches` demands, external_ref, a created_at range,
// size_bytes, committed_at and updated_at — reaches search_object_ids (149).
// Hidden rows sort ahead of the kept one and the page holds one row, so only a
// SQL predicate puts the kept row on it: the CEL pass alone would return an
// empty first page.
const (
	pushdownHiddenRows = 4
	pushdownPageSize   = 1
	// The kept key carries LIKE's metacharacters, so a pattern that took them
	// as wildcards, or an exclusion of a hidden key that did, shows up.
	pushdownKeptKey   = "z/kept_1%.bin"
	pushdownKeptRef   = "ext-kept"
	pushdownKeptCType = "application/octet-stream"
	// Hidden rows are empty; the kept one is this size.
	pushdownKeptSize = 4096
)

func TestListObjects_PushesTheSharedWalkersPredicates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	tenant, _ := mkTenant(t, ctx, admin, "shared")
	seedBucketRow(t, ctx, admin)
	seedCollectionFor(t, ctx, admin, tenant, "docs")
	// Hidden rows: keys a/0.txt … sort before z/, text/plain, no external
	// ref, empty, created, committed and updated a day before the kept row;
	// the first never committed.
	mustExec(t, ctx, admin, `
		INSERT INTO objects (tenant_id, collection_id, path, state, content_type, external_ref, created_at,
		                     size_bytes, committed_at, updated_at, placement_bucket_id, storage_key)
		SELECT $1, c.id, 'a/' || g || '.txt', 'AVAILABLE', 'text/plain', NULL, now() - interval '1 day',
		       0, CASE WHEN g > 1 THEN now() - interval '1 day' END, now() - interval '1 day',
		       c.bucket_id, `+objectrow.EarlierKey("$1", "c.name", "'a/' || g || '.txt'")+`
		  FROM generate_series(1, $2::int) g
		  JOIN collections c ON c.tenant_id = $1 AND c.name = 'docs'`, tenant, pushdownHiddenRows)
	mustExec(t, ctx, admin, `
		INSERT INTO objects (tenant_id, collection_id, path, state, created_at, content_type,
		                     committed_at, external_ref, updated_at, size_bytes, placement_bucket_id, storage_key)
		SELECT $1, c.id, $2, 'AVAILABLE', t.at, $3, t.at, $4, t.at, $5,
		       c.bucket_id, `+objectrow.EarlierKey("$1", "c.name", "$2")+`
		  FROM collections c, (SELECT now() AS at) t
		 WHERE c.tenant_id = $1 AND c.name = 'docs'`,
		tenant, pushdownKeptKey, pushdownKeptCType, pushdownKeptRef, pushdownKeptSize)
	anHourAgo := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)

	pool := rlsPool(t, ctx, admin)
	repo := adapters.NewObjectRepo(sqlc.New(pool), pool)
	asTenant := auth.WithPrincipal(ctx, &auth.Principal{TenantID: tenant})
	ev := cel.NewEvaluator()

	for _, filter := range []string{
		`!key.endsWith(".txt")`,
		`key.endsWith("1%.bin")`,
		`key != "a/1.txt" && key != "a/2.txt" && key != "a/3.txt" && key != "a/4.txt"`,
		fmt.Sprintf(`key in [%q, "nowhere"]`, pushdownKeptKey),
		fmt.Sprintf(`key == %q || key == "nowhere"`, pushdownKeptKey),
		`key.startsWith("z/kept_")`,
		`size(key) > 7`,
		`key.matches("kept_1%")`,
		`key.matches("^z/.*\\.bin$")`,
		`content_type != "text/plain"`,
		`content_type.endsWith("/octet-stream")`,
		`!content_type.startsWith("text/")`,
		`external_ref != ""`,
		fmt.Sprintf(`external_ref == %q`, pushdownKeptRef),
		`external_ref.startsWith("ext-")`,
		fmt.Sprintf(`created_at > timestamp(%q)`, anHourAgo),
		fmt.Sprintf(`size_bytes >= %d`, pushdownKeptSize),
		`size_bytes > 0 && size_bytes < 1000000`,
		fmt.Sprintf(`committed_at > timestamp(%q)`, anHourAgo),
		fmt.Sprintf(`!(committed_at < timestamp(%q))`, anHourAgo),
		fmt.Sprintf(`updated_at >= timestamp(%q)`, anHourAgo),
		`state in ["AVAILABLE", "PENDING"] && !key.startsWith("a/")`,
	} {
		t.Run(filter, func(t *testing.T) {
			prog, err := ev.Compile(cel.ObjectSchema, filter)
			if err != nil {
				t.Fatal(err)
			}
			objs, _, err := repo.ListObjects(asTenant, objecth.ListObjectsArgs{
				TenantID: tenant, Collection: "docs", PageSize: pushdownPageSize, CompiledCEL: prog, Filter: filter,
				Order: keyset.Order{Field: objecth.OrderByKey},
			})
			if err != nil {
				t.Fatalf("ListObjects: %v", err)
			}
			if len(objs) != 1 || objs[0].Key != pushdownKeptKey {
				keys := make([]string, 0, len(objs))
				for _, o := range objs {
					keys = append(keys, o.Key)
				}
				t.Fatalf("first page %v, want just %s", keys, pushdownKeptKey)
			}
		})
	}
}
