package cedar

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	cedar "github.com/cedar-policy/cedar-go"
	cedartypes "github.com/cedar-policy/cedar-go/types"
)

// Replay answers recorded requests under the policy stored for a scope and
// under the same policy with a candidate in place of one layer. It compiles
// both itself, outside the authorizer's cache, so a candidate never reaches a
// live decision.
type Replay struct {
	engine            *Engine
	slug              string
	stored, candidate *replaySet
	storedHash        [sha256.Size]byte
}

// ReplayStatement is a policy statement that decided a request.
type ReplayStatement struct {
	// Layer is LayerBuiltin, LayerTenant, LayerBucket or LayerCollection.
	Layer string
	// Line is where the statement starts in the layer's text, from 1.
	Line int
	Text string
	// Error is why the statement did not evaluate, "" when it did.
	Error string
	// Stored: it decided under the stored policy, not under the candidate.
	Stored bool
}

// LayerBuiltin names the layer the platform ships.
const LayerBuiltin = "built-in"

// ReplayResult is what a replay says of one request.
type ReplayResult struct {
	// Before and After are whether the stored policy and the candidate allow
	// it.
	Before, After bool
	// Undetermined: what changes depends on when within the input's calls it
	// is asked, so Before and After are of its first call only.
	Undetermined bool
	// DecidedBy is what a change is down to; empty without one.
	DecidedBy []ReplayStatement
}

// NewReplay prepares the replay of candidate in place of l's layer (LayerTenant,
// LayerBucket or LayerCollection). hash and slug are what Store.Fetch returned
// with l.
func (e *Engine) NewReplay(l Layers, hash []byte, slug, layer, candidate string) (*Replay, error) {
	with := l
	switch layer {
	case LayerTenant:
		with.Tenant = candidate
	case LayerBucket:
		with.Bucket = candidate
	case LayerCollection:
		with.Collection = candidate
	default:
		return nil, fmt.Errorf("cedar: no policy layer %q", layer)
	}
	stored, err := newReplaySet(l)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPolicyUnparseable, err)
	}
	cand, err := newReplaySet(with)
	if err != nil {
		return nil, fmt.Errorf("cedar: candidate: %w", err)
	}
	return &Replay{engine: e, slug: slug, stored: stored, candidate: cand, storedHash: recordedPolicyHash(hash)}, nil
}

// FiltersListings reports whether the candidate reads attributes of single
// objects, so that a listing would leave out those it refuses.
func (r *Replay) FiltersListings() bool { return policyReadsPerObjectResourceAttr(r.candidate.set) }

// Decide answers req, which was asked from req.Context.Now until last.
func (r *Replay) Decide(req *DecisionRequest, last time.Time) ReplayResult {
	before, after := r.stored.decide(r, req), r.candidate.decide(r, req)
	out := ReplayResult{Before: before.allowed, After: after.allowed}
	if (r.stored.readsNow || r.candidate.readsNow) && last.After(req.Context.Now) {
		at := *req
		at.Context.Now = last
		b, a := r.stored.decide(r, &at).allowed, r.candidate.decide(r, &at).allowed
		out.Undetermined = change(b, a) != change(before.allowed, after.allowed)
	}
	if before.allowed == after.allowed {
		return out
	}
	// What decides now. A call nothing permits any more has no such
	// statement: it is down to the permit that no longer matches.
	out.DecidedBy = r.candidate.statements(after, false)
	if after.allowed || len(out.DecidedBy) == 0 {
		out.DecidedBy = append(out.DecidedBy, r.stored.statements(before, true)...)
	}
	return out
}

// SamePolicy reports whether hash (RecordedDecision.PolicyHash) is of the
// policy stored now, so that Before must be what the authorizer answered.
func (r *Replay) SamePolicy(hash [sha256.Size]byte) bool { return hash == r.storedHash }

// change is -1 for newly denied, 1 for newly allowed, 0 for neither.
func change(before, after bool) int {
	switch {
	case before == after:
		return 0
	case after:
		return 1
	}
	return -1
}

// replaySet is one compiled policy that can say where its statements are.
type replaySet struct {
	set      *cedar.PolicySet
	text     string
	layers   []layerSpan
	readsNow bool
	known    map[cedartypes.PolicyID]ReplayStatement
}

// layerSpan is where a layer's text starts in the compiled one.
type layerSpan struct {
	name  string
	start int
}

func newReplaySet(l Layers) (*replaySet, error) {
	layers, joined := EvaluatedLayers(l)
	text := CompiledText(joined)
	set, err := compile(joined)
	if err != nil {
		return nil, err
	}
	s := &replaySet{set: set, text: text, layers: layerSpans(layers, joined), known: map[cedartypes.PolicyID]ReplayStatement{}}
	for _, p := range set.All() {
		js, err := p.MarshalJSON()
		// A read of context.now names it. So may something else, which costs
		// a second evaluation and nothing more.
		if err != nil || bytes.Contains(js, []byte(`"now"`)) {
			s.readsNow = true
			break
		}
	}
	return s, nil
}

// layerSpans finds each of layers in the text CompiledText makes of joined,
// what EvaluatedLayers joined them into.
func layerSpans(layers []EvaluatedLayer, joined string) []layerSpan {
	spans := []layerSpan{{name: LayerBuiltin}}
	at := len(CompiledText(joined)) - len(joined)
	for i, l := range layers {
		if i > 0 {
			if at > len(CompiledText(joined))-len(joined) {
				at++ // the newline that ends the layer before
			}
			at += len(layerMarkers[l.Name]) + 1
		}
		if l.Evaluated != "" {
			spans = append(spans, layerSpan{name: l.Name, start: at})
		}
		at += len(l.Evaluated)
	}
	return spans
}

// verdict is one evaluation as the authorizer reads it: an error denies.
type verdict struct {
	allowed bool
	diag    cedartypes.Diagnostic
}

func (s *replaySet) decide(r *Replay, req *DecisionRequest) verdict {
	decision, diag := r.engine.evaluate(s.set, r.slug, req)
	return verdict{allowed: bool(decision) && len(diag.Errors) == 0, diag: diag}
}

// statements are those that decided v: the ones that failed, or else the
// permits or forbids that matched.
func (s *replaySet) statements(v verdict, stored bool) []ReplayStatement {
	var out []ReplayStatement
	for _, e := range v.diag.Errors {
		st := s.statement(e.PolicyID, e.Position)
		st.Error = e.Message
		out = append(out, st)
	}
	if len(out) == 0 {
		for _, d := range v.diag.Reasons {
			out = append(out, s.statement(d.PolicyID, d.Position))
		}
	}
	for i := range out {
		out[i].Stored = stored
	}
	slices.SortFunc(out, func(a, b ReplayStatement) int {
		return cmp.Or(strings.Compare(a.Layer, b.Layer), cmp.Compare(a.Line, b.Line))
	})
	return out
}

func (s *replaySet) statement(id cedartypes.PolicyID, pos cedartypes.Position) ReplayStatement {
	if st, ok := s.known[id]; ok {
		return st
	}
	span := s.layers[0]
	for _, l := range s.layers[1:] {
		if pos.Offset >= l.start {
			span = l
		}
	}
	st := ReplayStatement{
		Layer: span.name,
		Line:  1 + strings.Count(s.text[span.start:pos.Offset], "\n"),
		Text:  statementText(s.text[pos.Offset:]),
	}
	s.known[id] = st
	return st
}

// statementText is the statement text starts with, up to the semicolon that
// ends it: one in neither a string nor a comment.
func statementText(text string) string {
	for i := 0; i < len(text); i++ {
		switch {
		case text[i] == ';':
			return text[:i+1]
		case text[i] == '"':
			for i++; i < len(text) && text[i] != '"'; i++ {
				if text[i] == '\\' {
					i++
				}
			}
		case strings.HasPrefix(text[i:], "//"):
			end := strings.IndexByte(text[i:], '\n')
			if end < 0 {
				return text
			}
			i += end
		}
	}
	return text
}
