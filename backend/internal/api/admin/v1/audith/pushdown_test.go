package audith

import (
	"reflect"
	"slices"
	"testing"
	"time"

	celpkg "github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
)

// The pushdown fills only what the request left open: a predicate the caller
// set is never replaced by one the filter implies.
func TestApplyAuditPushdown(t *testing.T) {
	lo := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	hi := lo.Add(24 * time.Hour)
	const everything = `actor_subject == "alice" && action == "/a.B/C" && action.startsWith("/a.") && ` +
		`at >= timestamp("2026-05-01T12:00:00Z") && at <= timestamp("2026-05-02T12:00:00Z")`
	preset := admindomain.ListAuditArgs{
		ActorSubject: "bob", ActionEq: "/x.Y/Z", ActionPrefix: "/x.",
		AtGTE: lo.Add(time.Hour), AtLTE: hi.Add(time.Hour),
	}
	for _, tc := range []struct {
		name   string
		args   admindomain.ListAuditArgs
		filter string
		want   admindomain.ListAuditArgs
	}{
		{"no filter", admindomain.ListAuditArgs{}, "", admindomain.ListAuditArgs{}},
		{"unparsable filter", admindomain.ListAuditArgs{}, "((", admindomain.ListAuditArgs{}},
		{"fills every open predicate", admindomain.ListAuditArgs{}, everything, admindomain.ListAuditArgs{
			ActorSubject: "alice", ActionEq: "/a.B/C", ActionPrefix: "/a.", AtGTE: lo, AtLTE: hi,
		}},
		{"keeps what the caller set", preset, everything, preset},
		{"leaves open what the filter does not name", admindomain.ListAuditArgs{}, `resource_name == "x"`, admindomain.ListAuditArgs{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.args
			applyAuditPushdown(&got, tc.filter)
			if got.ActorSubject != tc.want.ActorSubject || got.ActionEq != tc.want.ActionEq ||
				got.ActionPrefix != tc.want.ActionPrefix || !got.AtGTE.Equal(tc.want.AtGTE) || !got.AtLTE.Equal(tc.want.AtLTE) {
				t.Errorf("args = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// The rest of a filter's text predicates reach SQL as column hints, laid out
// as audit_entry_hints_hold reads them.
func TestApplyAuditPushdownColumnHints(t *testing.T) {
	for _, tc := range []struct {
		filter string
		want   admindomain.AuditColumnHints
	}{
		{`resource_name == "x"`, admindomain.AuditColumnHints{
			InColumns: []string{"resource_name"}, InValues: []string{"x"}}},
		{`actor_audience in ["admin", "data"]`, admindomain.AuditColumnHints{
			InColumns: []string{"actor_audience", "actor_audience"}, InValues: []string{"admin", "data"}}},
		{`!action.startsWith("/admin.") && source_ip != ""`, admindomain.AuditColumnHints{
			ExcludeColumns: []string{"action", "source_ip"}, ExcludePatterns: []string{"/admin.%", ""}}},
		{`user_agent.endsWith("curl") && search.contains("bucket_x")`, admindomain.AuditColumnHints{
			LikeColumns: []string{"user_agent", "search"}, LikePatterns: []string{"%curl", `%bucket\_x%`}}},
		{`size(request_id) <= 2`, admindomain.AuditColumnHints{
			ExcludeColumns: []string{"request_id"}, ExcludePatterns: []string{"___%"}}},
		{`actor_tenant_id != "x"`, admindomain.AuditColumnHints{
			ExcludeColumns: []string{"actor_tenant_id"}, ExcludePatterns: []string{"x"}}},
		{`actor_tenant_id == "00000000-0000-0000-0000-000000000000"`, admindomain.AuditColumnHints{
			InColumns: []string{"actor_tenant_id"}, InValues: []string{"00000000-0000-0000-0000-000000000000"}}},
		// A bool is the text audit_hint_value spells it as.
		{`is_error`, admindomain.AuditColumnHints{
			InColumns: []string{"is_error"}, InValues: []string{"true"}}},
		{`!is_error && resource_name == "x"`, admindomain.AuditColumnHints{
			InColumns: []string{"resource_name", "is_error"}, InValues: []string{"x", "false"}}},
		{`is_error == false`, admindomain.AuditColumnHints{
			InColumns: []string{"is_error"}, InValues: []string{"false"}}},
		// Not a predicate SQL can state: left to the CEL pass.
		{`is_error || resource_name == "x"`, admindomain.AuditColumnHints{}},
	} {
		t.Run(tc.filter, func(t *testing.T) {
			var got admindomain.ListAuditArgs
			applyAuditPushdown(&got, tc.filter)
			if !reflect.DeepEqual(got.Hints, tc.want) {
				t.Errorf("hints = %+v, want %+v", got.Hints, tc.want)
			}
		})
	}
}

// Every hint field is a field of the schema the filter compiles against, so
// a misspelled one is caught here rather than narrowing nothing.
func TestHintFieldsAreAuditLogFields(t *testing.T) {
	fields := celpkg.AuditLogSchema.Fields()
	for _, f := range HintFields() {
		if !slices.Contains(fields, f) {
			t.Errorf("hint field %q is not an AuditLogSchema field", f)
		}
	}
}
