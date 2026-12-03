package cel

import (
	"strings"

	celast "cel.dev/cel-go/common/ast"
)

// fnSize is CEL's length function, called as size(s) or s.size(). Over a
// string it counts code points, which is what LIKE's `_` matches one of under
// the database's UTF8 encoding, so a bound on it is a set of exclusions:
// size(f) <= n excludes every value with n+1 characters or more ("_"×(n+1) then
// "%"), and size(f) >= n excludes each shorter length ("_"×k, k < n).
const fnSize = "size"

// maxSizeCeiling is the largest n a size(f) <= n bound is pushed for. Its
// pattern carries n+1 characters, so an unbounded n would put an unbounded
// pattern into the query; above it the bound narrows nothing a name column
// holds and is left to the CEL pass.
const maxSizeCeiling = 1024

// maxSizeFloorPatterns caps the n a size(f) >= n bound is pushed for: it
// becomes one exclusion per shorter length, n patterns in all.
const maxSizeFloorPatterns = 16

// sizeOp is a comparison between a field's size and an int literal, read with
// the size on the left.
type sizeOp int

const (
	sizeEq sizeOp = iota
	sizeNe
	sizeLt
	sizeLe
	sizeGt
	sizeGe
)

var sizeOps = map[string]sizeOp{
	"_==_": sizeEq, "_!=_": sizeNe,
	"_<_": sizeLt, "_<=_": sizeLe, "_>_": sizeGt, "_>=_": sizeGe,
}

// mirrored is the operator with its operands swapped: `n < size(f)` is
// `size(f) > n`.
var mirrored = map[sizeOp]sizeOp{
	sizeEq: sizeEq, sizeNe: sizeNe,
	sizeLt: sizeGt, sizeLe: sizeGe, sizeGt: sizeLt, sizeGe: sizeLe,
}

// complement is the operator a `!` turns it into.
var complement = map[sizeOp]sizeOp{
	sizeEq: sizeNe, sizeNe: sizeEq,
	sizeLt: sizeGe, sizeLe: sizeGt, sizeGt: sizeLe, sizeGe: sizeLt,
}

// recogniseSize records a comparison of a string field's size with an int
// literal, in either operand order, or — when negated — its complement. It
// reports whether c was such a comparison.
func (p *Pushdown) recogniseSize(c celast.CallExpr, schema *Schema, negated bool) bool {
	op, ok := sizeOps[c.FunctionName()]
	args := c.Args()
	if !ok || len(args) != 2 {
		return false
	}
	field, n, ok := sizeAndInt(args[0], args[1], schema)
	if !ok {
		field, n, ok = sizeAndInt(args[1], args[0], schema)
		op = mirrored[op]
	}
	if !ok {
		return false
	}
	if negated {
		op = complement[op]
	}
	p.exclude(field, sizePatterns(op, n)...)
	return true
}

// sizePatterns is what size(f) <op> n excludes. Strict bounds become inclusive
// ones on the neighbouring integer; a bound past the caps excludes nothing.
func sizePatterns(op sizeOp, n int64) []string {
	switch op {
	case sizeEq:
		return append(sizeFloor(n), sizeCeiling(n)...)
	case sizeNe:
		if n < 0 || n > maxSizeCeiling {
			return nil
		}
		return []string{strings.Repeat("_", int(n))}
	case sizeLt:
		if n <= 0 {
			return sizeCeiling(-1)
		}
		return sizeCeiling(n - 1)
	case sizeLe:
		return sizeCeiling(n)
	case sizeGt:
		if n >= maxSizeFloorPatterns {
			return nil
		}
		return sizeFloor(n + 1)
	default:
		return sizeFloor(n)
	}
}

// sizeCeiling excludes every value longer than n characters. Below zero no
// value qualifies, so it excludes them all.
func sizeCeiling(n int64) []string {
	if n < 0 {
		return []string{"%"}
	}
	if n > maxSizeCeiling {
		return nil
	}
	return []string{strings.Repeat("_", int(n)+1) + "%"}
}

// sizeFloor excludes every value shorter than n characters, one exact length
// apiece.
func sizeFloor(n int64) []string {
	if n <= 0 || n > maxSizeFloorPatterns {
		return nil
	}
	out := make([]string, 0, n)
	for k := range int(n) {
		out = append(out, strings.Repeat("_", k))
	}
	return out
}

// sizeAndInt reads `size(field)` or `field.size()` over a string field from
// sized, and an int literal from lit.
func sizeAndInt(sized, lit celast.Expr, schema *Schema) (string, int64, bool) {
	field, ok := sizeOperand(sized)
	if !ok || fieldType(schema, field) != typeString {
		return "", 0, false
	}
	v, ok := literalValue(lit)
	if !ok {
		return "", 0, false
	}
	n, ok := v.(int64)
	return field, n, ok
}

func sizeOperand(e celast.Expr) (string, bool) {
	if e == nil || e.Kind() != celast.CallKind {
		return "", false
	}
	c := e.AsCall()
	if c.FunctionName() != fnSize {
		return "", false
	}
	args := c.Args()
	if c.IsMemberFunction() {
		if len(args) != 0 {
			return "", false
		}
		return identName(c.Target())
	}
	if len(args) != 1 {
		return "", false
	}
	return identName(args[0])
}
