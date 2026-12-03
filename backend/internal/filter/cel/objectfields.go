package cel

import (
	"fmt"

	celast "cel.dev/cel-go/common/ast"
)

// mapEntry recognises `m["k"]` and `m.k` over a top-level identifier.
func mapEntry(e celast.Expr) (mapName, key string, ok bool) {
	if e == nil {
		return "", "", false
	}
	switch e.Kind() {
	case celast.CallKind:
		c := e.AsCall()
		if c.FunctionName() != "_[_]" || len(c.Args()) != 2 {
			return "", "", false
		}
		name, ok := identName(c.Args()[0])
		if !ok {
			return "", "", false
		}
		k, ok := stringLiteral(c.Args()[1])
		if !ok {
			return "", "", false
		}
		return name, k, true
	case celast.SelectKind:
		sel := e.AsSelect()
		// `has(m.k)` is a test-only select; it is a predicate on its own and
		// never the operand of an equality, but guard it anyway.
		if sel.IsTestOnly() {
			return "", "", false
		}
		name, ok := identName(sel.Operand())
		if !ok {
			return "", "", false
		}
		return name, sel.FieldName(), true
	default:
		return "", "", false
	}
}

func setFirst(m *map[string]string, k, v string) {
	if *m == nil {
		*m = map[string]string{}
	}
	if _, seen := (*m)[k]; seen {
		return
	}
	(*m)[k] = v
}

// ObjectFilterMentions reports whether expr names field anywhere — in a
// conjunct, a disjunct, an `in` list or a negation — which the pushdown,
// reading only what it can turn into SQL, cannot say. A parse error is the
// caller's to treat; the compiled program rejects the same expression.
func ObjectFilterMentions(expr, field string) (bool, error) {
	if expr == "" {
		return false, nil
	}
	env, err := buildEnv(ObjectSchema)
	if err != nil {
		return false, fmt.Errorf("cel: build env: %w", err)
	}
	parsed, iss := env.Parse(expr)
	if iss != nil && iss.Err() != nil {
		return false, fmt.Errorf("cel: parse %q: %w", expr, iss.Err())
	}
	found := false
	celast.PreOrderVisit(parsed.NativeRep().Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		if e.Kind() == celast.IdentKind && e.AsIdent() == field {
			found = true
		}
	}))
	return found, nil
}
