package adapters

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
)

// The state literal reaches search_object_ids as text, verbatim: the function
// (147) decides whether the enum holds it, so the adapter must neither drop
// nor normalise it.
func TestHintsFromPassesStatesVerbatim(t *testing.T) {
	for _, state := range []string{"AVAILABLE", "available", "NOT_A_STATE"} {
		h := objectBranchHints(`state == "` + state + `"`)
		if len(h) != 1 || !slices.Equal(h[0].states, []string{state}) {
			t.Errorf("state %q became %+v", state, h)
		}
	}
	if h := objectBranchHints(``); len(h) != 1 || h[0].states != nil {
		t.Errorf("no state predicate became %+v", h)
	}
}

// hintRow is what search_object_ids compares of one object.
type hintRow struct {
	key, state, contentType, externalRef string
	tags, metadata                       map[string]string
	createdAt                            time.Time
	// updatedAt is createdAt when zero; committedAt is nil on a row never
	// committed.
	updatedAt   time.Time
	committedAt *time.Time
	sizeBytes   int64
}

func (r hintRow) updated() time.Time {
	if r.updatedAt.IsZero() {
		return r.createdAt
	}
	return r.updatedAt
}

func (r hintRow) vars() map[string]any {
	return cel.ObjectVars(cel.ObjectRow{
		Key: r.key, State: r.state, ContentType: r.contentType, ExternalRef: r.externalRef,
		Tags: r.tags, Metadata: r.metadata, CreatedAt: r.createdAt, UpdatedAt: r.updated(),
		CommittedAt: r.committedAt, SizeBytes: r.sizeBytes,
	})
}

// fetchedBy is search_object_ids (149) over one row, predicate for predicate,
// so a hint the function would apply differently from what the filter means is
// caught here rather than in a slow integration run.
func fetchedBy(h objectHints, r hintRow) bool {
	if h.states != nil && !slices.Contains(h.states, r.state) {
		return false
	}
	if h.paths != nil && !slices.Contains(h.paths, r.key) {
		return false
	}
	if h.contentTypes != nil && !slices.Contains(h.contentTypes, r.contentType) {
		return false
	}
	if h.externalRefs != nil && !slices.Contains(h.externalRefs, r.externalRef) {
		return false
	}
	likes := []struct {
		pattern *string
		value   string
	}{
		{suffixed(h.prefix, "", "%"), r.key},
		{suffixed(h.substr, "%", "%"), r.key},
		{suffixed(h.suffix, "%", ""), r.key},
		{h.contentTypeLike, r.contentType},
		{h.externalRefLike, r.externalRef},
	}
	for _, l := range likes {
		if l.pattern != nil && !likeMatches(*l.pattern, l.value) {
			return false
		}
	}
	excludes := []struct {
		patterns []string
		value    string
	}{
		{h.stateExclude, r.state},
		{h.pathExclude, r.key},
		{h.contentTypeExclude, r.contentType},
		{h.externalRefExclude, r.externalRef},
	}
	for _, e := range excludes {
		for _, pat := range e.patterns {
			if likeMatches(pat, e.value) {
				return false
			}
		}
	}
	if !contains(h.tags, r.tags) || !contains(h.metadata, r.metadata) {
		return false
	}
	if h.createdGTE.Valid && r.createdAt.Before(h.createdGTE.Time) {
		return false
	}
	if h.createdLTE.Valid && r.createdAt.After(h.createdLTE.Time) {
		return false
	}
	if !withinTimes(h.updatedGTE, h.updatedLTE, r.updated()) {
		return false
	}
	if h.committedGTE.Valid || h.committedLTE.Valid {
		// NULL compares as neither, so a row never committed drops out.
		if r.committedAt == nil || !withinTimes(h.committedGTE, h.committedLTE, *r.committedAt) {
			return false
		}
	}
	return (h.sizeGTE == nil || r.sizeBytes >= *h.sizeGTE) && (h.sizeLTE == nil || r.sizeBytes <= *h.sizeLTE)
}

func withinTimes(gte, lte pgtype.Timestamptz, at time.Time) bool {
	return (!gte.Valid || !at.Before(gte.Time)) && (!lte.Valid || !at.After(lte.Time))
}

func suffixed(p *string, before, after string) *string {
	if p == nil {
		return nil
	}
	s := before + *p + after
	return &s
}

// contains is jsonb's `@>` over string maps.
func contains(want []byte, have map[string]string) bool {
	if want == nil {
		return true
	}
	var m map[string]string
	if err := json.Unmarshal(want, &m); err != nil {
		return false
	}
	for k, v := range m {
		if got, ok := have[k]; !ok || got != v {
			return false
		}
	}
	return true
}

// likeMatches is Postgres's LIKE with its default escape.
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

var hintCreated = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func hintTime(offset time.Duration) *time.Time {
	t := hintCreated.Add(offset)
	return &t
}

var hintRows = []hintRow{
	{key: "logs/a_1.txt", state: "AVAILABLE", contentType: "text/plain", tags: map[string]string{"env": "prod"}, createdAt: hintCreated, committedAt: hintTime(time.Minute), sizeBytes: 10},
	{key: "logs/ab1.txt", state: "AVAILABLE", contentType: "text/plain", externalRef: "ext-1", createdAt: hintCreated.Add(time.Hour), committedAt: hintTime(time.Hour), updatedAt: hintCreated.Add(3 * time.Hour), sizeBytes: 1 << 20},
	{key: "img/p%.png", state: "PENDING", contentType: "image/png", tags: map[string]string{"env": "dev", "team": "a"}, createdAt: hintCreated.Add(-time.Hour)},
	{key: "img/q.jpeg", state: "DELETED", contentType: "image/jpeg", metadata: map[string]string{"owner": "ops"}, createdAt: hintCreated, committedAt: hintTime(0), sizeBytes: 11},
	{key: "report_2026_q3.pdf", state: "AVAILABLE", contentType: "", tags: map[string]string{"team": "b"}, createdAt: hintCreated, committedAt: hintTime(2 * time.Hour), sizeBytes: 9},
	{key: "x", state: "PENDING", contentType: "application/x", externalRef: "", createdAt: hintCreated.Add(2 * time.Hour)},
}

// hintFilters covers what the object walker pushed before it was retired,
// and what the shared one adds.
var hintFilters = []string{
	`state == "AVAILABLE"`,
	`state in ["AVAILABLE", "DELETED"]`,
	`state != "DELETED"`,
	`!(state == "DELETED") && size_bytes > 0`,
	`state == 'PENDING' || key.contains('y')`,
	`key.startsWith('logs/')`,
	`key.startsWith('logs/a_')`,
	`key.contains('report_')`,
	`key.endsWith('.png')`,
	`!key.endsWith('.txt')`,
	`key != "x"`,
	`key == "x" || key == "img/q.jpeg"`,
	`key.startsWith('logs/') && key.contains('1')`,
	`size(key) <= 1`,
	`content_type == 'image/png'`,
	`content_type == ''`,
	`content_type in ['image/png', 'image/jpeg']`,
	`content_type.startsWith('image/')`,
	`content_type.endsWith('/png')`,
	`!content_type.startsWith('image/')`,
	`external_ref == ''`,
	`external_ref != ''`,
	`external_ref.startsWith('ext')`,
	`tags['env'] == 'prod'`,
	`tags.env == 'prod'`,
	`tags['a'] == ''`,
	`tags['team'] in ['a', 'b']`,
	`tags['env'] == 'prod' || tags['env'] == 'dev'`,
	`tags['env'] == 'prod' || content_type == 'image/png'`,
	`tags['env'] == 'prod' && metadata['owner'] == 'ops'`,
	`metadata['owner'] == 'ops'`,
	`(key.startsWith('img/') || key.startsWith('logs/')) && content_type.startsWith('image/')`,
	`state == 'AVAILABLE' && (key.contains('a') || tags['env'] in ['prod', 'dev'])`,
	`created_at >= timestamp("2026-03-01T12:00:00Z")`,
	`created_at < timestamp("2026-03-01T12:00:00Z")`,
	`updated_at > timestamp("2026-03-01T12:30:00Z")`,
	`!(state == 'AVAILABLE' && key.startsWith('logs/'))`,
	`size_bytes > 10`,
	`size_bytes >= 10 && size_bytes <= 11`,
	`size_bytes == 0`,
	`!(size_bytes < 10)`,
	`size_bytes < 10 || key.startsWith('logs/')`,
	`committed_at >= timestamp("2026-03-01T12:00:00Z")`,
	`committed_at < timestamp("2026-03-01T13:00:00Z")`,
	`!(committed_at > timestamp("2026-03-01T12:00:00Z"))`,
	`updated_at <= timestamp("2026-03-01T13:00:00Z")`,
	`!(updated_at < timestamp("2026-03-01T14:00:00Z")) || state == 'PENDING'`,
}

// TestObjectHintsNeverExcludeARowTheFilterAccepts holds the pushdown's one
// invariant over the hints search_object_ids receives: SQL may over-fetch,
// never under-fetch.
func TestObjectHintsNeverExcludeARowTheFilterAccepts(t *testing.T) {
	ev := cel.NewEvaluator()
	for _, expr := range hintFilters {
		t.Run(expr, func(t *testing.T) {
			prog, err := ev.Compile(cel.ObjectSchema, expr)
			if err != nil {
				t.Fatal(err)
			}
			branches := objectBranchHints(expr)
			for _, r := range hintRows {
				ok, err := cel.Match(prog, r.vars())
				accepted := err == nil && ok // as rowMatches reads it
				fetched := slices.ContainsFunc(branches, func(h objectHints) bool { return fetchedBy(h, r) })
				if accepted && !fetched {
					t.Errorf("row %q is accepted but no branch fetches it: %+v", r.key, branches)
				}
			}
		})
	}
}

// Filters the shared walker now narrows exactly, where the object walker it
// replaced pushed nothing: each fetches only the rows it accepts.
func TestObjectHintsNarrowWhatTheObjectWalkerCouldNot(t *testing.T) {
	ev := cel.NewEvaluator()
	for _, expr := range []string{
		`state != "DELETED"`,
		`key.endsWith('.png')`,
		`!key.endsWith('.txt')`,
		`key != "x"`,
		`key == "x" || key == "img/q.jpeg"`,
		`size(key) <= 1`,
		`content_type.endsWith('/png')`,
		`!content_type.startsWith('image/')`,
		`external_ref == ''`,
		`external_ref != ''`,
		`created_at >= timestamp("2026-03-01T12:00:00Z")`,
		`size_bytes >= 11`,
		`size_bytes >= 10 && size_bytes <= 11`,
		`size_bytes == 0`,
		`committed_at >= timestamp("2026-03-01T12:00:00Z")`,
		`committed_at <= timestamp("2026-03-01T12:30:00Z")`,
		`updated_at <= timestamp("2026-03-01T13:00:00Z")`,
	} {
		t.Run(expr, func(t *testing.T) {
			prog, err := ev.Compile(cel.ObjectSchema, expr)
			if err != nil {
				t.Fatal(err)
			}
			branches := objectBranchHints(expr)
			for _, r := range hintRows {
				ok, err := cel.Match(prog, r.vars())
				accepted := err == nil && ok
				fetched := slices.ContainsFunc(branches, func(h objectHints) bool { return fetchedBy(h, r) })
				if fetched != accepted {
					t.Errorf("row %q: fetched %v, accepted %v (%+v)", r.key, fetched, accepted, branches)
				}
			}
		})
	}
}
