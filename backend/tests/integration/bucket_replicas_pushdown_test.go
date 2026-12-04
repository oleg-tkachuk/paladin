//go:build integration

package integration

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
)

// The listing's filter bounds attempts, updated_at and next_attempt_at in
// SQL. Three pairs in key order — a: one attempt, earliest; b: five, latest;
// c: three, in between — so a two-row page read without a bound starts with
// pair a, which no case below accepts.
func TestListFailedReplicas_PushesIntAndTimeBounds(t *testing.T) {
	f := newReplicaFixture(t)
	base := time.Now().Add(replicaBackoff).Truncate(time.Second).UTC()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	seed := func(key string, attempts int, at time.Time, next time.Time) {
		t.Helper()
		if _, err := f.h.PoolMigrate.Exec(context.Background(), `INSERT INTO object_replicas
			(source_bucket_id, tenant_id, collection_name, path, object_id, attempts, last_error, next_attempt_at, updated_at)
			VALUES ($1, $2, 'docs', $3, $4, $5, 'SlowDown', $6, $7)`,
			f.bucketID, f.tenantA, key, uuid.New(), attempts, next, at); err != nil {
			t.Fatalf("seed %s: %v", key, err)
		}
	}
	for _, k := range []string{"a1", "a2"} {
		seed(k, 1, t0, base)
	}
	for _, k := range []string{"b1", "b2"} {
		seed(k, 5, t0.Add(2*time.Hour), base.Add(2*time.Hour))
	}
	for _, k := range []string{"c1", "c2"} {
		seed(k, 3, t0.Add(time.Hour), base.Add(time.Hour))
	}
	ts := func(at time.Time) string { return fmt.Sprintf("timestamp(%q)", at.Format(time.RFC3339)) }
	mid := t0.Add(time.Hour)

	cross := auth.WithCrossTenantRead(context.Background())
	for _, tc := range []struct {
		filter string
		want   []string
	}{
		{`attempts >= 5`, []string{"b1", "b2"}},
		{`attempts > 2 * 2`, []string{"b1", "b2"}},
		{`attempts == 3`, []string{"c1", "c2"}},
		{`attempts >= 2 && attempts <= 4`, []string{"c1", "c2"}},
		{`updated_at >= ` + ts(mid) + ` && updated_at <= ` + ts(mid), []string{"c1", "c2"}},
		{`updated_at >= ` + ts(t0.Add(2*time.Hour)), []string{"b1", "b2"}},
		{`next_attempt_at >= ` + ts(base.Add(90*time.Minute)), []string{"b1", "b2"}},
		{`next_attempt_at >= ` + ts(base.Add(time.Minute)) + ` && next_attempt_at <= ` + ts(base.Add(time.Hour)),
			[]string{"c1", "c2"}},
	} {
		t.Run(tc.filter, func(t *testing.T) {
			page, _ := f.list(t, cross, admindomain.ListFailedReplicasArgs{
				TenantID: &f.tenantA, PageSize: 2, Filter: tc.filter,
			})
			if got := keysOf(page); !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v — the bound was not pushed", got, tc.want)
			}
		})
	}
}
