//go:build integration

package components

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// failed_count and updated_at are pushed into ListOperations and its facet
// counts. Three pairs in id order — clean and oldest, five failed and newest,
// two failed and in between — so a two-row page read without a bound, in
// either direction, starts with the wrong pair for every case below.
func TestPushdown_OperationsFailedCountAndUpdatedAt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	tenantID, _ := mkTenant(t, ctx, pool, "shared")
	repo := adapters.NewOperationRepo(sqlc.New(pool), pool)

	const pageSize = 2
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t1, t2 := t0.Add(time.Hour), t0.Add(2*time.Hour)
	pair := func(failed int64, at time.Time) []uuid.UUID {
		var ids []uuid.UUID
		for range pageSize {
			id := uuid.NewV7()
			mustExec(t, ctx, pool,
				`INSERT INTO operations (id, tenant_id, type, state, done_at, failed_count, updated_at)
				 VALUES ($1, $2, 'BatchDelete', 'SUCCEEDED', $3, $4, $3)`, id, tenantID, at, failed)
			ids = append(ids, id)
		}
		return ids
	}
	clean, many, two := pair(0, t0), pair(5, t2), pair(2, t1)
	ts := func(at time.Time) string { return fmt.Sprintf("timestamp(%q)", at.Format(time.RFC3339)) }

	for _, tc := range []struct {
		filter      string
		newestFirst bool
		want        []uuid.UUID
	}{
		{`failed_count >= 5`, false, many},
		{`failed_count > 2 * 2`, false, many},
		{`failed_count == 2`, false, two},
		{`failed_count >= 1 && failed_count <= 2`, false, two},
		{`failed_count <= 0`, true, clean},
		{`failed_count < 1`, true, clean},
		{`updated_at >= ` + ts(t2), false, many},
		// Strict timestamp bounds are widened to inclusive ones, so the
		// middle pair is bounded inclusively on both sides.
		{`updated_at >= ` + ts(t1) + ` && updated_at <= ` + ts(t1), false, two},
		{`updated_at <= ` + ts(t0), true, clean},
		{`updated_at < ` + ts(t0) + ` + duration("1s")`, true, clean},
	} {
		t.Run(tc.filter, func(t *testing.T) {
			got, _, err := repo.List(ctx, operationh.ListArgs{
				TenantID: tenantID, PageSize: pageSize, Filter: tc.filter, NewestFirst: tc.newestFirst,
			})
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			var ids []uuid.UUID
			for _, o := range got {
				ids = append(ids, o.OperationID)
			}
			slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
			if !slices.Equal(ids, tc.want) {
				t.Fatalf("got %v, want %v — the bound was not pushed", ids, tc.want)
			}
		})
	}

	// The facet counts read the same predicates: they count the bounded pair
	// alone, not the table.
	counts, err := repo.CountFacets(ctx, operationh.ListArgs{
		TenantID: tenantID, Filter: `failed_count >= 1 && failed_count <= 2 && updated_at <= ` + ts(t1),
	})
	if err != nil {
		t.Fatalf("count facets: %v", err)
	}
	var byState int64
	for _, c := range counts {
		if c.Facet == operationh.FacetState {
			byState += c.Count
		}
	}
	if byState != pageSize {
		t.Fatalf("state facet counted %d, want %d: %+v", byState, pageSize, counts)
	}
}
