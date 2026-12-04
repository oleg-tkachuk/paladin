package cel

import (
	"math"
	"slices"
	"testing"
	"time"
)

// intBounds is what a pushdown holds for size_bytes, with absent marked.
type intBounds struct {
	gte, lte       int64
	hasGTE, hasLTE bool
}

func boundsOf(pd Pushdown, field string) intBounds {
	var b intBounds
	b.gte, b.hasGTE = pd.IntGTE[field]
	b.lte, b.hasLTE = pd.IntLTE[field]
	return b
}

func TestIntBoundsReadComparisonsOverIntFields(t *testing.T) {
	none := intBounds{}
	for expr, want := range map[string]intBounds{
		`size_bytes >= 10`:    {gte: 10, hasGTE: true},
		`size_bytes > 10`:     {gte: 11, hasGTE: true},
		`size_bytes <= 10`:    {lte: 10, hasLTE: true},
		`size_bytes < 10`:     {lte: 9, hasLTE: true},
		`10 <= size_bytes`:    {gte: 10, hasGTE: true},
		`10 > size_bytes`:     {lte: 9, hasLTE: true},
		`10 < size_bytes`:     {gte: 11, hasGTE: true},
		`size_bytes == 5`:     {gte: 5, lte: 5, hasGTE: true, hasLTE: true},
		`5 == size_bytes`:     {gte: 5, lte: 5, hasGTE: true, hasLTE: true},
		`size_bytes >= -1`:    {gte: -1, hasGTE: true},
		`size_bytes > -1`:     {gte: 0, hasGTE: true},
		`!(size_bytes >= 10)`: {lte: 9, hasLTE: true},
		`!(size_bytes > 10)`:  {lte: 10, hasLTE: true},
		`!(size_bytes < 10)`:  {gte: 10, hasGTE: true},
		`!(size_bytes <= 10)`: {gte: 11, hasGTE: true},
		`!(size_bytes != 5)`:  {gte: 5, lte: 5, hasGTE: true, hasLTE: true},
		// At the type's edge a strict bound stays where it is.
		`size_bytes > 9223372036854775807`: {gte: math.MaxInt64, hasGTE: true},
		// The first bound on a side wins, as for timestamps.
		`size_bytes >= 10 && size_bytes >= 20`: {gte: 10, hasGTE: true},
		`size_bytes >= 10 && size_bytes <= 20`: {gte: 10, lte: 20, hasGTE: true, hasLTE: true},
		// Constant arithmetic is folded before the walk.
		`size_bytes > 10 * 1024`: {gte: 10241, hasGTE: true},
		// No range: an inequality, another numeric type.
		`size_bytes != 5`:               none,
		`!(size_bytes == 5)`:            none,
		`size_bytes > 5u`:               none,
		`size_bytes > 1.5`:              none,
		`size_bytes >= 1 || key == "a"`: none,
	} {
		pd, err := ExtractPushdown(ObjectSchema, expr)
		if err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
		if got := boundsOf(pd, "size_bytes"); got != want {
			t.Errorf("%s: %+v, want %+v", expr, got, want)
		}
	}
}

// An int literal against a field of another type is not an int bound.
func TestIntBoundsNeedAnIntField(t *testing.T) {
	for _, expr := range []string{`key >= 5`, `created_at > 5`, `state == 1`} {
		pd, err := ExtractPushdown(ObjectSchema, expr)
		if err != nil {
			continue
		}
		if len(pd.IntGTE) != 0 || len(pd.IntLTE) != 0 {
			t.Errorf("%s pushed %v / %v", expr, pd.IntGTE, pd.IntLTE)
		}
	}
}

func TestIntHint(t *testing.T) {
	pd, err := ExtractPushdown(ObjectSchema, `size_bytes >= 3 && size_bytes <= 7`)
	if err != nil {
		t.Fatal(err)
	}
	gte, lte := pd.IntHint("size_bytes")
	if gte == nil || *gte != 3 || lte == nil || *lte != 7 {
		t.Errorf("IntHint = %v, %v", gte, lte)
	}
	if gte, lte := pd.IntHint("key"); gte != nil || lte != nil {
		t.Errorf("IntHint(key) = %v, %v, want nil", gte, lte)
	}
}

// fetchesObject is the SQL search_object_ids runs for size_bytes and
// committed_at, modelled: a NULL committed_at fails any bound on it.
func fetchesObject(b Pushdown, row ObjectRow) bool {
	gte, lte := b.IntHint("size_bytes")
	if (gte != nil && row.SizeBytes < *gte) || (lte != nil && row.SizeBytes > *lte) {
		return false
	}
	tgte, tlte := b.TimeHint("committed_at")
	if tgte == nil && tlte == nil {
		return true
	}
	if row.CommittedAt == nil {
		return false
	}
	return (tgte == nil || !row.CommittedAt.Before(*tgte)) && (tlte == nil || !row.CommittedAt.After(*tlte))
}

// TestIntAndCommittedBoundsNeverExcludeARowTheFilterAccepts: whatever a
// filter on size_bytes or committed_at pushes, no object it accepts is left
// out — PENDING rows with no committed_at and sizes at the type's edges
// included.
func TestIntAndCommittedBoundsNeverExcludeARowTheFilterAccepts(t *testing.T) {
	ev := NewEvaluator()
	created := mustTime(t, "2026-03-01T00:00:00Z")
	committed := []*time.Time{nil}
	for _, s := range []string{"2026-03-01T11:59:59Z", "2026-03-01T12:00:00Z", "2026-03-01T12:00:01Z"} {
		ts := mustTime(t, s)
		committed = append(committed, &ts)
	}
	var rows []ObjectRow
	for _, size := range []int64{0, 9, 10, 11, math.MaxInt64} {
		for _, c := range committed {
			rows = append(rows, ObjectRow{Key: "k", State: "AVAILABLE", SizeBytes: size, CreatedAt: created, CommittedAt: c})
		}
	}
	for _, expr := range []string{
		`size_bytes > 10`, `size_bytes >= 10`, `size_bytes < 10`, `size_bytes <= 10`,
		`size_bytes == 10`, `size_bytes != 10`, `!(size_bytes > 10)`, `!(size_bytes == 10)`,
		`size_bytes > 9223372036854775806`, `size_bytes < 10 || size_bytes > 10`,
		`committed_at > timestamp("2026-03-01T12:00:00Z")`,
		`committed_at <= timestamp("2026-03-01T12:00:00Z")`,
		`!(committed_at >= timestamp("2026-03-01T12:00:00Z"))`,
		`committed_at < timestamp("2026-03-01T12:00:00Z") || size_bytes == 0`,
		`size_bytes >= 10 && committed_at >= timestamp("2026-03-01T12:00:00Z")`,
	} {
		t.Run(expr, func(t *testing.T) {
			branches, err := ExtractPushdownBranches(ObjectSchema, expr)
			if err != nil {
				t.Fatal(err)
			}
			prog, err := ev.Compile(ObjectSchema, expr)
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				// A missing committed_at is a non-match, as every caller
				// treats an evaluation error.
				accepted, err := Match(prog, ObjectVars(row))
				if err != nil || !accepted {
					continue
				}
				if !slices.ContainsFunc(branches, func(b Pushdown) bool { return fetchesObject(b, row) }) {
					t.Errorf("size %d committed %v is accepted but not fetched: %+v", row.SizeBytes, row.CommittedAt, branches)
				}
			}
		})
	}
}
