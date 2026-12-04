package batchh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
)

// batchCall is one of the four batches, run over a selection.
type batchCall struct {
	name  string
	state string
	run   func(h *Handler, ctx context.Context, ids []uuid.UUID, filter string) (uuid.UUID, error)
}

var batchCalls = []batchCall{
	{"delete", "AVAILABLE", func(h *Handler, ctx context.Context, ids []uuid.UUID, filter string) (uuid.UUID, error) {
		return h.BatchDelete(ctx, BatchDeleteArgs{Collection: "docs", ObjectIDs: ids, Filter: filter})
	}},
	{"copy", "AVAILABLE", func(h *Handler, ctx context.Context, ids []uuid.UUID, filter string) (uuid.UUID, error) {
		return h.BatchCopy(ctx, BatchCopyArgs{SrcCollection: "docs", DstCollection: "other", ObjectIDs: ids, Filter: filter})
	}},
	{"tags", "AVAILABLE", func(h *Handler, ctx context.Context, ids []uuid.UUID, filter string) (uuid.UUID, error) {
		return h.BatchUpdateTags(ctx, BatchUpdateTagsArgs{Collection: "docs", ObjectIDs: ids, Filter: filter, Tags: map[string]string{"k": "v"}})
	}},
	{"restore", "DELETED", func(h *Handler, ctx context.Context, ids []uuid.UUID, filter string) (uuid.UUID, error) {
		return h.BatchRestoreObjects(ctx, BatchRestoreObjectsArgs{Collection: "docs", ObjectIDs: ids, Filter: filter})
	}},
}

// A filter is expanded when the batch is accepted, across every page the
// store has, into the ids the operation records; it reads the batch's
// collection, in the one state the batch acts on.
func TestFilterSelectionExpandsIntoTheOperationsIDs(t *testing.T) {
	for _, call := range batchCalls {
		t.Run(call.name, func(t *testing.T) {
			a, b, c := object("docs", "a"), object("docs", "b"), object("docs", "c")
			objs := &fakeObjects{pages: [][]objecth.Object{{a, b}, {}, {c}}}
			sub := &fakeSubmitter{id: uuid.New()}
			h := NewHandler(sub, allowAll(), fakeBuckets{}, objs)
			if _, err := call.run(h, authedCtx(uuid.New()), nil, `key.startsWith("x")`); err != nil {
				t.Fatalf("submit: %v", err)
			}
			if len(objs.listed) != len(objs.pages) {
				t.Fatalf("read %d pages, want %d", len(objs.listed), len(objs.pages))
			}
			want := fmt.Sprintf(`(key.startsWith("x")) && state == %q`, call.state)
			for _, args := range objs.listed {
				if args.Collection != "docs" || args.Filter != want || args.CompiledCEL == nil {
					t.Fatalf("read collection %q filter %q (compiled %v), want docs and %q",
						args.Collection, args.Filter, args.CompiledCEL != nil, want)
				}
			}
			var md struct {
				ObjectIDs []uuid.UUID
				Filter    string
			}
			if err := json.Unmarshal(sub.lastMeta, &md); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(md.ObjectIDs, idsOf(a, b, c)) || md.Filter != `key.startsWith("x")` {
				t.Fatalf("recorded %v and filter %q, want every page's ids and the caller's filter", md.ObjectIDs, md.Filter)
			}
		})
	}
}

func TestFilterSelectionRefusals(t *testing.T) {
	tooMany := make([]objecth.Object, maxBatchSize+1)
	for i := range tooMany {
		tooMany[i] = object("docs", fmt.Sprint(i))
	}
	for _, call := range batchCalls {
		for _, tc := range []struct {
			name     string
			ids      []uuid.UUID
			filter   string
			objs     *fakeObjects
			az       *fakeAuthorizer
			want     connect.Code
			wantRead bool
		}{
			{name: "names and filter", ids: []uuid.UUID{uuid.New()}, filter: `true`, objs: &fakeObjects{}, az: allowAll(),
				want: connect.CodeInvalidArgument},
			{name: "filter does not compile", filter: `key ==`, objs: &fakeObjects{}, az: allowAll(),
				want: connect.CodeInvalidArgument},
			{name: "filter selects nothing", filter: `true`, objs: &fakeObjects{}, az: allowAll(),
				want: connect.CodeInvalidArgument, wantRead: true},
			{name: "filter selects too many", filter: `true`, objs: &fakeObjects{pages: [][]objecth.Object{tooMany}}, az: allowAll(),
				want: connect.CodeInvalidArgument, wantRead: true},
			{name: "store fails", filter: `true`, objs: &fakeObjects{listErr: errors.New("boom")}, az: allowAll(),
				want: connect.CodeInternal, wantRead: true},
			// An unauthorized caller gets no scan.
			{name: "not authorized", filter: `true`, objs: &fakeObjects{pages: [][]objecth.Object{{object("docs", "a")}}},
				az:   &fakeAuthorizer{fn: func(cedar.Action) (cedar.Decision, error) { return cedar.DecisionDeny, nil }},
				want: connect.CodePermissionDenied},
		} {
			t.Run(call.name+"/"+tc.name, func(t *testing.T) {
				sub := &fakeSubmitter{id: uuid.New()}
				h := NewHandler(sub, tc.az, fakeBuckets{}, tc.objs)
				_, err := call.run(h, authedCtx(uuid.New()), tc.ids, tc.filter)
				wantCode(t, err, tc.want)
				if read := len(tc.objs.listed) > 0; read != tc.wantRead {
					t.Fatalf("store read %v, want %v", read, tc.wantRead)
				}
				if sub.called {
					t.Fatal("a refused batch was submitted")
				}
			})
		}
	}
}
