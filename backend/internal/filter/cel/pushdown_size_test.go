package cel

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// sizeRowValues are slugs of every length the size filters below compare
// against, with multi-byte characters so a byte count and a character count
// disagree, and LIKE metacharacters so a pattern that took them literally
// would be caught.
var sizeRowValues = []string{
	"", "a", "é", "ab", "_%", "éé", "abc", "ééé", "a\\c", "abcd", "✓✓✓✓", "abcde",
}

// TestSizePushdownFetchesExactlyTheRowsTheFilterAccepts pins both halves of
// the contract for a size bound: no row the filter accepts is left out (the
// invariant every pushdown holds), and — since a length is exactly what a run
// of `_` matches — no row it rejects is fetched either.
func TestSizePushdownFetchesExactlyTheRowsTheFilterAccepts(t *testing.T) {
	exact := []string{
		`size(slug) == 3`,
		`size(slug) != 2`,
		`size(slug) >= 2`,
		`size(slug) > 2`,
		`size(slug) <= 3`,
		`size(slug) < 3`,
		`slug.size() == 1`,
		`3 == size(slug)`,
		`2 < size(slug)`,
		`3 >= size(slug)`,
		`!(size(slug) >= 3)`,
		`!(size(slug) == 0)`,
		`!(2 > size(slug))`,
		`size(slug) >= 2 && size(slug) <= 3`,
		`size(slug) == 0`,
		`size(slug) >= 0`,
		`size(slug) <= -1`,
		`size(slug) < 0`,
		`size(slug) != -1`,
		`!(size(slug) != 4)`,
	}
	assertSizePushdown(t, exact, true)
}

// A disjunction or a bound past the caps still holds the invariant: it may
// fetch more than the filter keeps, never less.
func TestSizePushdownNeverExcludesARowTheFilterAccepts(t *testing.T) {
	wider := []string{
		`size(slug) == 1 || size(slug) == 4`,
		`!(size(slug) >= 2 && size(slug) <= 3)`,
		`size(slug) == 2 || slug == "abcde"`,
		`size(slug) >= 1000`,
		`size(slug) <= 9223372036854775807`,
		`size(slug) > 9223372036854775807`,
		`size(slug) < -9223372036854775808`,
	}
	assertSizePushdown(t, wider, false)
}

func assertSizePushdown(t *testing.T, filters []string, exact bool) {
	t.Helper()
	ev := NewEvaluator()
	at := mustTime(t, "2026-03-01T12:00:00Z")
	for _, expr := range filters {
		t.Run(expr, func(t *testing.T) {
			branches, err := ExtractPushdownBranches(TenantSchema, expr)
			if err != nil {
				t.Fatal(err)
			}
			for _, slug := range sizeRowValues {
				page := []map[string]any{{
					"tenant_id": "t", "slug": slug, "display_name": "d",
					"storage_layout": "shared", "labels": map[string]string{},
					"created_at": at, "updated_at": at,
				}}
				kept, err := FilterPage(ev, TenantSchema, expr, page,
					func(m map[string]any) map[string]any { return m })
				if err != nil {
					t.Fatal(err)
				}
				accepted := len(kept) == 1
				fetched := slices.ContainsFunc(branches, func(b Pushdown) bool {
					return fetches(b, slug, "d", at)
				})
				if accepted && !fetched {
					t.Errorf("slug %q is accepted but not fetched: %+v", slug, branches)
				}
				if exact && fetched && !accepted {
					t.Errorf("slug %q is rejected but still fetched: %+v", slug, branches)
				}
			}
		})
	}
}

func TestSizePushdownPushesNothingItCannotExpress(t *testing.T) {
	for _, expr := range []string{
		// A map's size is its entry count, which no LIKE pattern answers.
		`size(labels) > 1`,
		// Only an int compares with a length the way a run of `_` does.
		`size(slug) > 2.5`,
		`size(slug) > 2u`,
		// Past the caps a bound would put an unbounded pattern, or an
		// unbounded number of them, into the query.
		`size(slug) >= 1000`,
		`size(slug) <= 9223372036854775807`,
		`size(slug) > 9223372036854775807`,
		// Not a bound on one field's size.
		`size(slug) == size(display_name)`,
		`size(slug, display_name) == 1`,
		`slug.size(1) == 1`,
	} {
		t.Run(expr, func(t *testing.T) {
			pd, err := ExtractPushdown(TenantSchema, expr)
			if err != nil {
				t.Fatal(err)
			}
			if !pd.empty() {
				t.Fatalf("pushed %+v, want nothing", pd)
			}
		})
	}
}

// The patterns a size bound becomes are pinned, so a change to them is one a
// reviewer sees rather than one only the invariant above notices.
func TestSizePushdownPatterns(t *testing.T) {
	for expr, want := range map[string][]string{
		`size(slug) <= 2`: {"___%"},
		`size(slug) >= 2`: {"", "_"},
		`size(slug) == 1`: {"", "__%"},
		`size(slug) != 0`: {""},
		`size(slug) < 0`:  {"%"},
		`size(slug) >= 0`: nil,
	} {
		t.Run(expr, func(t *testing.T) {
			pd, err := ExtractPushdown(TenantSchema, expr)
			if err != nil {
				t.Fatal(err)
			}
			got := pd.ExcludeHint("slug")
			if !slices.Equal(got, want) {
				t.Fatalf("exclusions %q, want %q", got, want)
			}
		})
	}
	floor := `size(slug) >= ` + strconv.Itoa(maxSizeFloorPatterns)
	pd, err := ExtractPushdown(TenantSchema, floor)
	if err != nil {
		t.Fatal(err)
	}
	if got := pd.ExcludeHint("slug"); len(got) != maxSizeFloorPatterns || got[len(got)-1] != strings.Repeat("_", maxSizeFloorPatterns-1) {
		t.Fatalf("%s: exclusions %q, want one per length below the cap", floor, got)
	}
}
