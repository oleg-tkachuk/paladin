package cel

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
)

// Pushdown is the SQL-expressible subset of a CEL filter over any Schema.
//
// Every filterable list reads it, objects and audit included: those two once
// had walkers of their own, which fell behind this one — no negation, no
// exclusions, no endsWith — until they were retired. Writing near-identical
// walkers is how two of them came to disagree about `_==_` argument order.
//
// The contract matches the other two: this only NARROWS the candidate set.
// The full CEL program still runs over the fetched page, so a predicate that
// does not survive the walk (a disjunction, an unrecognised function, a field
// the query does not carry) costs a wider scan and never a wrong answer.
type Pushdown struct {
	// In holds the values a string-typed field must take: one for
	// `field == "x"`, several for `field in ["x", "y"]` or a disjunction of
	// such on the one field (`field == "x" || field == "y"`).
	In map[string][]string
	// Exclude holds, per string field, the LIKE patterns its value must match
	// none of: `field != "x"`, and the negations of `==`, `in`, startsWith,
	// contains and endsWith. A conjunction of exclusions is the exclusion of
	// their union, so every one is kept. A literal is escaped rather than
	// dropped: unlike a positive pattern, an exclusion that matched more than
	// its literal would drop a row the filter accepts. The domain projects a
	// NULL column to "" before CEL sees it, so the query compares
	// coalesce(col, ''), not col.
	Exclude map[string][]string
	// BoolEq holds `field == true` / `!field` for bool-typed fields.
	BoolEq map[string]bool
	// Prefix, Contains and Suffix hold field.startsWith / field.contains /
	// field.endsWith literals.
	Prefix   map[string]string
	Contains map[string]string
	Suffix   map[string]string

	// TimeGTE and TimeLTE hold the bounds of `field >= timestamp("…")` and
	// `field <= timestamp("…")` over timestamp-typed fields. Strict `>` and
	// `<` are widened to their inclusive forms on purpose: the pushdown only
	// narrows the candidate set, so including the boundary instant costs at
	// most one extra row and the authoritative CEL pass excludes it. Doing
	// the reverse — pushing a strict bound — would drop a row the filter
	// accepts if the column and the literal compare equal at a precision the
	// query rounds differently.
	TimeGTE map[string]time.Time
	TimeLTE map[string]time.Time

	// IntGTE and IntLTE hold the inclusive bounds of a comparison of an
	// int-typed field with an int literal, and both for `field == n`. Ints
	// compare exactly, so unlike a timestamp a strict bound is made inclusive
	// exactly: `f > n` is `f >= n + 1`. At the type's edge, where that would
	// overflow, the bound stays `n` — one row too many, never one too few.
	// Constant arithmetic such as `10 * 1024` is folded first (foldedExpr).
	IntGTE map[string]int64
	IntLTE map[string]int64

	// MapEq holds `field["k"] == "v"` (or `field.k == "v"`) over string maps,
	// by field and then key, for a non-empty v. The query turns each field's
	// entries into one jsonb containment: the maps are string to string, so
	// containing the pair is exactly the equality, and a row lacking the key
	// fails both. An empty v is left out: a lacking key reads as "".
	MapEq map[string]map[string]string
}

// ExtractPushdown parses expr against schema and walks the top-level `&&`
// chain for predicates a SQL query can express.
//
// A parse error is non-fatal to the caller: the same expression is compiled
// and evaluated authoritatively elsewhere, so a zero Pushdown means "push
// nothing down", not "reject the request".
func ExtractPushdown(schema *Schema, expr string) (Pushdown, error) {
	out := Pushdown{}
	if expr == "" || schema == nil {
		return out, nil
	}
	e, err := foldedExpr(schema, expr)
	if err != nil {
		return out, err
	}
	out.walk(e, schema)
	return out, nil
}

// foldedExpr is expr parsed against schema with its constant
// subexpressions folded by cel-go's own optimizer, so `size_bytes > 10 *
// 1024` reaches the walk as `size_bytes > 10240` and a timestamp plus a
// duration as one timestamp. The optimizer evaluates what it folds exactly as
// the authoritative pass would, and leaves unfolded what CEL cannot evaluate
// — an overflow, a division by zero — which then pushes nothing.
//
// Folding needs a type-checked tree. An expression that parses but does not
// check is walked as parsed, unfolded, as it always was: the walk's own type
// guards keep its mismatched conjuncts out, and the authoritative pass
// reports the error. A fold the optimizer reports a problem with falls back
// to the checked tree unfolded: it narrows less, never wrongly.
func foldedExpr(schema *Schema, expr string) (celast.Expr, error) {
	env, err := buildEnv(schema)
	if err != nil {
		return nil, fmt.Errorf("cel: build env: %w", err)
	}
	parsed, iss := env.Parse(expr)
	if iss != nil && iss.Err() != nil {
		return nil, fmt.Errorf("cel: parse %q: %w", expr, iss.Err())
	}
	checked, iss := env.Check(parsed)
	if iss != nil && iss.Err() != nil {
		return parsed.NativeRep().Expr(), nil
	}
	return fold(env, checked), nil
}

// fold is checked with its constant subexpressions folded, or checked as it
// is when it holds a comprehension or the optimizer cannot be built or
// reports a problem.
//
// A comprehension is never folded: the optimizer evaluates what it folds
// with no cost limit, and nested macros over constant lists cost
// exponentially — a filter of a few hundred bytes held a request for over a
// minute. Without one, evaluation is linear in the expression, which the
// parser already bounds.
func fold(env *cel.Env, checked *cel.Ast) celast.Expr {
	root := celast.NavigateAST(checked.NativeRep())
	if len(celast.MatchDescendants(root, celast.KindMatcher(celast.ComprehensionKind))) > 0 {
		return checked.NativeRep().Expr()
	}
	folder, err := cel.NewConstantFoldingOptimizer()
	if err != nil {
		return checked.NativeRep().Expr()
	}
	optimizer, err := cel.NewStaticOptimizer(folder)
	if err != nil {
		return checked.NativeRep().Expr()
	}
	folded, iss := optimizer.Optimize(env, checked)
	if iss != nil && iss.Err() != nil {
		return checked.NativeRep().Expr()
	}
	return folded.NativeRep().Expr()
}

func (p *Pushdown) walk(e celast.Expr, schema *Schema) {
	if e == nil {
		return
	}
	if e.Kind() == celast.IdentKind {
		p.recogniseIdent(e, schema)
		return
	}
	if e.Kind() != celast.CallKind {
		return
	}
	c := e.AsCall()
	switch c.FunctionName() {
	case "_&&_":
		for _, a := range c.Args() {
			p.walk(a, schema)
		}
	case "_||_":
		p.recogniseDisjunction(e, schema)
	case "!_":
		if args := c.Args(); len(args) == 1 {
			p.walkNegated(args[0], schema)
		}
	default:
		p.recognise(c, schema)
	}
}

// walkNegated is walk for the operand of a `!`. De Morgan's laws turn a
// negated disjunction into a conjunction of negations, which this walk can
// push; a negated conjunction is a disjunction, which it cannot, so that is
// left to ExtractPushdownBranches. A double negation cancels.
func (p *Pushdown) walkNegated(e celast.Expr, schema *Schema) {
	if e == nil {
		return
	}
	if e.Kind() == celast.IdentKind {
		// `!enabled` is how a filter author writes `enabled == false`.
		if field, ok := identName(e); ok && fieldType(schema, field) == typeBool {
			p.setBool(field, false)
		}
		return
	}
	if e.Kind() != celast.CallKind {
		return
	}
	c := e.AsCall()
	switch c.FunctionName() {
	case "_||_":
		for _, a := range c.Args() {
			p.walkNegated(a, schema)
		}
	case "!_":
		if args := c.Args(); len(args) == 1 {
			p.walk(args[0], schema)
		}
	case "_==_", "_!=_":
		if !p.recogniseSize(c, schema, true) {
			p.recogniseEquality(c, schema, true)
		}
	case "_>=_", "_>_", "_<=_", "_<_":
		if !p.recogniseSize(c, schema, true) {
			p.recogniseBound(c, schema, true)
		}
	case "@in":
		if field, values, ok := inValues(c, schema); ok {
			for _, v := range values {
				p.exclude(field, escapeLike(v))
			}
		}
	case fnStartsWith, fnContains, fnEndsWith:
		if field, lit, ok := patternOperand(c, schema); ok {
			p.exclude(field, likePattern(c.FunctionName(), escapeLike(lit)))
		}
	default:
		// A negated map entry or other function has no complement among the
		// hints a query reads: it narrows nothing.
	}
}

func (p *Pushdown) recognise(c celast.CallExpr, schema *Schema) {
	switch c.FunctionName() {
	case "_==_", "_!=_":
		if !p.recogniseSize(c, schema, false) {
			p.recogniseEquality(c, schema, false)
		}

	case "@in":
		if field, values, ok := inValues(c, schema); ok {
			p.setValues(field, values)
		}

	case "_>=_", "_>_", "_<=_", "_<_":
		if !p.recogniseSize(c, schema, false) {
			p.recogniseBound(c, schema, false)
		}

	case fnMatches:
		p.recogniseMatches(c, schema)

	case fnStartsWith, fnContains, fnEndsWith:
		field, lit, ok := patternOperand(c, schema)
		if !ok {
			return
		}
		switch c.FunctionName() {
		case fnStartsWith:
			p.setOnce(&p.Prefix, field, lit)
		case fnContains:
			p.setOnce(&p.Contains, field, lit)
		default:
			p.setOnce(&p.Suffix, field, lit)
		}
	}
}

// CEL's string-matching functions, each answered by a LIKE pattern.
const (
	fnStartsWith = "startsWith"
	fnContains   = "contains"
	fnEndsWith   = "endsWith"
)

// patternOperand reads `field.fn("literal")` over a string-typed field.
func patternOperand(c celast.CallExpr, schema *Schema) (field, lit string, ok bool) {
	field, ok = identName(c.Target())
	if !ok || fieldType(schema, field) != typeString {
		return "", "", false
	}
	args := c.Args()
	if len(args) != 1 {
		return "", "", false
	}
	lit, ok = stringLiteral(args[0])
	return field, lit, ok
}

// likePattern is the LIKE pattern matching what fn accepts for lit, which the
// caller has escaped where it must be.
func likePattern(fn, lit string) string {
	switch fn {
	case fnStartsWith:
		return lit + "%"
	case fnContains:
		return "%" + lit + "%"
	default:
		return "%" + lit
	}
}

// likeEscaper escapes LIKE's metacharacters with its default escape, `\`.
var likeEscaper = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// escapeLike is the LIKE pattern matching exactly s.
func escapeLike(s string) string { return likeEscaper.Replace(s) }

// recogniseEquality records `field == literal` or `field != literal`, in either
// operand order, or — when negated — the complement: `!(f == "x")` is
// `f != "x"` and `!(f != "x")` is `f == "x"`. A string equality becomes a value
// set and an inequality an exclusion; a bool one of either becomes the value the
// field must hold.
func (p *Pushdown) recogniseEquality(c celast.CallExpr, schema *Schema, negated bool) {
	// CEL does not normalise operand order, so `state == "X"` and
	// `"X" == state` are different ASTs for the same predicate.
	args := c.Args()
	if len(args) != 2 {
		return
	}
	equal := (c.FunctionName() == "_==_") != negated
	if equal && (p.recogniseMapEntry(args[0], args[1], schema) || p.recogniseMapEntry(args[1], args[0], schema)) {
		return
	}
	field, lit, ok := identAndLiteral(args[0], args[1])
	if !ok {
		return
	}
	switch fieldType(schema, field) {
	case typeString:
		s, ok := lit.(string)
		if !ok {
			return
		}
		if equal {
			p.setValues(field, []string{s})
			return
		}
		p.exclude(field, escapeLike(s))
	case typeBool:
		b, ok := lit.(bool)
		if !ok {
			return
		}
		p.setBool(field, b == equal)
	case typeInt:
		// `f != n` has no range; its negation `f == n` is both bounds.
		n, ok := lit.(int64)
		if !ok || !equal {
			return
		}
		setFirstValue(&p.IntGTE, field, n)
		setFirstValue(&p.IntLTE, field, n)
	default:
	}
}

// recogniseBound records a timestamp or int range, or — when negated — its
// complement: `!(f >= t)` is `f < t`, pushed as `f <= t` like any strict
// bound. Either operand order: `created_at >= t` and `t <= created_at` are the
// same predicate, so a literal on the left flips the comparison rather than
// being rejected.
func (p *Pushdown) recogniseBound(c celast.CallExpr, schema *Schema, negated bool) {
	args := c.Args()
	if len(args) != 2 {
		return
	}
	lowerFor := func(flipped bool) bool {
		return strings.HasPrefix(c.FunctionName(), "_>") != flipped != negated
	}
	if field, ts, flipped, ok := identAndTimestamp(args[0], args[1]); ok && fieldType(schema, field) == typeTimestamp {
		if lowerFor(flipped) {
			setFirstValue(&p.TimeGTE, field, ts)
			return
		}
		setFirstValue(&p.TimeLTE, field, ts)
		return
	}
	if field, n, flipped, ok := identAndInt(args[0], args[1]); ok && fieldType(schema, field) == typeInt {
		// A strict comparison, after any negation: `!(f >= n)` is `f < n`.
		strict := !strings.HasSuffix(c.FunctionName(), "=_") != negated
		if lowerFor(flipped) {
			if strict && n < math.MaxInt64 {
				n++
			}
			setFirstValue(&p.IntGTE, field, n)
			return
		}
		if strict && n > math.MinInt64 {
			n--
		}
		setFirstValue(&p.IntLTE, field, n)
	}
}

// recogniseMapEntry records `field["k"] == "v"` when entry is an entry of a
// string map and literal is a string literal, reporting whether it did.
func (p *Pushdown) recogniseMapEntry(entry, literal celast.Expr, schema *Schema) bool {
	field, key, ok := mapEntry(entry)
	if !ok || fieldType(schema, field) != typeStringMap {
		return false
	}
	value, ok := stringLiteral(literal)
	// An absent key reads as "" (see stringMap), so `m["k"] == ""` holds for
	// a row lacking the key, which containment of {"k": ""} would drop. The
	// entry is still recognised, so the equality is not tried as a column.
	if !ok || value == "" {
		return ok
	}
	if p.MapEq == nil {
		p.MapEq = map[string]map[string]string{}
	}
	entries := p.MapEq[field]
	setFirst(&entries, key, value)
	p.MapEq[field] = entries
	return true
}

// A bare identifier is a predicate too: `enabled` means `enabled == true`.
// Only reachable through the `&&` walk, where the operand is a leaf.
func (p *Pushdown) recogniseIdent(e celast.Expr, schema *Schema) {
	field, ok := identName(e)
	if !ok || fieldType(schema, field) != typeBool {
		return
	}
	p.setBool(field, true)
}

// recogniseDisjunction pushes `a || b || …` only when every operand is an
// equality or an `in` on the SAME string field: the union of their values is
// then exactly the set the field must take. Anything else in the chain — a
// second field, a prefix, a function — and the disjunction is left to the CEL
// pass whole, since narrowing on one branch would drop rows another accepts.
func (p *Pushdown) recogniseDisjunction(e celast.Expr, schema *Schema) {
	var field string
	var values []string
	seen := map[string]bool{}
	var collect func(celast.Expr) bool
	collect = func(e celast.Expr) bool {
		if e == nil || e.Kind() != celast.CallKind {
			return false
		}
		c := e.AsCall()
		if c.FunctionName() == "_||_" {
			for _, a := range c.Args() {
				if !collect(a) {
					return false
				}
			}
			return true
		}
		f, vals, ok := equalityValues(c, schema)
		if !ok || (field != "" && f != field) {
			return false
		}
		field = f
		for _, v := range vals {
			if !seen[v] {
				seen[v] = true
				values = append(values, v)
			}
		}
		return true
	}
	if collect(e) {
		p.setValues(field, values)
	}
}

// equalityValues reads `field == "x"` (either operand order) or
// `field in ["x", …]` over a string-typed field.
func equalityValues(c celast.CallExpr, schema *Schema) (string, []string, bool) {
	switch c.FunctionName() {
	case "_==_":
		args := c.Args()
		if len(args) != 2 {
			return "", nil, false
		}
		field, lit, ok := identAndLiteral(args[0], args[1])
		if !ok || fieldType(schema, field) != typeString {
			return "", nil, false
		}
		s, ok := lit.(string)
		if !ok {
			return "", nil, false
		}
		return field, []string{s}, true
	case "@in":
		return inValues(c, schema)
	}
	return "", nil, false
}

// inValues reads `field in ["x", …]` over a string-typed field. An empty list
// is not pushed: it matches nothing, which the CEL pass reports on its own.
func inValues(c celast.CallExpr, schema *Schema) (string, []string, bool) {
	args := c.Args()
	if len(args) != 2 {
		return "", nil, false
	}
	field, ok := identName(args[0])
	if !ok || fieldType(schema, field) != typeString {
		return "", nil, false
	}
	if args[1] == nil || args[1].Kind() != celast.ListKind {
		return "", nil, false
	}
	elems := args[1].AsList().Elements()
	if len(elems) == 0 {
		return "", nil, false
	}
	values := make([]string, 0, len(elems))
	for _, el := range elems {
		v, ok := stringLiteral(el)
		if !ok {
			return "", nil, false
		}
		values = append(values, v)
	}
	return field, values, true
}

// setValues records the values a field must take. Two such constraints on one
// field both hold only on their intersection; keeping the first in place keeps
// the pushdown a superset of the predicate's rows, which is all the contract
// requires.
func (p *Pushdown) setValues(field string, values []string) {
	if p.In == nil {
		p.In = map[string][]string{}
	}
	if _, seen := p.In[field]; seen {
		return
	}
	p.In[field] = values
}

func (p *Pushdown) setBool(field string, v bool) {
	if p.BoolEq == nil {
		p.BoolEq = map[string]bool{}
	}
	if _, seen := p.BoolEq[field]; seen {
		return
	}
	p.BoolEq[field] = v
}

// exclude records patterns a field's value must match none of, keeping every
// one: see Pushdown.Exclude.
func (p *Pushdown) exclude(field string, patterns ...string) {
	if p.Exclude == nil {
		p.Exclude = map[string][]string{}
	}
	for _, pat := range patterns {
		if !slices.Contains(p.Exclude[field], pat) {
			p.Exclude[field] = append(p.Exclude[field], pat)
		}
	}
}

func (p *Pushdown) setOnce(m *map[string]string, field, lit string) {
	if *m == nil {
		*m = map[string]string{}
	}
	if _, seen := (*m)[field]; seen {
		return
	}
	(*m)[field] = lit
}

// setFirstValue records the FIRST bound seen for a field. A second one on the
// same side is dropped rather than merged: `a >= X && a >= Y` is expressible as
// the tighter of the two, but silently choosing it makes the pushdown's answer
// depend on conjunct order, and the in-memory pass applies both anyway.
func setFirstValue[V any](m *map[string]V, field string, v V) {
	if *m == nil {
		*m = map[string]V{}
	}
	if _, dup := (*m)[field]; dup {
		return
	}
	(*m)[field] = v
}

// TimeHint returns the inclusive bounds pushed down for a timestamp field.
// Either may be nil, meaning unbounded on that side.
func (p Pushdown) TimeHint(field string) (gte *time.Time, lte *time.Time) {
	if v, ok := p.TimeGTE[field]; ok {
		t := v
		gte = &t
	}
	if v, ok := p.TimeLTE[field]; ok {
		t := v
		lte = &t
	}
	return gte, lte
}

// IntHint returns the inclusive bounds pushed down for an int field. Either
// may be nil, meaning unbounded on that side.
func (p Pushdown) IntHint(field string) (gte, lte *int64) {
	if v, ok := p.IntGTE[field]; ok {
		gte = &v
	}
	if v, ok := p.IntLTE[field]; ok {
		lte = &v
	}
	return gte, lte
}

// StringHint returns the SQL narrowing hints for one text column: the values
// it must take and a LIKE pattern, either of which may be nil.
//
// A literal carrying LIKE metacharacters (%, _, \) is dropped rather than
// escaped: the authoritative CEL pass still runs, so a dropped hint only
// widens the scan, and an unescaped one would silently widen it anyway while
// looking precise.
func (p Pushdown) StringHint(field string) (in []string, like *string) {
	in = p.In[field]
	if v, ok := p.Prefix[field]; ok && likeSafe(v) {
		pat := v + "%"
		like = &pat
	} else if v, ok := p.Contains[field]; ok && likeSafe(v) {
		pat := "%" + v + "%"
		like = &pat
	} else if v, ok := p.Suffix[field]; ok && likeSafe(v) {
		// One pattern per column: "p%s" for a prefix and a suffix together
		// would reject a value where the two overlap.
		pat := "%" + v
		like = &pat
	}
	return in, like
}

// PatternLiterals returns the raw startsWith, contains and endsWith literals
// pushed for one text column, any of which may be "". Unlike StringHint it
// keeps them apart and unescaped, for a query that takes each on its own and
// escapes them itself.
func (p Pushdown) PatternLiterals(field string) (prefix, contains, suffix string) {
	return p.Prefix[field], p.Contains[field], p.Suffix[field]
}

// LikePatterns returns, escaped, the LIKE patterns one text column must
// match: one each for the startsWith, contains and endsWith literals pushed
// for it, for a query that applies every one (LIKE ALL). Nil when none was;
// an empty literal is left out, since every value matches it.
func (p Pushdown) LikePatterns(field string) []string {
	var out []string
	for fn, lit := range map[string]string{fnStartsWith: p.Prefix[field], fnContains: p.Contains[field], fnEndsWith: p.Suffix[field]} {
		if lit != "" {
			out = append(out, likePattern(fn, escapeLike(lit)))
		}
	}
	slices.Sort(out)
	return out
}

// ExcludeHint returns the LIKE patterns one text column must match none of,
// to be compared against coalesce(col, ”) — see Pushdown.Exclude. Nil when
// none was pushed.
func (p Pushdown) ExcludeHint(field string) []string {
	return slices.Clone(p.Exclude[field])
}

// BoolHint returns the SQL narrowing hint for one boolean column.
func (p Pushdown) BoolHint(field string) *bool {
	if v, ok := p.BoolEq[field]; ok {
		return &v
	}
	return nil
}

// MapContainsHint returns the JSON object a string map's column must contain,
// holding every entry pushed for it; nil when none was.
func (p Pushdown) MapContainsHint(field string) []byte {
	entries := p.MapEq[field]
	if len(entries) == 0 {
		return nil
	}
	// A map of strings always marshals; the error is unreachable.
	out, err := json.Marshal(entries)
	if err != nil {
		return nil
	}
	return out
}

func likeSafe(s string) bool {
	return s != "" && !strings.ContainsAny(s, `%_\`)
}

type celFieldType int

const (
	typeOther celFieldType = iota
	typeString
	typeBool
	typeTimestamp
	typeInt
	typeStringMap
)

// stringMapType is the CEL type of a map field a jsonb column answers.
var stringMapType = cel.MapType(cel.StringType, cel.StringType)

func fieldType(schema *Schema, field string) celFieldType {
	t, ok := schema.vars[field]
	if !ok {
		return typeOther
	}
	switch t {
	case cel.StringType:
		return typeString
	case cel.BoolType:
		return typeBool
	case cel.TimestampType:
		return typeTimestamp
	case cel.IntType:
		return typeInt
	default:
		if t.IsExactType(stringMapType) {
			return typeStringMap
		}
		return typeOther
	}
}

// identAndLiteral accepts an equality's operands in either order and returns
// the field name with the literal's Go value.
func identAndLiteral(a, b celast.Expr) (string, any, bool) {
	if name, ok := identName(a); ok {
		if v, ok := literalValue(b); ok {
			return name, v, true
		}
	}
	if name, ok := identName(b); ok {
		if v, ok := literalValue(a); ok {
			return name, v, true
		}
	}
	return "", nil, false
}

// identAndTimestamp accepts a comparison's operands in either order. flipped
// reports that the field was on the RIGHT, which reverses the comparison's
// direction for the caller.
func identAndTimestamp(a, b celast.Expr) (field string, ts time.Time, flipped bool, ok bool) {
	if name, isIdent := identName(a); isIdent {
		if t, isTS := timestampLiteral(b); isTS {
			return name, t, false, true
		}
	}
	if name, isIdent := identName(b); isIdent {
		if t, isTS := timestampLiteral(a); isTS {
			return name, t, true, true
		}
	}
	return "", time.Time{}, false, false
}

// identAndInt accepts a comparison of a field with an int literal in either
// order; flipped reports the field on the right.
func identAndInt(a, b celast.Expr) (field string, n int64, flipped bool, ok bool) {
	if name, isIdent := identName(a); isIdent {
		if v, isInt := intLiteral(b); isInt {
			return name, v, false, true
		}
	}
	if name, isIdent := identName(b); isIdent {
		if v, isInt := intLiteral(a); isInt {
			return name, v, true, true
		}
	}
	return "", 0, false, false
}

func literalValue(e celast.Expr) (any, bool) {
	if e == nil || e.Kind() != celast.LiteralKind {
		return nil, false
	}
	return e.AsLiteral().Value(), true
}

// mutate4go-manifest-begin
// {"version":1,"tested_at":"2026-12-03T10:14:05+02:00","module_hash":"209d284bd521043d8c3a105e365ca67c45952ebc8f2c9cb80bca83b37c0358e4","functions":[{"id":"func/ExtractPushdown","name":"ExtractPushdown","line":74,"end_line":89,"hash":"fb58930d3033dbb5b5ad2d291b716ecbfa508f03eb7a7af3386980f3aa26f30c"},{"id":"func/Pushdown.walk","name":"Pushdown.walk","line":91,"end_line":117,"hash":"55a9b75bf448f460d13540c821aada92d8c86e677cba9f5cafe1321919565081"},{"id":"func/Pushdown.walkNegated","name":"Pushdown.walkNegated","line":123,"end_line":165,"hash":"719f767197030da808443464b079e1ecb4471ba8366c3dd1fc4d0a906d72f7f6"},{"id":"func/Pushdown.recognise","name":"Pushdown.recognise","line":167,"end_line":194,"hash":"a65e3b23565bdf2e0d5288e976814ccee5f47a7dabe1bc6a56512b403c392338"},{"id":"func/patternOperand","name":"patternOperand","line":204,"end_line":215,"hash":"043ce3fc51d6a48fa3de3a32adecd72ba265827b67e697059f9455b418752a7c"},{"id":"func/likePattern","name":"likePattern","line":219,"end_line":228,"hash":"445126cd86c9925895be634c948f7879b6da8f981010c161ee86c470ef4dc59f"},{"id":"func/escapeLike","name":"escapeLike","line":234,"end_line":234,"hash":"63e0d72a14a454848d143ed3046e54cfe4bc0fbd5f6c6d97c1c388a280132b4c"},{"id":"func/Pushdown.recogniseEquality","name":"Pushdown.recogniseEquality","line":241,"end_line":275,"hash":"96b55a765d2584a155b74f463679bc9209e8d5c6b2bf9bd2e6b71f6e7a97abb9"},{"id":"func/Pushdown.recogniseBound","name":"Pushdown.recogniseBound","line":282,"end_line":297,"hash":"3048884d9da4877efd6a30383837277ca259bd6e74cc70c2b1aba6f19c6648d2"},{"id":"func/Pushdown.recogniseMapEntry","name":"Pushdown.recogniseMapEntry","line":301,"end_line":320,"hash":"7e41d3a49f6b3e278c7eca7f9601be12967bbb0e1436acdeb6b131cdc25fb837"},{"id":"func/Pushdown.recogniseIdent","name":"Pushdown.recogniseIdent","line":324,"end_line":330,"hash":"ac8a412b32dbd4853b2a1911420394caf5e82f2e23439c2bb18bf75cf557b98c"},{"id":"func/Pushdown.recogniseDisjunction","name":"Pushdown.recogniseDisjunction","line":337,"end_line":371,"hash":"fe87310089803632ebde521cd1b1a2914a7c65a6b3338271ec50b053970e9e65"},{"id":"func/equalityValues","name":"equalityValues","line":375,"end_line":395,"hash":"768c4ba310bb8304f114172cdfbe549e8ec3ba1e3fa26fb02e228f2f52d6e9ef"},{"id":"func/inValues","name":"inValues","line":399,"end_line":424,"hash":"64d6107efb1ee33600e914f2913a6c77adfe6226289890d3a20b0363c2911f72"},{"id":"func/Pushdown.setValues","name":"Pushdown.setValues","line":430,"end_line":438,"hash":"742e420361732a92fe0686a9c6bcc534cbae286958fc9ba6e1a8a0a41cafb297"},{"id":"func/Pushdown.setBool","name":"Pushdown.setBool","line":440,"end_line":448,"hash":"bf3f9a611904ff69ce849214d633063133a96243aa940181253f054827d0d0d4"},{"id":"func/Pushdown.exclude","name":"Pushdown.exclude","line":452,"end_line":461,"hash":"7e9b4e17ea584ac95c8d06bd7b3a1805fcc3ef4b8947255fdeb46449aac65484"},{"id":"func/Pushdown.setOnce","name":"Pushdown.setOnce","line":463,"end_line":471,"hash":"a64655dff2fd263d0f419e0cab711f18b3df1ecf36d5969b8bb2d7185e62a478"},{"id":"func/setTime","name":"setTime","line":484,"end_line":492,"hash":"616e6391c6badb94fbcc419fdc1dfe3e37a7220b400789acf7b88df380a2bff8"},{"id":"func/Pushdown.TimeHint","name":"Pushdown.TimeHint","line":496,"end_line":506,"hash":"3f41341b1dbcd5bfa022245ef83a36981aa54918436d520dd98c02c090021b89"},{"id":"func/Pushdown.StringHint","name":"Pushdown.StringHint","line":508,"end_line":523,"hash":"defdfe3bc9ff371b946a8718d88c2919dd37d8303fc6064e19eb98406627163e"},{"id":"func/Pushdown.ExcludeHint","name":"Pushdown.ExcludeHint","line":528,"end_line":530,"hash":"6d0e48ad01625ca05cc0d57785109dc2cac67d880074408b1c3eb733eccdb960"},{"id":"func/Pushdown.BoolHint","name":"Pushdown.BoolHint","line":533,"end_line":538,"hash":"832cf829d0e357ce6edcc8f56b45e4c03ffe41fa91f2e557664f7c429bfa0cfc"},{"id":"func/Pushdown.MapContainsHint","name":"Pushdown.MapContainsHint","line":542,"end_line":553,"hash":"a75f9943f38f82cb3ae7384512683f91eafa2bd72f7a20af2f3f25a7278f09f2"},{"id":"func/likeSafe","name":"likeSafe","line":555,"end_line":557,"hash":"b1f0e0f51ab68ac97d2d9086cf35d81f22407b21865a3b520df69c61a7e82579"},{"id":"func/fieldType","name":"fieldType","line":572,"end_line":590,"hash":"a35842a313d29d78ac6d5e059b56bee116eeb36142bdfce3da8bf390dd6d1197"},{"id":"func/identAndLiteral","name":"identAndLiteral","line":594,"end_line":606,"hash":"8d52f7f5d6520f10328fbb07993964e9443942c6902670a5998bc8134466ed75"},{"id":"func/identAndTimestamp","name":"identAndTimestamp","line":611,"end_line":623,"hash":"e15bba39f2967f645a993a458d8437907222315673ea0a832b58aff6ad8d01ab"},{"id":"func/literalValue","name":"literalValue","line":625,"end_line":630,"hash":"7021e217bc07df83d5c9ff499dc0108983eed7292586aa77cd1b03f4f5b977d7"}]}
// mutate4go-manifest-end
