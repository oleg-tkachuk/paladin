//go:build integration

package components

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/tenanth"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// updated_at is pushed into ListTenants. Three pairs in id order — updated
// in between, earliest, latest — so a two-row page read without the bound
// starts with the middle pair whichever side the bound is on.
func TestPushdown_TenantsUpdatedAt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	repo := adapters.NewTenantRepo(sqlc.New(pool), pool)

	const pageSize = 2
	prefix := "pdu" + uuid.New().String()[:8]
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t1, t2 := t0.Add(time.Hour), t0.Add(2*time.Hour)
	n := 0
	pair := func(at time.Time) []uuid.UUID {
		var ids []uuid.UUID
		for range pageSize {
			id := uuid.NewV7()
			mustExec(t, ctx, pool,
				`INSERT INTO tenants (id, slug, display_name, storage_layout, created_at, updated_at)
				 VALUES ($1, $2, $2, 'shared', $3, $3)`, id, fmt.Sprintf("%s-%02d", prefix, n), at)
			n++
			ids = append(ids, id)
		}
		return ids
	}
	_, earliest, latest := pair(t1), pair(t0), pair(t2)
	ts := func(at time.Time) string { return fmt.Sprintf("timestamp(%q)", at.Format(time.RFC3339)) }

	for _, tc := range []struct {
		bound string
		want  []uuid.UUID
	}{
		{`updated_at >= ` + ts(t2), latest},
		{`updated_at <= ` + ts(t0), earliest},
		{`updated_at > ` + ts(t1) + ` + duration("1s")`, latest},
	} {
		t.Run(tc.bound, func(t *testing.T) {
			got, _, err := repo.List(ctx, tenanth.ListTenantsArgs{
				PageSize: pageSize, Filter: fmt.Sprintf(`slug.startsWith(%q) && %s`, prefix, tc.bound),
			})
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			var ids []uuid.UUID
			for _, tn := range got {
				ids = append(ids, tn.TenantID)
			}
			if !slices.Equal(ids, tc.want) {
				t.Fatalf("got %v, want %v — the bound was not pushed", ids, tc.want)
			}
		})
	}
}
