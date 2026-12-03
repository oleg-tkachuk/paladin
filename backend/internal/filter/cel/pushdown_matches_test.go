package cel

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestRequiredLiterals(t *testing.T) {
	for pattern, want := range map[string][3]string{
		`abc`:            {"", "abc", ""},
		`^abc`:           {"abc", "abc", ""},
		`abc$`:           {"", "abc", "abc"},
		`^abc$`:          {"abc", "abc", "abc"},
		`^logs/.*\.txt$`: {"logs/", "logs/", ".txt"},
		`a.*bcd`:         {"", "bcd", ""},
		`^(report)_\d+`:  {"report_", "report_", ""},
		`x_1%`:           {"", "x_1%", ""},
		`\Aab`:           {"ab", "ab", ""},
		`ab\z`:           {"", "ab", "ab"},
		// Not a sequence every match carries.
		`abc|xyz`: {"", "", ""},
		`(abc)*`:  {"", "", ""},
		`[ab]c?`:  {"", "", ""},
		// Case-insensitive: the literal is not the text.
		`(?i)abc`:   {"", "", ""},
		`(?i:ab)cd`: {"", "cd", ""},
		// (?m) anchors at lines, not at the text.
		`(?m)^abc$`: {"", "abc", ""},
		// Does not parse: the CEL pass reports it.
		`(`: {"", "", ""},
	} {
		prefix, contains, suffix := requiredLiterals(pattern)
		if got := [3]string{prefix, contains, suffix}; got != want {
			t.Errorf("%q: %q, want %q", pattern, got, want)
		}
	}
}

// matchesRows are slugs that do and do not carry the literals the patterns
// below demand, with LIKE's metacharacters among them.
var matchesRows = []string{
	"", "abc", "xabc", "abcx", "logs/a.txt", "logs/a.txtx", "xlogs/a.txt",
	"report_12", "Report_12", "x_1%", "x91%", "ab\ncd", "cd\nab",
}

// TestMatchesPushdownNeverExcludesARowTheFilterAccepts: whatever a pattern
// pushes, no row it matches is left out.
func TestMatchesPushdownNeverExcludesARowTheFilterAccepts(t *testing.T) {
	ev := NewEvaluator()
	at := mustTime(t, "2026-03-01T12:00:00Z")
	for _, expr := range []string{
		`slug.matches("abc")`,
		`slug.matches("^abc")`,
		`slug.matches("abc$")`,
		`slug.matches("^logs/.*\\.txt$")`,
		`slug.matches("^(report)_\\d+")`,
		`slug.matches("(?i)report")`,
		`slug.matches("x_1%")`,
		`slug.matches("(?m)^ab$")`,
		`matches(slug, "^abc")`,
		`slug.matches("abc") || slug.matches("^logs/")`,
		`slug.matches("abc") && slug.startsWith("x")`,
		`!slug.matches("abc")`,
	} {
		t.Run(expr, func(t *testing.T) {
			branches, err := ExtractPushdownBranches(TenantSchema, expr)
			if err != nil {
				t.Fatal(err)
			}
			for _, slug := range matchesRows {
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
				fetched := slices.ContainsFunc(branches, func(b Pushdown) bool {
					return fetches(b, slug, "d", at)
				})
				if len(kept) == 1 && !fetched {
					t.Errorf("slug %q is accepted but not fetched: %+v", slug, branches)
				}
			}
		})
	}
}

// What a `matches` pushes, in the slots the queries read.
func TestMatchesPushdownFillsThePatternSlots(t *testing.T) {
	pd, err := ExtractPushdown(TenantSchema, `slug.matches("^logs/.*\\.txt$") && matches(display_name, "abc")`)
	if err != nil {
		t.Fatal(err)
	}
	if prefix, contains, suffix := pd.PatternLiterals("slug"); prefix != "logs/" || contains != "logs/" || suffix != ".txt" {
		t.Errorf("slug literals %q %q %q", prefix, contains, suffix)
	}
	if _, contains, _ := pd.PatternLiterals("display_name"); contains != "abc" {
		t.Errorf("display_name contains %q, want abc", contains)
	}
	for _, expr := range []string{
		`!slug.matches("abc")`,           // no complement a LIKE can state
		`labels.matches("abc")`,          // not a string field
		`slug.matches(display_name)`,     // not a literal pattern
		`created_at.matches("abc")`,      // not a string field
		`slug.matches("(?i)abc|[a-z]+")`, // nothing every match carries
	} {
		pd, err := ExtractPushdown(TenantSchema, expr)
		if err != nil {
			continue
		}
		if !pd.empty() {
			t.Errorf("%s pushed %+v, want nothing", expr, pd)
		}
	}
}

// FuzzRequiredLiterals holds the property the pushdown rests on: a text the
// pattern matches carries every literal read from it.
func FuzzRequiredLiterals(f *testing.F) {
	for _, seed := range [][2]string{
		{`^abc`, "abcd"}, {`abc$`, "xabc"}, {`^(report)_\d+`, "report_12"},
		{`a.*bcd`, "a--bcd"}, {`(?m)^ab$`, "cd\nab"}, {`x_1%`, "yx_1%"},
	} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, pattern, text string) {
		re, err := regexp.Compile(pattern)
		if err != nil || !re.MatchString(text) {
			return
		}
		prefix, contains, suffix := requiredLiterals(pattern)
		if !strings.HasPrefix(text, prefix) || !strings.Contains(text, contains) || !strings.HasSuffix(text, suffix) {
			t.Fatalf("%q matches %q, which lacks %q / %q / %q", pattern, text, prefix, contains, suffix)
		}
	})
}
