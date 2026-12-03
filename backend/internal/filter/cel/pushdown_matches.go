package cel

import (
	"regexp/syntax"

	celast "cel.dev/cel-go/common/ast"
)

// fnMatches is CEL's regular-expression test, called as s.matches(re) or
// matches(s, re). cel-go runs it with Go's regexp, which is RE2: unanchored,
// so the text holds a match anywhere unless the pattern anchors it.
//
// The pattern itself never reaches SQL — Postgres regular expressions are not
// RE2, and a pattern the two read differently would drop rows. What does is a
// literal every match must carry, read from the parsed pattern: a run of the
// top-level sequence is in every match, so the text contains it; one right
// after `^` (start of text) is a prefix, one right before `$` (end of text) a
// suffix. Those go into the slots startsWith, contains and endsWith fill.
const fnMatches = "matches"

// recogniseMatches records the literals a `matches` over a string field
// demands, reporting whether c was such a call.
func (p *Pushdown) recogniseMatches(c celast.CallExpr, schema *Schema) bool {
	if c.FunctionName() != fnMatches {
		return false
	}
	field, pattern, ok := matchesOperands(c, schema)
	if !ok {
		return true
	}
	prefix, contains, suffix := requiredLiterals(pattern)
	if prefix != "" {
		p.setOnce(&p.Prefix, field, prefix)
	}
	if contains != "" {
		p.setOnce(&p.Contains, field, contains)
	}
	if suffix != "" {
		p.setOnce(&p.Suffix, field, suffix)
	}
	return true
}

// matchesOperands reads `field.matches("re")` or `matches(field, "re")` over
// a string field.
func matchesOperands(c celast.CallExpr, schema *Schema) (field, pattern string, ok bool) {
	args := c.Args()
	var subject, re celast.Expr
	switch {
	case c.IsMemberFunction() && len(args) == 1:
		subject, re = c.Target(), args[0]
	case !c.IsMemberFunction() && len(args) == 2:
		subject, re = args[0], args[1]
	default:
		return "", "", false
	}
	field, ok = identName(subject)
	if !ok || fieldType(schema, field) != typeString {
		return "", "", false
	}
	pattern, ok = stringLiteral(re)
	return field, pattern, ok
}

// requiredLiterals returns what every match of pattern carries: a prefix of
// the text when the pattern starts at its start, a suffix when it ends at its
// end, and the longest literal run of its top-level sequence. Any may be "".
// A pattern that does not parse, or a literal matched case-insensitively,
// yields nothing: the CEL pass reports the one and decides the other.
func requiredLiterals(pattern string) (prefix, contains, suffix string) {
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return "", "", ""
	}
	re = re.Simplify()
	seq := []*syntax.Regexp{re}
	if re.Op == syntax.OpConcat {
		seq = re.Sub
	}
	// Runs of adjacent literals, each with where it starts and ends in seq: a
	// capture group splits `(report)_` into two nodes the text holds as one.
	var run []rune
	start := 0
	closeRun := func(end int) {
		if len(run) == 0 {
			return
		}
		lit := string(run)
		if len(lit) > len(contains) {
			contains = lit
		}
		if start == 1 && seq[0].Op == syntax.OpBeginText {
			prefix = lit
		}
		if end == len(seq)-1 && seq[end].Op == syntax.OpEndText {
			suffix = lit
		}
		run = nil
	}
	for i, sub := range seq {
		lit, ok := literalOf(sub)
		if !ok {
			closeRun(i)
			continue
		}
		if len(run) == 0 {
			start = i
		}
		run = append(run, lit...)
	}
	closeRun(len(seq))
	return prefix, contains, suffix
}

// literalOf is the text a node matches exactly, through a capture group.
func literalOf(re *syntax.Regexp) ([]rune, bool) {
	if re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	if re.Op != syntax.OpLiteral || re.Flags&syntax.FoldCase != 0 {
		return nil, false
	}
	return re.Rune, true
}
