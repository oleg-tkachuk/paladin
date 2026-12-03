package cel

import (
	"testing"
)

// Each predicate the walk records is bound to the field it names: the object
// list reads `key` hints into the path parameters and `state` hints into the
// state set, and the field name is the only thing keeping a conjunct about
// some other column out of those slots.
//
// Getting it wrong is the narrowing direction, which is the one that loses
// rows: a filter on content_type recorded against the key makes the query
// select on the path instead, and the rows the caller actually asked for never
// reach the authoritative CEL pass to be let back in.

func TestObjectPushdown_PredicatesAreBoundToTheirOwnField(t *testing.T) {
	for name, expr := range map[string]string{
		"equality on another field":   `content_type == "text/plain"`,
		"startsWith on another field": `content_type.startsWith("text/")`,
		"contains on another field":   `content_type.contains("plain")`,
	} {
		t.Run(name, func(t *testing.T) {
			pd, err := ExtractPushdown(ObjectSchema, expr)
			if err != nil {
				t.Fatal(err)
			}
			if pd.In["state"] != nil || pd.In["key"] != nil {
				t.Errorf("%s produced a value set on state or key: %v", expr, pd.In)
			}
			if prefix, contains, _ := pd.PatternLiterals("key"); prefix != "" || contains != "" {
				t.Errorf("%s produced key patterns %q, %q", expr, prefix, contains)
			}
		})
	}

	pd, err := ExtractPushdown(ObjectSchema, `state == "AVAILABLE" && key.startsWith("a/") && key.contains("b")`)
	if err != nil {
		t.Fatalf("ExtractPushdown: %v", err)
	}
	if got := pd.In["state"]; len(got) != 1 || got[0] != "AVAILABLE" {
		t.Errorf("state values = %v, want [AVAILABLE]", got)
	}
	if prefix, contains, _ := pd.PatternLiterals("key"); prefix != "a/" || contains != "b" {
		t.Errorf("key patterns = %q, %q, want a/, b", prefix, contains)
	}
}

// The walk keeps the FIRST of a repeated predicate and ignore the rest.
// Taking the last instead would be defensible; taking both is not, since only
// one slot exists — and dropping the "already set" check silently lets a
// later conjunct overwrite an earlier one, narrowing to a predicate the
// caller wrote second rather than the conjunction of the two.
func TestPushdown_RepeatedPredicatesKeepTheFirst(t *testing.T) {
	op, err := ExtractPushdown(ObjectSchema,
		`state == "AVAILABLE" && state == "DELETED" && key.startsWith("a/") && key.startsWith("b/")`)
	if err != nil {
		t.Fatalf("ExtractPushdown: %v", err)
	}
	if got := op.In["state"]; len(got) != 1 || got[0] != "AVAILABLE" {
		t.Errorf("state values = %v, want [AVAILABLE]", got)
	}
	if prefix, _, _ := op.PatternLiterals("key"); prefix != "a/" {
		t.Errorf("key prefix = %q, want a/", prefix)
	}
}
