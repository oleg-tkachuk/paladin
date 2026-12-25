package decisionlog

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
)

type heartbeat struct {
	first, last time.Time
	lost        int64
}

// memWriter keeps what is written, or answers err.
type memWriter struct {
	err     error
	windows []*TenantWindow
	beats   []heartbeat
}

func (m *memWriter) WriteTenant(_ context.Context, _ string, w *TenantWindow) error {
	if m.err != nil {
		return m.err
	}
	m.windows = append(m.windows, w)
	return nil
}

func (m *memWriter) WriteHeartbeat(_ context.Context, _ string, first, last time.Time, lost int64) error {
	if m.err != nil {
		return m.err
	}
	m.beats = append(m.beats, heartbeat{first, last, lost})
	return nil
}

var (
	testTenant = uuid.MustParse("11111111-1111-1111-1111-111111111111")
	testTime   = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
)

func testRecorder(w Writer) *Recorder {
	r := New(w, Options{Role: "api", SamplesPerGroup: 10, MaxGroupsPerTenant: 2000}, zap.NewNop())
	r.now = func() time.Time { return testTime }
	r.since = testTime.Add(-window)
	return r
}

func decision(subject, key string) *cedar.RecordedDecision {
	return &cedar.RecordedDecision{
		Request: cedar.DecisionRequest{
			Principal: cedar.Principal{Subject: subject, TenantID: testTenant, Kind: "user", Roles: []string{"reader"}},
			Action:    cedar.ActionGetObject,
			Resource: cedar.Resource{
				TenantID: testTenant, Collection: "exports", Key: key,
				Tags: map[string]string{"a": "1", "b": "2"},
			},
			Context: cedar.RequestContext{Now: testTime},
		},
		Allowed: true,
	}
}

func groupOf(d *cedar.RecordedDecision) GroupKey {
	return GroupKey{
		Collection: d.Request.Resource.Collection, Principal: d.Request.Principal.Subject,
		Action: d.Request.Action.String(), Allowed: d.Allowed,
	}
}

func TestEveryDecisionIsCountedAndARarePrincipalKept(t *testing.T) {
	t.Parallel()
	w := &memWriter{}
	r := testRecorder(w)
	for i := range 10_000 {
		r.RecordDecision(decision("busy", fmt.Sprintf("k%d", i)))
	}
	r.RecordDecision(decision("rare", "k"))
	r.flush(t.Context())

	require.Len(t, w.windows, 1)
	busy, rare := w.windows[0].Groups[groupOf(decision("busy", ""))], w.windows[0].Groups[groupOf(decision("rare", ""))]
	assert.EqualValues(t, 10_000, busy.Calls)
	assert.Len(t, busy.Samples, 10)
	assert.EqualValues(t, 1, rare.Calls)
	assert.Len(t, rare.Samples, 1)
	assert.Zero(t, w.windows[0].NotRecorded)
	assert.Zero(t, r.groups.Load())
}

func TestSamplesDoNotDependOnOrder(t *testing.T) {
	t.Parallel()
	r := testRecorder(&memWriter{})
	keys := func(order []int) []string {
		for _, i := range order {
			r.RecordDecision(decision("p", fmt.Sprintf("k%d", i)))
		}
		var out []string
		for _, s := range r.take()[0].Groups[groupOf(decision("p", ""))].Samples {
			out = append(out, s.Request.Resource.Key)
		}
		slices.Sort(out)
		return out
	}
	order := make([]int, 200)
	for i := range order {
		order[i] = i
	}
	want := keys(order)
	slices.Reverse(order)
	assert.Equal(t, want, keys(order))
}

func TestARepeatedInputIsOneSample(t *testing.T) {
	t.Parallel()
	r := testRecorder(&memWriter{})
	for i := range 3 {
		d := decision("p", "k")
		d.Request.Context.Now = testTime.Add(time.Duration(i) * time.Second)
		r.RecordDecision(d)
	}
	g := r.take()[0].Groups[groupOf(decision("p", ""))]
	require.Len(t, g.Samples, 1)
	for _, s := range g.Samples {
		assert.EqualValues(t, 3, s.Calls)
		assert.Equal(t, testTime, s.First)
		assert.Equal(t, testTime.Add(2*time.Second), s.Last)
	}
}

func TestASampleOwnsWhatItKeeps(t *testing.T) {
	t.Parallel()
	r := testRecorder(&memWriter{})
	d := decision("p", "k")
	r.RecordDecision(d)
	d.Request.Principal.Roles[0] = "changed"
	d.Request.Resource.Tags["a"] = "changed"
	for _, s := range r.take()[0].Groups[groupOf(d)].Samples {
		assert.Equal(t, []string{"reader"}, s.Request.Principal.Roles)
		assert.Equal(t, "1", s.Request.Resource.Tags["a"])
	}
}

func TestDecisionsPastTheCapsAreCounted(t *testing.T) {
	t.Parallel()
	r := testRecorder(&memWriter{})
	r.opts.MaxGroupsPerTenant = 2
	for _, p := range []string{"a", "b", "c", "a", "d"} {
		r.RecordDecision(decision(p, "k"))
	}
	w := r.take()[0]
	assert.Len(t, w.Groups, 2)
	assert.EqualValues(t, 2, w.NotRecorded)
	assert.EqualValues(t, 5, w.calls())

	r.groups.Store(maxGroups)
	r.RecordDecision(decision("a", "k"))
	assert.EqualValues(t, 1, r.take()[0].NotRecorded)
}

func TestAGroupPostgresCannotHoldIsNotRecorded(t *testing.T) {
	t.Parallel()
	for name, subject := range map[string]string{
		"NUL": "a\x00b", "not UTF-8": "a\xff", "too long": strings.Repeat("a", maxKeyBytes),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := testRecorder(&memWriter{})
			r.RecordDecision(decision(subject, "k"))
			w := r.take()[0]
			assert.Empty(t, w.Groups)
			assert.EqualValues(t, 1, w.NotRecorded)
		})
	}
}

func TestAFailedWriteIsRetried(t *testing.T) {
	t.Parallel()
	w := &memWriter{err: errors.New("connection refused")}
	r := testRecorder(w)
	r.RecordDecision(decision("p", "k"))
	r.flush(t.Context())
	require.Len(t, r.pending, 1)

	w.err = nil
	r.flush(t.Context())
	assert.Empty(t, r.pending)
	require.Len(t, w.windows, 1)
	require.Len(t, w.beats, 1)
	assert.Equal(t, testTime.Add(-window), w.beats[0].first, "the heartbeat covers the failed window too")
	assert.Zero(t, w.beats[0].lost)
}

// refusingWriter refuses tenants' rows with code and takes heartbeats.
type refusingWriter struct {
	memWriter
	code string
}

func (w *refusingWriter) WriteTenant(context.Context, string, *TenantWindow) error {
	return fmt.Errorf("decision groups: %w", &pgconn.PgError{Code: w.code})
}

func TestARefusedWriteIsDroppedAndReported(t *testing.T) {
	t.Parallel()
	w := &refusingWriter{code: pgerrcode.ProgramLimitExceeded}
	r := testRecorder(w)
	r.RecordDecision(decision("p", "k"))
	r.flush(t.Context())
	assert.Empty(t, r.pending)
	require.Len(t, w.beats, 1)
	assert.EqualValues(t, 1, w.beats[0].lost)
}

// A loss is reported to every tenant, since whose it was is not kept. The
// decisions of a tenant purged since are nobody's.
func TestADeletedTenantsDecisionsAreNotLost(t *testing.T) {
	t.Parallel()
	w := &refusingWriter{code: pgerrcode.ForeignKeyViolation}
	r := testRecorder(w)
	r.RecordDecision(decision("p", "k"))
	r.flush(t.Context())
	assert.Empty(t, r.pending)
	require.Len(t, w.beats, 1)
	assert.Zero(t, w.beats[0].lost)
}

func TestWaitingWindowsAreBounded(t *testing.T) {
	t.Parallel()
	r := testRecorder(&memWriter{err: errors.New("connection refused")})
	for range maxPending + 5 {
		d := decision("p", "k")
		d.Request.Resource.TenantID = uuid.New()
		r.RecordDecision(d)
	}
	r.flush(t.Context())
	assert.Len(t, r.pending, maxPending)
	assert.EqualValues(t, 5, r.lost)
}

func TestCloseWritesTheLastWindow(t *testing.T) {
	t.Parallel()
	w := &memWriter{}
	r := testRecorder(w)
	r.Start()
	r.RecordDecision(decision("p", "k"))
	r.Close()
	assert.Len(t, w.windows, 1)
	assert.Len(t, w.beats, 1)
}

// everyField is a decision with no field left at its zero value.
func everyField() *cedar.RecordedDecision {
	id := func(n byte) uuid.UUID { return uuid.UUID{n} }
	return &cedar.RecordedDecision{
		Request: cedar.DecisionRequest{
			Principal: cedar.Principal{
				Subject: "s", TenantID: id(1), TenantSlug: "ps", Kind: "user", Roles: []string{"r"},
				Scopes: []string{"sc"}, OAuthClientID: "c", OAuthScopes: []string{"os"},
			},
			Action: cedar.ActionGetObject,
			Resource: cedar.Resource{
				TenantID: id(2), TenantSlug: "rs", Collection: "col", Key: "k", ObjectID: id(3), State: "AVAILABLE",
				SizeBytes: 4, ContentType: "text/plain", Tags: map[string]string{"t": "v"}, BackendID: "b",
				BucketName: "bn", OwnerTenantID: id(5), TargetUserID: id(6), TargetSubject: "ts",
			},
			Context: cedar.RequestContext{
				SizeBytes: 7, ContentType: "text/html", Now: testTime, IP: "192.0.2.1", OAuthClientID: "cc",
				OAuthScopes: []string{"cs"}, ShareTTLSeconds: 8, ShareMaxDownloads: 9, ShareUnlimited: true,
			},
			CapabilityOp: "get",
		},
		Allowed: true, Errored: true, PolicyHash: [32]byte{1},
	}
}

func TestInputRoundTrip(t *testing.T) {
	t.Parallel()
	req := everyField().Request
	eachField(t, reflect.ValueOf(&req).Elem(), "", func(path string, v reflect.Value) {
		assert.False(t, v.IsZero(), "everyField leaves %s unset", path)
	})
	b, err := EncodeInput(&req)
	require.NoError(t, err)
	got, err := DecodeInput(b)
	require.NoError(t, err)
	assert.Equal(t, req, got)

	_, err = DecodeInput([]byte(`{"action":"NoSuchAction"}`))
	require.ErrorIs(t, err, cedar.ErrUndeclaredAction)
}

func TestInputHashCoversEveryField(t *testing.T) {
	t.Parallel()
	r := testRecorder(&memWriter{})
	base := r.inputHash(everyField())
	require.Equal(t, base, r.inputHash(everyField()))

	d := everyField()
	eachField(t, reflect.ValueOf(d).Elem(), "", func(path string, v reflect.Value) {
		if path == ".Allowed" { // the group's own
			return
		}
		old := reflect.New(v.Type()).Elem()
		old.Set(v)
		v.SetZero()
		if path == ".Request.Context.Now" {
			assert.Equal(t, base, r.inputHash(d), "the time tells no inputs apart")
		} else {
			assert.NotEqual(t, base, r.inputHash(d), "%s is not hashed", path)
		}
		v.Set(old)
	})
}

// eachField calls f with every field of v, those of the engine's own nested
// structs one by one.
func eachField(t *testing.T, v reflect.Value, path string, f func(string, reflect.Value)) {
	t.Helper()
	for i := range v.NumField() {
		p, fv := path+"."+v.Type().Field(i).Name, v.Field(i)
		switch fv.Interface().(type) {
		case cedar.DecisionRequest, cedar.Principal, cedar.Resource, cedar.RequestContext:
			eachField(t, fv, p, f)
		default:
			f(p, fv)
		}
	}
}

// BenchmarkRecordDecision is the recorder's cost on the request path, whose
// budget is 10 µs at p99 (specs/006-policy-replay).
func BenchmarkRecordDecision(b *testing.B) {
	r := testRecorder(&memWriter{})
	ds := make([]*cedar.RecordedDecision, 4096)
	for i := range ds {
		ds[i] = everyField()
		ds[i].Request.Principal.Subject = fmt.Sprintf("p%d", i%64)
		ds[i].Request.Resource.Key = fmt.Sprintf("k%d", i)
	}
	took := make([]time.Duration, 0, b.N)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		start := time.Now()
		r.RecordDecision(ds[i%len(ds)])
		took = append(took, time.Since(start))
	}
	slices.Sort(took)
	b.ReportMetric(float64(took[len(took)*99/100].Nanoseconds()), "p99-ns")
}
