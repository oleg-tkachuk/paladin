package adapters

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/batchh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
)

func TestWithin(t *testing.T) {
	for _, tc := range []struct {
		name    string
		a, b    []string
		want    []string
		wantNil bool
	}{
		{name: "both any", wantNil: true},
		{name: "a any", b: []string{"x"}, want: []string{"x"}},
		{name: "b any", a: []string{"x"}, want: []string{"x"}},
		{name: "overlap", a: []string{"x", "y"}, b: []string{"y", "z"}, want: []string{"y"}},
		{name: "disjoint matches nothing", a: []string{"x"}, b: []string{"z"}, want: []string{}},
	} {
		got := within(tc.a, tc.b)
		if tc.wantNil != (got == nil) || !slices.Equal(got, tc.want) {
			t.Errorf("%s: within(%v, %v) = %#v, want %#v", tc.name, tc.a, tc.b, got, tc.want)
		}
	}
}

// The facets, the typed state and the filter's hints all narrow the same
// columns; each is a constraint, so the query gets what all of them allow.
func TestPredicatesOfNarrowsByEveryConstraint(t *testing.T) {
	failed, running := operationh.StateFailed, operationh.StateRunning
	p := predicatesOf(operationh.ListArgs{
		Filter: fmt.Sprintf(`type in [%q, %q] && state in [%q, %q]`, batchh.OpBatchDelete, batchh.OpBatchCopy, failed, running),
		State:  &failed,
		Facets: operationh.Facets{States: []operationh.State{failed, running}, Types: []string{batchh.OpBatchCopy, batchh.OpBatchUpdateTags}},
	})
	if !slices.Equal(p.stateIn, []string{string(failed)}) {
		t.Errorf("stateIn = %v, want only %s", p.stateIn, failed)
	}
	if !slices.Equal(p.typeIn, []string{batchh.OpBatchCopy}) {
		t.Errorf("typeIn = %v, want only %s", p.typeIn, batchh.OpBatchCopy)
	}
	if p := predicatesOf(operationh.ListArgs{}); p.stateIn != nil || p.typeIn != nil {
		t.Errorf("no constraint narrowed state %v, type %v", p.stateIn, p.typeIn)
	}
}

// The filter's failed_count and updated_at bounds reach the predicates on
// their own sides; created_at is not read from updated_at's range.
func TestPredicatesOfBoundsFailedCountAndUpdatedAt(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := predicatesOf(operationh.ListArgs{Filter: fmt.Sprintf(
		`failed_count >= 2 && failed_count < 10 && updated_at <= timestamp(%q)`, at.Format(time.RFC3339))})
	if p.failedCountGTE == nil || *p.failedCountGTE != 2 {
		t.Errorf("failedCountGTE = %v, want 2", p.failedCountGTE)
	}
	if p.failedCountLTE == nil || *p.failedCountLTE != 9 {
		t.Errorf("failedCountLTE = %v, want 9", p.failedCountLTE)
	}
	if p.updatedGTE.Valid || !p.updatedLTE.Valid || !p.updatedLTE.Time.Equal(at) {
		t.Errorf("updated = (%+v, %+v), want only an upper bound at %v", p.updatedGTE, p.updatedLTE, at)
	}
	if p.createdGTE.Valid || p.createdLTE.Valid {
		t.Errorf("created = (%+v, %+v), want unbounded", p.createdGTE, p.createdLTE)
	}
}
