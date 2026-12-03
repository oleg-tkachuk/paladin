package cel

import (
	"time"

	celast "cel.dev/cel-go/common/ast"
)

// The AST shapes every pushdown walk reads its operands through.

func identName(e celast.Expr) (string, bool) {
	if e == nil || e.Kind() != celast.IdentKind {
		return "", false
	}
	return e.AsIdent(), true
}

func stringLiteral(e celast.Expr) (string, bool) {
	if e == nil || e.Kind() != celast.LiteralKind {
		return "", false
	}
	v, ok := e.AsLiteral().Value().(string)
	return v, ok
}

// intLiteral reads an int literal: `5`, and `-5`, which CEL parses as a
// literal too. A uint (`5u`) or a double is another type and is not read.
func intLiteral(e celast.Expr) (int64, bool) {
	if e == nil || e.Kind() != celast.LiteralKind {
		return 0, false
	}
	v, ok := e.AsLiteral().Value().(int64)
	return v, ok
}

// timestampLiteral handles the canonical `timestamp("RFC3339")` call, the
// only stable shape: no schema enables an extension with another.
func timestampLiteral(e celast.Expr) (time.Time, bool) {
	if e == nil || e.Kind() != celast.CallKind {
		return time.Time{}, false
	}
	c := e.AsCall()
	if c.FunctionName() != "timestamp" {
		return time.Time{}, false
	}
	args := c.Args()
	if len(args) != 1 {
		return time.Time{}, false
	}
	s, ok := stringLiteral(args[0])
	if !ok {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		// RFC3339Nano accepts everything RFC3339 does plus fractional
		// seconds; a parse failure here means a malformed literal —
		// skip the predicate and let in-memory CEL surface the error
		// when it tries to evaluate the call.
		return time.Time{}, false
	}
	return t, true
}
