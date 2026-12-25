// Package replay answers what a candidate policy would change: it evaluates
// recorded decisions (package decisionlog) under the stored policy and under
// the candidate, and reports the calls the two answer differently
// (ADR-0055, specs/006-policy-replay).
package replay

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"
	"uuid"

	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/decisionlog"
)

const (
	// maxChanges bounds the changes a report lists, maxExamples and
	// maxStatements what each of them carries.
	maxChanges    = 500
	maxExamples   = 3
	maxStatements = 10
	// maxStatementBytes bounds one statement's text.
	maxStatementBytes = 4 << 10
	// timeout is under the admin listener's write timeout, so a caller learns
	// why its replay ended.
	timeout = 25 * time.Second
)

var (
	// ErrBusy is a replay refused while as many run as may.
	ErrBusy = errors.New("too many policy replays are running")
	// ErrTooLong is a replay that did not finish in time.
	ErrTooLong = errors.New("the replay did not finish in time")
	// ErrNoLayer is a layer whose tenant, bucket or collection does not exist.
	ErrNoLayer = decisionlog.ErrNoLayer
)

// Options bound a Runner (config.PolicyReplay).
type Options struct {
	// MaxInputs is how many recorded inputs one replay evaluates.
	MaxInputs int
	// MaxConcurrent is how many replays run at once.
	MaxConcurrent int
}

// Runner replays policies.
type Runner struct {
	engine   *cedar.Engine
	policies cedar.Store
	record   *decisionlog.Store
	opts     Options
	running  chan struct{}
	log      *zap.Logger
	now      func() time.Time
}

// NewRunner is a runner over what record holds, comparing with what policies
// stores.
func NewRunner(engine *cedar.Engine, policies cedar.Store, record *decisionlog.Store, opts Options, log *zap.Logger) *Runner {
	return &Runner{
		engine: engine, policies: policies, record: record, opts: opts,
		running: make(chan struct{}, opts.MaxConcurrent), log: log, now: time.Now,
	}
}

// Request is a candidate for one layer, to replay from From until To.
type Request struct {
	// Layer is cedar.LayerTenant, LayerBucket or LayerCollection.
	Layer string
	// TenantID and Collection name a tenant's or a collection's layer.
	TenantID   uuid.UUID
	Collection string
	// Backend and Bucket name a bucket's layer, by their names.
	Backend, Bucket string
	Candidate       string
	From, To        time.Time
}

// Report is what a replay found.
type Report struct {
	Changes []Change
	// Truncated is how many more changes there were.
	Truncated int
	Coverage  Coverage
}

// Change is one principal's calls of one action on one collection that the
// candidate answers differently.
type Change struct {
	// Allowed: they are newly allowed, otherwise newly denied.
	Allowed       bool
	TenantID      uuid.UUID
	Principal     string
	PrincipalKind string
	Action        string
	Collection    string
	Calls         int64
	// Replayed and Changed count the inputs replayed of those calls, and the
	// ones among them that change this way.
	Replayed, Changed int
	LastSeen          time.Time
	DecidedBy         []Statement
	Examples          []Example
}

// Statement is a policy statement a change is down to.
type Statement struct {
	cedar.ReplayStatement
	// BucketName is the bucket whose layer it is in, for cedar.LayerBucket.
	BucketName string
}

// Example is a recorded call that changes.
type Example struct {
	Request  cedar.DecisionRequest
	LastSeen time.Time
}

// Coverage is what a report rests on.
type Coverage struct {
	RecordedFrom            *time.Time
	Calls                   int64
	CallsNotRecorded        int64
	HoursWithoutRecording   int
	Groups                  int
	GroupsNotReplayed       int
	GroupsWithoutCollection int
	InputsReplayed          int
	InputsUndetermined      int
	InputsUnfaithful        int
	FiltersListings         bool
}

// Run replays req. The caller is responsible for who may.
func (r *Runner) Run(ctx context.Context, req Request) (*Report, error) {
	select {
	case r.running <- struct{}{}:
		defer func() { <-r.running }()
	default:
		return nil, ErrBusy
	}
	start := time.Now()
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	report, err := r.run(ctx, req)
	if err != nil {
		if ctx.Err() != nil && parent.Err() == nil {
			return nil, ErrTooLong
		}
		return nil, err
	}
	observe(ctx, time.Since(start), report.Coverage.InputsUnfaithful)
	if n := report.Coverage.InputsUnfaithful; n > 0 {
		r.log.Error("policy replay answered recorded decisions differently than the authorizer did",
			zap.Int("inputs", n), zap.String("layer", req.Layer))
	}
	return report, nil
}

func (r *Runner) run(ctx context.Context, req Request) (*Report, error) {
	scopes, err := r.scopes(ctx, &req)
	if err != nil {
		return nil, err
	}
	s := &session{runner: r, req: &req, changes: map[changeKey]*Change{}}
	in := decisionlog.WholeHours(req.From, req.To)
	left := r.opts.MaxInputs
	for i, scope := range scopes {
		// A tenant that needs less than its share leaves it to the others.
		used, err := s.tenant(ctx, scope, in, max(1, left/(len(scopes)-i)))
		if err != nil {
			return nil, err
		}
		left -= used
	}
	lost, missed, err := r.record.RolesCoverage(ctx, in, r.now())
	if err != nil {
		return nil, err
	}
	s.coverage.CallsNotRecorded += lost
	s.coverage.HoursWithoutRecording = missed
	return s.report(), nil
}

func (r *Runner) scopes(ctx context.Context, req *Request) ([]decisionlog.Scope, error) {
	var scope decisionlog.Scope
	var err error
	switch req.Layer {
	case cedar.LayerBucket:
		return r.record.BucketScopes(ctx, req.Backend, req.Bucket)
	case cedar.LayerCollection:
		scope, err = r.record.CollectionScope(ctx, req.TenantID, req.Collection)
	case cedar.LayerTenant:
		scope, err = r.record.TenantScope(ctx, req.TenantID)
	default:
		err = fmt.Errorf("replay: no policy layer %q", req.Layer)
	}
	if err != nil {
		return nil, err
	}
	return []decisionlog.Scope{scope}, nil
}

// session is one replay as it gathers.
type session struct {
	runner   *Runner
	req      *Request
	coverage Coverage
	changes  map[changeKey]*Change
}

// callsKey is what changes are told apart by, besides which way they go.
type callsKey struct {
	tenant                        uuid.UUID
	collection, principal, action string
}

type changeKey struct {
	callsKey
	allowed bool
}

// policy is a compiled pair and where its bucket layer comes from.
type policy struct {
	*cedar.Replay
	bucketName string
}

// tenant replays one tenant's part and returns how many inputs it took.
func (s *session) tenant(ctx context.Context, scope decisionlog.Scope, in decisionlog.Interval, limit int) (int, error) {
	used := 0
	err := s.runner.record.Read(ctx, scope, in, func(ctx context.Context, read *decisionlog.Reader) error {
		recorded, err := read.Groups(ctx, limit)
		if err != nil {
			return err
		}
		lost, err := read.NotRecorded(ctx)
		if err != nil {
			return err
		}
		c := &s.coverage
		c.CallsNotRecorded += lost
		c.Calls += recorded.Calls
		c.Groups += recorded.TotalGroups
		if from := recorded.From; from != nil && (c.RecordedFrom == nil || from.Before(*c.RecordedFrom)) {
			c.RecordedFrom = from
		}

		var groups []decisionlog.GroupKey
		calls := map[callsKey]int64{}
		for _, g := range recorded.Groups {
			calls[keyOf(scope.TenantID, g.GroupKey)] += g.Calls
			if g.Exists {
				groups = append(groups, g.GroupKey)
			} else {
				c.GroupsWithoutCollection++
			}
		}
		policies, err := s.policies(ctx, scope.TenantID, groups)
		if err != nil {
			return err
		}

		replayed := map[callsKey]int{}
		seen := map[int]bool{}
		err = read.Inputs(ctx, groups, limit, func(i *decisionlog.RecordedInput) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			used++
			seen[i.Group] = true
			g := groups[i.Group]
			key := keyOf(scope.TenantID, g)
			replayed[key]++
			s.input(policies[g.Collection], key, g.Allowed, i)
			return nil
		})
		if err != nil {
			return err
		}
		c.GroupsNotReplayed += recorded.TotalGroups - len(seen)
		for k, change := range s.changes {
			if k.tenant == scope.TenantID {
				change.Calls, change.Replayed = calls[k.callsKey], replayed[k.callsKey]
			}
		}
		return nil
	})
	return used, err
}

func keyOf(tenant uuid.UUID, g decisionlog.GroupKey) callsKey {
	return callsKey{tenant: tenant, collection: g.Collection, principal: g.Principal, action: g.Action}
}

// policies compiles the pair for each collection groups name. Collections
// with the same layers share one.
func (s *session) policies(ctx context.Context, tenant uuid.UUID, groups []decisionlog.GroupKey) (map[string]policy, error) {
	out := map[string]policy{}
	compiled := map[cedar.Layers]policy{}
	ctx = auth.WithActingTenant(ctx, tenant)
	for _, g := range groups {
		if _, ok := out[g.Collection]; ok {
			continue
		}
		layers, hash, slug, err := s.runner.policies.Fetch(ctx, tenant, g.Collection)
		if err != nil {
			return nil, fmt.Errorf("replay: %w", err)
		}
		p, ok := compiled[layers]
		if !ok {
			pair, err := s.runner.engine.NewReplay(layers, hash, slug, s.req.Layer, s.req.Candidate)
			if err != nil {
				return nil, fmt.Errorf("replay: %w", err)
			}
			p = policy{Replay: pair, bucketName: layers.BucketName}
			compiled[layers] = p
			s.coverage.FiltersListings = s.coverage.FiltersListings || pair.FiltersListings()
		}
		out[g.Collection] = p
	}
	return out, nil
}

// input replays one input, which the authorizer allowed or not.
func (s *session) input(p policy, key callsKey, allowed bool, i *decisionlog.RecordedInput) {
	s.coverage.InputsReplayed++
	req, ok := i.Decode()
	if !ok {
		s.coverage.InputsUndetermined++
		return
	}
	res := p.Decide(&req, i.Last)
	if p.SamePolicy(i.PolicyHash) && res.Before != allowed {
		s.coverage.InputsUnfaithful++
	}
	if res.Undetermined {
		s.coverage.InputsUndetermined++
		return
	}
	if res.Before == res.After {
		return
	}

	k := changeKey{callsKey: key, allowed: res.After}
	c := s.changes[k]
	if c == nil {
		c = &Change{
			Allowed: res.After, TenantID: key.tenant, Principal: key.principal, PrincipalKind: req.Principal.Kind,
			Action: key.action, Collection: key.collection,
		}
		s.changes[k] = c
	}
	c.Changed++
	if i.Last.After(c.LastSeen) {
		c.LastSeen = i.Last
	}
	for _, st := range res.DecidedBy {
		st.Text = clipped(st.Text)
		named := Statement{ReplayStatement: st}
		if st.Layer == cedar.LayerBucket {
			named.BucketName = p.bucketName
		}
		if len(c.DecidedBy) < maxStatements && !slices.Contains(c.DecidedBy, named) {
			c.DecidedBy = append(c.DecidedBy, named)
		}
	}
	c.Examples = append(c.Examples, Example{Request: req, LastSeen: i.Last})
	if len(c.Examples) > maxExamples {
		slices.SortFunc(c.Examples, func(a, b Example) int { return b.LastSeen.Compare(a.LastSeen) })
		c.Examples = c.Examples[:maxExamples]
	}
}

// clipped is text within maxStatementBytes.
func clipped(text string) string {
	if len(text) <= maxStatementBytes {
		return text
	}
	end := maxStatementBytes
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "…"
}

func (s *session) report() *Report {
	out := &Report{Coverage: s.coverage}
	for _, c := range s.changes {
		slices.SortFunc(c.Examples, func(a, b Example) int { return b.LastSeen.Compare(a.LastSeen) })
		out.Changes = append(out.Changes, *c)
	}
	slices.SortFunc(out.Changes, func(a, b Change) int {
		if a.Allowed != b.Allowed {
			if b.Allowed {
				return -1
			}
			return 1
		}
		return cmp.Or(
			cmp.Compare(b.Calls, a.Calls),
			cmp.Compare(a.TenantID.String(), b.TenantID.String()),
			cmp.Compare(a.Collection, b.Collection),
			cmp.Compare(a.Principal, b.Principal),
			cmp.Compare(a.Action, b.Action),
		)
	})
	if n := len(out.Changes); n > maxChanges {
		out.Changes, out.Truncated = out.Changes[:maxChanges], n-maxChanges
	}
	return out
}
