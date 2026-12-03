package cel

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// describe renders a pushdown branch as its sorted predicates, so a table can
// state exactly what a filter pushes and nothing else.
func describe(p Pushdown) string {
	var parts []string
	for f, v := range p.In {
		parts = append(parts, fmt.Sprintf("%s in %s", f, strings.Join(v, ",")))
	}
	for f, v := range p.Exclude {
		parts = append(parts, fmt.Sprintf("%s !like %s", f, strings.Join(v, ",")))
	}
	for f, v := range p.BoolEq {
		parts = append(parts, fmt.Sprintf("%s == %t", f, v))
	}
	for f, v := range p.Prefix {
		parts = append(parts, fmt.Sprintf("%s prefix %s", f, v))
	}
	for f, v := range p.Contains {
		parts = append(parts, fmt.Sprintf("%s contains %s", f, v))
	}
	for f, v := range p.Suffix {
		parts = append(parts, fmt.Sprintf("%s suffix %s", f, v))
	}
	for f, v := range p.TimeGTE {
		parts = append(parts, fmt.Sprintf("%s >= %s", f, v.Format(time.RFC3339)))
	}
	for f, v := range p.TimeLTE {
		parts = append(parts, fmt.Sprintf("%s <= %s", f, v.Format(time.RFC3339)))
	}
	for f, v := range p.IntGTE {
		parts = append(parts, fmt.Sprintf("%s >= %d", f, v))
	}
	for f, v := range p.IntLTE {
		parts = append(parts, fmt.Sprintf("%s <= %d", f, v))
	}
	for f, entries := range p.MapEq {
		for _, k := range slices.Sorted(maps.Keys(entries)) {
			parts = append(parts, fmt.Sprintf("%s[%s] == %s", f, k, entries[k]))
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, " & ")
}

const negationInstant = "2026-03-01T12:00:00Z"

// A negation is pushed through `&&` and `||` by De Morgan's laws until it
// reaches a predicate, and a negated predicate is pushed as its complement
// where the query has one. One with no SQL complement — a negated prefix, a
// negated value set — pushes nothing, which is always correct.
func TestPushdownBranchesThroughNegation(t *testing.T) {
	for name, tc := range map[string]struct {
		schema *Schema
		expr   string
		want   []string
	}{
		"negated equality": {TenantSchema,
			`!(slug == "a")`, []string{"slug !like a"}},
		"negated inequality": {TenantSchema,
			`!(slug != "a")`, []string{"slug in a"}},
		"double negation": {TenantSchema,
			`!!(slug == "a")`, []string{"slug in a"}},
		"negated disjunction is a conjunction": {TenantSchema,
			`!(slug == "a" || display_name == "B")`, []string{"display_name !like B & slug !like a"}},
		"negated conjunction is a disjunction": {TenantSchema,
			`!(slug != "a" && display_name != "B")`, []string{"slug in a", "display_name in B"}},
		"negation beside a conjunct": {TenantSchema,
			`slug.startsWith("x") && !(display_name != "B" && slug != "y")`,
			[]string{"display_name in B & slug prefix x", "slug in y & slug prefix x"}},
		"negated lower bound is an upper bound": {TenantSchema,
			`!(created_at >= timestamp("` + negationInstant + `"))`, []string{"created_at <= " + negationInstant}},
		"negated strict upper bound is a lower bound": {TenantSchema,
			`!(created_at < timestamp("` + negationInstant + `"))`, []string{"created_at >= " + negationInstant}},
		"negated flipped bound": {TenantSchema,
			`!(timestamp("` + negationInstant + `") <= created_at)`, []string{"created_at <= " + negationInstant}},
		"negated bool equality": {StorageBackendSchema,
			`!(enabled == true)`, []string{"enabled == false"}},
		"bool inequality": {StorageBackendSchema,
			`enabled != true`, []string{"enabled == false"}},
		"negated bool inequality": {StorageBackendSchema,
			`!(read_only != false)`, []string{"read_only == false"}},
		"negated bare bool": {StorageBackendSchema,
			`!(enabled)`, []string{"enabled == false"}},
		"double negated bool": {StorageBackendSchema,
			`!!enabled`, []string{"enabled == true"}},
		"negated prefix excludes it": {TenantSchema,
			`!slug.startsWith("a")`, []string{"slug !like a%"}},
		"negated substring excludes it": {TenantSchema,
			`!slug.contains("a")`, []string{"slug !like %a%"}},
		"negated value set excludes each": {TenantSchema,
			`!(slug in ["a", "b"])`, []string{"slug !like a,b"}},
		"exclusions on one field accumulate": {TenantSchema,
			`slug != "a" && !slug.startsWith("b") && !(slug == "a")`, []string{"slug !like a,b%"}},
		"negated conjunction of exclusions fans out": {TenantSchema,
			`!(slug.startsWith("a") && display_name.endsWith("b"))`,
			[]string{"slug !like a%", "display_name !like %b"}},
		"an exclusion literal is escaped": {TenantSchema,
			`!slug.startsWith("5%_\\")`, []string{`slug !like 5\%\_\\%`}},
		"negated map entry pushes nothing": {TenantSchema,
			`!(labels["env"] == "prod")`, []string{""}},
		"negated conjunction with a silent arm": {TenantSchema,
			`!(slug != "a" && slug.matches("^z"))`, []string{""}},
		"negated conjunction with a size bound": {TenantSchema,
			`!(slug != "a" && size(slug) > 2)`, []string{"slug in a", "slug !like ___%"}},
		"ends with": {TenantSchema,
			`slug.endsWith("z")`, []string{"slug suffix z"}},
		"negated ends with excludes it": {TenantSchema,
			`!slug.endsWith("z")`, []string{"slug !like %z"}},
	} {
		t.Run(name, func(t *testing.T) {
			branches, err := ExtractPushdownBranches(tc.schema, tc.expr)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, 0, len(branches))
			for _, b := range branches {
				got = append(got, describe(b))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("branches %q, want %q", got, tc.want)
			}
		})
	}
}

// The single-query walk, which lists without fan-out use, pushes what a
// negation leaves as a conjunction and nothing of what it turns into a
// disjunction.
func TestExtractPushdownThroughNegation(t *testing.T) {
	for name, tc := range map[string]struct {
		expr string
		want string
	}{
		"negated disjunction": {`!(state == "FAILED" || error_message == "boom")`,
			"error_message !like boom & state !like FAILED"},
		"negated conjunction": {`!(state != "FAILED" && type != "x")`, ""},
		"double negation":     {`!!(state == "FAILED")`, "state in FAILED"},
		"negated bool":        {`!(done == false)`, "done == true"},
		"conjunct and negation": {`type.endsWith("move") && !(error_message == "")`,
			"error_message !like  & type suffix move"},
	} {
		t.Run(name, func(t *testing.T) {
			pd, err := ExtractPushdown(OperationSchema, tc.expr)
			if err != nil {
				t.Fatal(err)
			}
			if got := describe(pd); got != tc.want {
				t.Errorf("pushdown %q, want %q", got, tc.want)
			}
		})
	}
}

// A suffix is a LIKE pattern anchored at the end, and only one pattern reaches
// a column: a prefix and a suffix together would be "p%s", which rejects a
// value where the two overlap ("ab" starts with "ab" and ends with "b").
func TestStringHintSuffix(t *testing.T) {
	for name, tc := range map[string]struct {
		expr string
		want string
	}{
		"suffix":                      {`slug.endsWith("z")`, "%z"},
		"prefix wins over suffix":     {`slug.endsWith("b") && slug.startsWith("ab")`, "ab%"},
		"contains wins over suffix":   {`slug.endsWith("b") && slug.contains("q")`, "%q%"},
		"metacharacter is not pushed": {`slug.endsWith("5%")`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			pd, err := ExtractPushdown(TenantSchema, tc.expr)
			if err != nil {
				t.Fatal(err)
			}
			_, like := pd.StringHint("slug")
			got := ""
			if like != nil {
				got = *like
			}
			if got != tc.want {
				t.Errorf("like %q, want %q", got, tc.want)
			}
		})
	}
}

// Whatever a negation pushes, the union of the branches still fetches every
// row the filter accepts: over rows on, before and after the boundary instant,
// matching one field, the other, both and neither.
func TestNegatedPushdownNeverExcludesARowTheFilterAccepts(t *testing.T) {
	base := mustTime(t, negationInstant)
	instants := []time.Time{base.Add(-time.Hour), base, base.Add(time.Hour)}
	type row struct{ slug, display string }
	values := []row{{"a", "A"}, {"ab", "B"}, {"zb", "B"}, {"z", "Z"}, {"", ""},
		{"5%", "a_b"}, {"5x", "axb"}, {`a\b`, "A"}}
	filters := []string{
		`!(slug == "a")`,
		`!(slug != "a")`,
		`!!(slug == "ab")`,
		`!(slug == "a" || display_name == "B")`,
		`!(slug != "a" && display_name != "B")`,
		`slug.startsWith("z") && !(display_name != "B" && slug != "a")`,
		`!(created_at >= timestamp("` + negationInstant + `"))`,
		`!(created_at > timestamp("` + negationInstant + `"))`,
		`!(created_at < timestamp("` + negationInstant + `"))`,
		`!(created_at <= timestamp("` + negationInstant + `")) || slug == "a"`,
		`!(slug.startsWith("a") || created_at < timestamp("` + negationInstant + `"))`,
		`slug.endsWith("b")`,
		`slug.endsWith("b") && slug.startsWith("ab")`,
		`!slug.endsWith("b") || display_name == "Z"`,
		`!(slug in ["a", "z"]) && display_name != "B"`,
		`!slug.startsWith("a")`,
		`!slug.contains("b") && !display_name.endsWith("B")`,
		`!(slug.startsWith("a") && display_name.endsWith("B"))`,
		`!slug.startsWith("5%")`,
		`!display_name.contains("_")`,
		`!(slug in ["5%", "a\\b"])`,
		`slug != ""`,
		`!slug.startsWith("")`,
		`!(slug.contains("") || display_name == "A")`,
	}
	ev := NewEvaluator()
	for _, expr := range filters {
		t.Run(expr, func(t *testing.T) {
			branches, err := ExtractPushdownBranches(TenantSchema, expr)
			if err != nil {
				t.Fatal(err)
			}
			for _, at := range instants {
				for _, r := range values {
					page := []map[string]any{{
						"tenant_id": "t", "slug": r.slug, "display_name": r.display,
						"storage_layout": "shared", "labels": map[string]string{},
						"created_at": at, "updated_at": at,
					}}
					kept, err := FilterPage(ev, TenantSchema, expr, page,
						func(m map[string]any) map[string]any { return m })
					if err != nil {
						t.Fatal(err)
					}
					fetched := slices.ContainsFunc(branches, func(b Pushdown) bool {
						return fetches(b, r.slug, r.display, at)
					})
					if len(kept) == 1 && !fetched {
						t.Errorf("row %+v at %s is accepted but no branch fetches it: %q",
							r, at.Format(time.RFC3339), describeAll(branches))
					}
				}
			}
		})
	}
}

func describeAll(branches []Pushdown) []string {
	out := make([]string, 0, len(branches))
	for _, b := range branches {
		out = append(out, describe(b))
	}
	return out
}
