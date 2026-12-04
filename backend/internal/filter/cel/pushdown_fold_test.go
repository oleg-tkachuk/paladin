package cel

import (
	"testing"
	"time"
)

// Constant subexpressions are folded the way CEL evaluates them, so a bound
// written as arithmetic pushes as its value. One CEL could not evaluate —
// overflow, division by zero — is left unfolded and pushes nothing: the
// authoritative pass reports it, and the query must not guess.
func TestConstantArithmeticFoldsIntoBounds(t *testing.T) {
	none := intBounds{}
	for expr, want := range map[string]intBounds{
		`size_bytes >= 10 * 1024`:                      {gte: 10240, hasGTE: true},
		`size_bytes <= 1024 * 1024 - 1`:                {lte: 1048575, hasLTE: true},
		`size_bytes < (2 + 3) * 4`:                     {lte: 19, hasLTE: true},
		`size_bytes >= 7 / 2`:                          {gte: 3, hasGTE: true},
		`size_bytes >= -7 / 2`:                         {gte: -3, hasGTE: true},
		`size_bytes >= -7 % 3`:                         {gte: -1, hasGTE: true},
		`size_bytes == 2 * 3`:                          {gte: 6, lte: 6, hasGTE: true, hasLTE: true},
		`2 * 512 < size_bytes`:                         {gte: 1025, hasGTE: true},
		`size_bytes >= -(3 - 5)`:                       {gte: 2, hasGTE: true},
		`size_bytes > 9223372036854775807 + 1`:         none,
		`size_bytes > -9223372036854775807 - 2`:        none,
		`size_bytes > 4611686018427387904 * 2`:         none,
		`size_bytes > 1 / 0`:                           none,
		`size_bytes > 1 % 0`:                           none,
		`size_bytes > (-9223372036854775807 - 1) / -1`: none,
		`size_bytes > (-9223372036854775807 - 1) % -1`: none,
		`size_bytes > -(-9223372036854775807 - 1)`:     none,
	} {
		pd, err := ExtractPushdown(ObjectSchema, expr)
		if err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
		if got := boundsOf(pd, "size_bytes"); got != want {
			t.Errorf("%s: %+v, want %+v", expr, got, want)
		}
	}
}

func TestConstantTimestampArithmeticFoldsIntoBounds(t *testing.T) {
	pd, err := ExtractPushdown(ObjectSchema,
		`created_at >= timestamp("2026-01-01T00:00:00Z") + duration("1h")`)
	if err != nil {
		t.Fatal(err)
	}
	lo, _ := pd.TimeHint("created_at")
	want := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
	if lo == nil || !lo.Equal(want) {
		t.Fatalf("created_at >= %v, want %v", lo, want)
	}
}

func TestConstantFoldingAppliesToEveryBranch(t *testing.T) {
	branches, err := ExtractPushdownBranches(ObjectSchema,
		`size_bytes >= 2 * 1024 || size_bytes <= 10 - 1`)
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 2 {
		t.Fatalf("%d branches, want 2", len(branches))
	}
	if got := boundsOf(branches[0], "size_bytes"); got != (intBounds{gte: 2048, hasGTE: true}) {
		t.Errorf("first branch %+v", got)
	}
	if got := boundsOf(branches[1], "size_bytes"); got != (intBounds{lte: 9, hasLTE: true}) {
		t.Errorf("second branch %+v", got)
	}
}

// A filter that does not type-check is walked unfolded, as before folding:
// its well-typed conjuncts still push, its arithmetic does not.
func TestAFilterThatDoesNotTypeCheckIsWalkedUnfolded(t *testing.T) {
	pd, err := ExtractPushdown(ObjectSchema, `size_bytes >= 10 && key == 1 && size_bytes <= 2 * 3`)
	if err != nil {
		t.Fatal(err)
	}
	if got := boundsOf(pd, "size_bytes"); got != (intBounds{gte: 10, hasGTE: true}) {
		t.Fatalf("%+v, want only the literal bound", got)
	}
}

// A comprehension is not folded, constant or not: the optimizer has no cost
// limit, and nested macros over constant lists would hold the request.
func TestAComprehensionIsNotFolded(t *testing.T) {
	pd, err := ExtractPushdown(ObjectSchema,
		`size_bytes >= [1, 2].map(x, x * 512)[1] && size_bytes <= 2 * 1024`)
	if err != nil {
		t.Fatal(err)
	}
	if got := boundsOf(pd, "size_bytes"); got != (intBounds{}) {
		t.Fatalf("%+v, want nothing folded", got)
	}
}
