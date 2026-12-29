package cel

import (
	"fmt"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
)

// maxFills bounds how many pages FillPage reads for one answer, so a filter
// that matches almost nothing costs a bounded scan rather than the table.
const maxFills = 20

// FillPage reads one page of the rows expr matches. fetch reads at most size
// rows after a cursor and says where the next ones start, the zero C when
// there are none; every read after the first asks for only the rows still
// missing, so its cursor is exactly where the answer ends and no row is
// skipped or repeated.
//
// The page is short only when the rows ran out, and then the cursor is zero,
// or after maxFills reads, and then the caller goes on from the cursor.
//
// A page size fetch replaces with its own — zero, or one over its maximum —
// is taken from the first page it returns. A bad expression is
// InvalidArgument; an error of fetch is returned as it is.
func FillPage[T any, C comparable](
	e *Evaluator, schema *Schema, expr string, size int32, after C,
	fetch func(size int32, after C) ([]T, C, error), row func(T) map[string]any,
) ([]T, C, error) {
	var end C
	page, next, err := fetch(size, after)
	if err != nil {
		return nil, end, err
	}
	want := len(page)
	out, err := filterOrRefuse(e, schema, expr, page, row)
	if err != nil {
		return nil, end, err
	}
	for reads := 1; next != end && len(out) < want && reads < maxFills; reads++ {
		page, next, err = fetch(int32(want-len(out)), next)
		if err != nil {
			return nil, end, err
		}
		page, err = filterOrRefuse(e, schema, expr, page, row)
		if err != nil {
			return nil, end, err
		}
		out = append(out, page...)
	}
	return out, next, nil
}

// filterOrRefuse is FilterPage with a bad expression answered as the caller's
// mistake.
func filterOrRefuse[T any](e *Evaluator, schema *Schema, expr string, page []T, row func(T) map[string]any) ([]T, error) {
	out, err := FilterPage(e, schema, expr, page, row)
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("filter: %w", err))
	}
	return out, nil
}
