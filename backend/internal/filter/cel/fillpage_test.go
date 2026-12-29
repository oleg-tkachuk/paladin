package cel

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"connectrpc.com/connect/v2"
)

var errFetch = errors.New("fetch failed")

// table is a store of rows read by offset, as an adapter reads a page: the
// next cursor is set whenever the page came back full.
type table struct {
	rows  []row
	reads []int32
}

// tableDefaultSize is the page size a table takes for zero.
const tableDefaultSize = 4

func (s *table) fetch(size int32, after int) ([]row, int, error) {
	s.reads = append(s.reads, size)
	if size == 0 {
		size = tableDefaultSize
	}
	end := min(after+int(size), len(s.rows))
	page := slices.Clone(s.rows[after:end])
	if len(page) < int(size) {
		return page, 0, nil
	}
	return page, end, nil
}

// numbered is n rows, every step-th named "hit-…".
func numbered(n, step int) []row {
	rows := make([]row, n)
	for i := range rows {
		rows[i].Slug = fmt.Sprintf("miss-%d", i)
		if i%step == step-1 {
			rows[i].Slug = fmt.Sprintf("hit-%d", i)
		}
	}
	return rows
}

const hits = `slug.startsWith("hit")`

func TestFillPageFillsThePage(t *testing.T) {
	t.Parallel()
	for _, size := range []int32{0, 1, 3, 4, 50} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			t.Parallel()
			store := &table{rows: numbered(40, 3)}
			var got []string
			for after, first := 0, true; first || after != 0; first = false {
				page, next, err := FillPage(NewEvaluator(), TenantSchema, hits, size, after, store.fetch, rowMap)
				if err != nil {
					t.Fatal(err)
				}
				want := int(size)
				if size == 0 {
					want = tableDefaultSize
				}
				if len(page) > want || (next != 0 && len(page) < want) {
					t.Errorf("page of %d rows with next %d, want %d", len(page), next, want)
				}
				for _, r := range page {
					got = append(got, r.Slug)
				}
				after = next
			}
			var want []string
			for _, r := range store.rows {
				if r.Slug[:3] == "hit" {
					want = append(want, r.Slug)
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("paged to %v, want each match once, in order: %v", got, want)
			}
		})
	}
}

// A filter that matches nothing stops after maxFills reads and hands back
// where to go on, rather than reading the whole table for one answer.
func TestFillPageStopsLooking(t *testing.T) {
	t.Parallel()
	store := &table{rows: numbered(1000, 2000)}
	page, next, err := FillPage(NewEvaluator(), TenantSchema, hits, 10, 0, store.fetch, rowMap)
	if err != nil || len(page) != 0 {
		t.Fatalf("page %v, err %v", page, err)
	}
	if len(store.reads) != maxFills || next != maxFills*10 {
		t.Errorf("%d reads, next %d; want %d and %d", len(store.reads), next, maxFills, maxFills*10)
	}
}

func TestFillPageWithoutAFilterReadsOnce(t *testing.T) {
	t.Parallel()
	store := &table{rows: numbered(20, 3)}
	page, next, err := FillPage(NewEvaluator(), TenantSchema, "", 5, 5, store.fetch, rowMap)
	if err != nil || len(page) != 5 || next != 10 || len(store.reads) != 1 {
		t.Errorf("page of %d, next %d, %d reads, err %v", len(page), next, len(store.reads), err)
	}
}

func TestFillPageErrors(t *testing.T) {
	t.Parallel()
	store := &table{rows: numbered(5, 2)}
	if _, _, err := FillPage(NewEvaluator(), TenantSchema, `nope == 1`, 5, 0, store.fetch, rowMap); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("bad filter: %v, want InvalidArgument", err)
	}
	failing := func(int32, int) ([]row, int, error) { return nil, 0, errFetch }
	if _, _, err := FillPage(NewEvaluator(), TenantSchema, hits, 5, 0, failing, rowMap); !errors.Is(err, errFetch) {
		t.Errorf("fetch error: %v, want it as it is", err)
	}
}
