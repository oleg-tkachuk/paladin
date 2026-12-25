// Package decisionlog records the Cedar engine's decisions — who asked for
// what, on which attributes, and the answer — so a candidate policy can be
// replayed over them (ADR-0055, specs/006-policy-replay).
//
// It is not an access log and must not be read as one. Every decision is
// counted, but a group's inputs are sampled, a full buffer drops, and a
// killed process loses its last window. In exchange no request waits for it.
package decisionlog

import (
	"context"
	"encoding/binary"
	"hash/maphash"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
	"uuid"

	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
)

const (
	// window is how long decisions are gathered before they are written.
	window = time.Minute
	// maxGroups bounds the groups held for one window across every tenant.
	maxGroups = 50_000
	// maxPending bounds the tenant windows kept for another try at writing.
	maxPending = 1_000
	// flushTimeout bounds writing one tenant's window; closeTimeout all of
	// them at shutdown.
	flushTimeout = 10 * time.Second
	closeTimeout = 5 * time.Second
	shardCount   = 16
)

// Options are the sampling limits (config.AuthzDecisionLog).
type Options struct {
	// Role names the process in the coverage it reports.
	Role string
	// SamplesPerGroup is how many distinct inputs a group keeps per window.
	SamplesPerGroup int
	// MaxGroupsPerTenant is how many groups a tenant gets per window.
	MaxGroupsPerTenant int
}

// Writer stores what a Recorder gathered.
type Writer interface {
	// WriteTenant stores one tenant's window, all of it or none.
	WriteTenant(ctx context.Context, role string, w *TenantWindow) error
	// WriteHeartbeat stores that role was recording from first to last, and
	// how many decisions it lost without knowing whose they were.
	WriteHeartbeat(ctx context.Context, role string, first, last time.Time, notRecorded int64) error
}

// GroupKey is what decisions are counted by within a tenant.
type GroupKey struct {
	Collection string
	Principal  string
	Action     string
	Allowed    bool
}

// maxKeyBytes keeps a group within what a Postgres index row can hold.
const maxKeyBytes = 2_000

// storable reports whether Postgres can hold k. A write is all or nothing, so
// one value it refuses would lose the rest of the tenant's window: a caller
// could keep its neighbours' decisions out of the log.
func (k GroupKey) storable() bool {
	if len(k.Collection)+len(k.Principal)+len(k.Action) > maxKeyBytes {
		return false
	}
	for _, s := range []string{k.Collection, k.Principal} {
		if !utf8.ValidString(s) || strings.IndexByte(s, 0) >= 0 {
			return false
		}
	}
	return true
}

// Sample is one distinct input of a group.
type Sample struct {
	Request    cedar.DecisionRequest
	Errored    bool
	PolicyHash [32]byte
	First      time.Time
	Last       time.Time
	Calls      int64
}

// Group is one group's decisions in a window.
type Group struct {
	Calls int64
	// Samples is keyed by the hash that chose them.
	Samples map[uint64]*Sample
}

// TenantWindow is one tenant's decisions in a window.
type TenantWindow struct {
	TenantID    uuid.UUID
	First       time.Time
	Last        time.Time
	Groups      map[GroupKey]*Group
	NotRecorded int64
}

func (w *TenantWindow) calls() int64 {
	n := w.NotRecorded
	for _, g := range w.Groups {
		n += g.Calls
	}
	return n
}

type shard struct {
	mu      sync.Mutex
	tenants map[uuid.UUID]*TenantWindow
}

// Recorder gathers decisions in memory and writes them once a window. It is
// the engine's cedar.DecisionRecorder.
type Recorder struct {
	opts   Options
	writer Writer
	log    *zap.Logger
	now    func() time.Time

	seed   maphash.Seed
	shards [shardCount]shard
	// groups counts those held in the shards.
	groups atomic.Int64

	// The rest is the flushing goroutine's alone.
	pending []*TenantWindow
	// since is where the next heartbeat starts, and lost what it reports.
	since time.Time
	lost  int64

	stop context.CancelFunc
	done chan struct{}
}

var _ cedar.DecisionRecorder = (*Recorder)(nil)

// New is a recorder writing to w. Start it, and Close it before what w writes
// to goes away.
func New(w Writer, opts Options, log *zap.Logger) *Recorder {
	r := &Recorder{
		opts: opts, writer: w, log: log, now: time.Now,
		seed: maphash.MakeSeed(),
		done: make(chan struct{}),
	}
	for i := range r.shards {
		r.shards[i].tenants = map[uuid.UUID]*TenantWindow{}
	}
	return r
}

// Start writes a window every minute until Close.
func (r *Recorder) Start() {
	r.since = r.now()
	ctx, cancel := context.WithCancel(context.Background())
	r.stop = cancel
	go func() {
		defer close(r.done)
		t := time.NewTicker(window)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				r.last()
				return
			case <-t.C:
				r.tick(ctx)
			}
		}
	}()
}

func (r *Recorder) tick(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	r.flush(ctx)
}

// last is the flush at shutdown, after which nothing is retried.
func (r *Recorder) last() {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	r.flush(ctx)
	for _, w := range r.pending {
		r.drop(ctx, w)
	}
	r.pending = nil
}

// Close writes what is left, for at most closeTimeout, and returns once the
// recorder no longer uses its writer. Only for a started recorder.
func (r *Recorder) Close() {
	r.stop()
	<-r.done
}

// RecordDecision implements cedar.DecisionRecorder.
func (r *Recorder) RecordDecision(d *cedar.RecordedDecision) {
	at := d.Request.Context.Now
	id := r.inputHash(d)
	tenant := d.Request.Resource.TenantID
	key := GroupKey{
		Collection: d.Request.Resource.Collection,
		Principal:  d.Request.Principal.Subject,
		Action:     d.Request.Action.String(),
		Allowed:    d.Allowed,
	}

	storable := key.storable()

	s := &r.shards[tenant[len(tenant)-1]%shardCount]
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.tenants[tenant]
	if w == nil {
		w = &TenantWindow{TenantID: tenant, First: at, Last: at, Groups: map[GroupKey]*Group{}}
		s.tenants[tenant] = w
	}
	w.First, w.Last = earlier(w.First, at), later(w.Last, at)
	g := w.Groups[key]
	if g == nil {
		if !storable || len(w.Groups) >= r.opts.MaxGroupsPerTenant || r.groups.Load() >= maxGroups {
			w.NotRecorded++
			return
		}
		g = &Group{Samples: map[uint64]*Sample{}}
		w.Groups[key] = g
		r.groups.Add(1)
	}
	g.Calls++
	if have := g.Samples[id]; have != nil {
		have.Calls++
		have.First, have.Last = earlier(have.First, at), later(have.Last, at)
		return
	}
	// The samples kept are those with the lowest hashes, so which ones stay
	// depends on the inputs and not on the order they came in.
	if len(g.Samples) >= r.opts.SamplesPerGroup {
		highest := uint64(0)
		for h := range g.Samples {
			highest = max(highest, h)
		}
		if id > highest {
			return
		}
		delete(g.Samples, highest)
	}
	g.Samples[id] = &Sample{
		Request: cloned(d.Request), Errored: d.Errored, PolicyHash: d.PolicyHash,
		First: at, Last: at, Calls: 1,
	}
}

// flush writes every tenant's window gathered since the last one, and those
// an earlier flush could not.
func (r *Recorder) flush(ctx context.Context) {
	windows := append(r.pending, r.take()...)
	r.pending = nil
	var dropped int64
	var retryErr, dropErr error
	for _, w := range windows {
		err := r.write(ctx, func(ctx context.Context) error { return r.writer.WriteTenant(ctx, r.opts.Role, w) })
		switch {
		case err == nil:
			countDecisions(ctx, w.calls()-w.NotRecorded, w.NotRecorded)
		case tenantGone(err):
			// Its record is deleted with a tenant, so nobody's replay misses
			// these: counted as lost, they would show in every tenant's.
		case refused(err) || len(r.pending) >= maxPending:
			// Refused rows would be refused again: a value cannot be stored.
			dropped += r.drop(ctx, w)
			dropErr = err
		default:
			r.pending = append(r.pending, w)
			retryErr = err
		}
	}
	if retryErr != nil {
		countFlushFailure(ctx)
		r.log.Warn("authorization decisions not written; retrying with the next window",
			zap.Int("tenants", len(r.pending)), zap.Error(retryErr))
	}
	if dropErr != nil {
		r.log.Warn("authorization decisions dropped", zap.Int64("decisions", dropped), zap.Error(dropErr))
	}

	now := r.now()
	if err := r.write(ctx, func(ctx context.Context) error {
		return r.writer.WriteHeartbeat(ctx, r.opts.Role, r.since, now, r.lost)
	}); err != nil {
		// since stays, so the next heartbeat covers this window as well.
		countFlushFailure(ctx)
		r.log.Warn("authorization decision heartbeat not written", zap.Error(err))
		return
	}
	r.since, r.lost = now, 0
}

func (r *Recorder) write(ctx context.Context, f func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, flushTimeout)
	defer cancel()
	return f(ctx)
}

// drop gives w up and returns how many decisions went with it.
func (r *Recorder) drop(ctx context.Context, w *TenantWindow) int64 {
	calls := w.calls()
	r.lost += calls
	countDecisions(ctx, 0, calls)
	return calls
}

// take empties the shards.
func (r *Recorder) take() []*TenantWindow {
	var out []*TenantWindow
	for i := range r.shards {
		s := &r.shards[i]
		s.mu.Lock()
		taken := s.tenants
		s.tenants = map[uuid.UUID]*TenantWindow{}
		s.mu.Unlock()
		for _, w := range taken {
			r.groups.Add(-int64(len(w.Groups)))
			out = append(out, w)
		}
	}
	return out
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// cloned is req with slices and maps of its own.
func cloned(req cedar.DecisionRequest) cedar.DecisionRequest {
	req.Principal.Roles = slices.Clone(req.Principal.Roles)
	req.Principal.Scopes = slices.Clone(req.Principal.Scopes)
	req.Principal.OAuthScopes = slices.Clone(req.Principal.OAuthScopes)
	req.Resource.Tags = maps.Clone(req.Resource.Tags)
	req.Context.OAuthScopes = slices.Clone(req.Context.OAuthScopes)
	return req
}

// inputHash tells a group's inputs apart. It covers all that was decided on
// but the time, which would make every input its own; the sample keeps the
// first and last instead. TestInputHashCoversEveryField holds it to that.
func (r *Recorder) inputHash(d *cedar.RecordedDecision) uint64 {
	var h maphash.Hash
	h.SetSeed(r.seed)
	str := func(s string) {
		num(&h, int64(len(s)))
		_, _ = h.WriteString(s)
	}
	strs := func(ss []string) {
		num(&h, int64(len(ss)))
		for _, s := range ss {
			str(s)
		}
	}
	p, res, c := &d.Request.Principal, &d.Request.Resource, &d.Request.Context
	str(p.Subject)
	_, _ = h.Write(p.TenantID[:])
	str(p.TenantSlug)
	str(p.Kind)
	strs(p.Roles)
	strs(p.Scopes)
	str(p.OAuthClientID)
	strs(p.OAuthScopes)

	str(d.Request.Action.String())
	_, _ = h.Write(res.TenantID[:])
	str(res.TenantSlug)
	str(res.Collection)
	str(res.Key)
	_, _ = h.Write(res.ObjectID[:])
	str(res.State)
	num(&h, res.SizeBytes)
	str(res.ContentType)
	// A map has no order, so its entries are summed.
	var tags uint64
	for k, v := range res.Tags {
		var t maphash.Hash
		t.SetSeed(r.seed)
		num(&t, int64(len(k)))
		_, _ = t.WriteString(k)
		_, _ = t.WriteString(v)
		tags += t.Sum64()
	}
	num(&h, int64(tags)) // #nosec G115 -- the bits are hashed, not the number
	str(res.BackendID)
	str(res.BucketName)
	_, _ = h.Write(res.OwnerTenantID[:])
	_, _ = h.Write(res.TargetUserID[:])
	str(res.TargetSubject)

	num(&h, c.SizeBytes)
	str(c.ContentType)
	str(c.IP)
	str(c.OAuthClientID)
	strs(c.OAuthScopes)
	num(&h, c.ShareTTLSeconds)
	num(&h, c.ShareMaxDownloads)
	flag(&h, c.ShareUnlimited)

	str(d.Request.CapabilityOp)
	flag(&h, d.Errored)
	_, _ = h.Write(d.PolicyHash[:])
	return h.Sum64()
}

func num(h *maphash.Hash, n int64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(n)) // #nosec G115 -- the bits are hashed, not the number
	_, _ = h.Write(b[:])
}

func flag(h *maphash.Hash, b bool) {
	n := int64(0)
	if b {
		n = 1
	}
	num(h, n)
}
