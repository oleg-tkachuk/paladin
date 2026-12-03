package cel

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// A disjunction across fields is split into one branch per arm, each a
// narrowing the query can run; a conjunct beside it narrows every branch.
func TestExtractPushdownBranches(t *testing.T) {
	for name, tc := range map[string]struct {
		expr string
		want []string // per branch, the pushed slug and display_name values
	}{
		"no filter":            {``, []string{"|"}},
		"one conjunct":         {`slug == "a"`, []string{"a|"}},
		"across two fields":    {`slug == "a" || display_name == "B"`, []string{"a|", "|B"}},
		"one field stays one":  {`slug == "a" || slug == "b"`, []string{"a,b|"}},
		"in stays one":         {`slug in ["a", "b"] || display_name == "B"`, []string{"a,b|", "|B"}},
		"conjunct distributes": {`(slug == "a" || display_name == "B") && slug.startsWith("x")`, []string{"a|", "|B"}},
		"unconstrained arm":    {`slug == "a" || size(labels) > 1`, []string{"|"}},
		"nested":               {`(slug == "a" || slug == "b") || display_name == "B"`, []string{"a,b|", "|B"}},
	} {
		t.Run(name, func(t *testing.T) {
			branches, err := ExtractPushdownBranches(TenantSchema, tc.expr)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, b := range branches {
				got = append(got, fmt.Sprintf("%s|%s", join(b.In["slug"]), join(b.In["display_name"])))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("branches %v, want %v", got, tc.want)
			}
		})
	}
}

func join(vs []string) string {
	out := ""
	for i, v := range vs {
		if i > 0 {
			out += ","
		}
		out += v
	}
	return out
}

// A conjunct shared by two branches is copied into each: narrowing one
// branch later must not reach its sibling.
func TestPushdownBranchesDoNotShareMaps(t *testing.T) {
	branches, err := ExtractPushdownBranches(TenantSchema,
		`slug.startsWith("x") && (slug == "a" || display_name == "B")`)
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 2 {
		t.Fatalf("%d branches, want 2", len(branches))
	}
	branches[0].Prefix["slug"] = "changed"
	if branches[1].Prefix["slug"] != "x" {
		t.Errorf("a sibling branch saw the change: %v", branches[1].Prefix)
	}
}

// Past the cap the filter is cheaper to scan than to fan out: one branch
// that narrows nothing.
func TestPushdownBranchesCap(t *testing.T) {
	expr := ""
	for i := range maxPushdownBranches + 1 {
		if i > 0 {
			expr += " || "
		}
		if i%2 == 0 {
			expr += fmt.Sprintf("slug == %q", fmt.Sprint(i))
		} else {
			expr += fmt.Sprintf("display_name == %q", fmt.Sprint(i))
		}
	}
	branches, err := ExtractPushdownBranches(TenantSchema, expr)
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 1 || !branches[0].empty() {
		t.Errorf("%d branches past the cap, want one unconstrained", len(branches))
	}
}

// The union of what the branches fetch holds every row the filter accepts,
// over rows matching one arm, the other, both and neither.
func TestPushdownBranchesNeverExcludeARowTheFilterAccepts(t *testing.T) {
	at := mustTime(t, "2026-03-01T12:00:00Z")
	type row struct{ slug, display string }
	rows := []row{{"a", "A"}, {"z", "B"}, {"a", "B"}, {"z", "Z"}}
	filters := []string{
		`slug == "a" || display_name == "B"`,
		`(slug == "a" || display_name == "B") && slug != "q"`,
		`slug.startsWith("a") || display_name in ["B", "C"]`,
		`!(slug == "a") || display_name == "B"`,
	}
	ev := NewEvaluator()
	for _, expr := range filters {
		t.Run(expr, func(t *testing.T) {
			branches, err := ExtractPushdownBranches(TenantSchema, expr)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range rows {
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
					t.Errorf("row %+v is accepted but no branch fetches it: %+v", r, branches)
				}
			}
		})
	}
}

// fetches is what the tenant query's predicates select, for the fields the
// test rows carry: the hints a query reads (StringHint, ExcludeHint,
// TimeHint), not the raw maps, so a hint the query would apply differently is
// caught.
func fetches(b Pushdown, slug, display string, at time.Time) bool {
	matches := func(field, v string) bool {
		in, like := b.StringHint(field)
		if in != nil && !slices.Contains(in, v) {
			return false
		}
		if like != nil && !likeMatches(*like, v) {
			return false
		}
		for _, pat := range b.ExcludeHint(field) {
			if likeMatches(pat, v) {
				return false
			}
		}
		return true
	}
	gte, lte := b.TimeHint("created_at")
	if (gte != nil && at.Before(*gte)) || (lte != nil && at.After(*lte)) {
		return false
	}
	return matches("slug", slug) && matches("display_name", display)
}

// likeMatches is Postgres's LIKE with its default escape: `%` any run, `_`
// any one character, `\` taking the next character literally.
func likeMatches(pattern, v string) bool {
	var re strings.Builder
	re.WriteString(`(?s)^`)
	for rs := []rune(pattern); len(rs) > 0; rs = rs[1:] {
		switch rs[0] {
		case '%':
			re.WriteString(`.*`)
		case '_':
			re.WriteString(`.`)
		case '\\':
			if len(rs) > 1 {
				rs = rs[1:]
			}
			re.WriteString(regexp.QuoteMeta(string(rs[0])))
		default:
			re.WriteString(regexp.QuoteMeta(string(rs[0])))
		}
	}
	re.WriteString(`$`)
	return regexp.MustCompile(re.String()).MatchString(v)
}

func TestPushdownBranchesSplitAMapEntryInList(t *testing.T) {
	for expr, want := range map[string]int{
		`tags['team'] in ['a', 'b']`:               1 + 1,
		`tags['team'] in ['a', ''] `:               1,
		`tags['team'] in []`:                       1,
		`tags['team'] in [key]`:                    1,
		`tags['team'] in ['a', 'b'] && key == "x"`: 1 + 1,
	} {
		branches, err := ExtractPushdownBranches(ObjectSchema, expr)
		if err != nil {
			t.Fatal(err)
		}
		if len(branches) != want {
			t.Errorf("%s: %d branches %+v, want %d", expr, len(branches), branches, want)
		}
	}
	branches, err := ExtractPushdownBranches(ObjectSchema, `tags['team'] in ['a', 'b']`)
	if err != nil {
		t.Fatal(err)
	}
	for i, value := range []string{"a", "b"} {
		if got := branches[i].MapEq["tags"]["team"]; got != value {
			t.Errorf("branch %d holds team=%q, want %q", i, got, value)
		}
	}
}
