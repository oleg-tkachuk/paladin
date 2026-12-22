package middleware

import (
	"context"
	"errors"
	"strings"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
)

type fakeQuotaReader struct {
	q   admindomain.Quota
	err error
}

func (f *fakeQuotaReader) GetTenant(_ context.Context, _ uuid.UUID) (admindomain.Quota, error) {
	return f.q, f.err
}

func (f *fakeQuotaReader) GetBucket(_ context.Context, _, _ string) (admindomain.Quota, error) {
	return admindomain.Quota{}, errors.New("no bucket quota")
}

type fakeUploadObjectRequest struct {
	sizeHint int64
}

func (r *fakeUploadObjectRequest) GetSizeHintBytes() int64 { return r.sizeHint }

func TestQuotaSoftCheckPassThroughOnNonUploadProc(t *testing.T) {
	q := NewQuotaSoftCheck(&fakeQuotaReader{q: admindomain.Quota{MaxTotalBytes: new(int64(100))}})
	if err := q.CheckUpload(context.Background(), "/some.other/Method", nil); err != nil {
		t.Fatalf("expected pass-through, got %v", err)
	}
}

func TestQuotaSoftCheckRejectsOverCap(t *testing.T) {
	tenantID := uuid.NewV7()
	ctx := auth.WithPrincipal(context.Background(), &auth.Principal{TenantID: tenantID})
	q := &QuotaSoftCheck{
		Reader: &fakeQuotaReader{q: admindomain.Quota{
			MaxTotalBytes:   new(int64(1000)),
			UsageTotalBytes: 950,
		}},
		UploadProcedures: map[string]struct{}{"/test/Upload": {}},
		Headroom:         0.05, // 5% → threshold 1050
	}
	// 950 + 200 = 1150 > 1050 → reject
	err := q.CheckUpload(ctx, "/test/Upload", &fakeUploadObjectRequest{sizeHint: 200})
	if err == nil {
		t.Fatal("expected reject, got nil")
	}
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Errorf("got code %v, want ResourceExhausted", connect.CodeOf(err))
	}
}

func TestQuotaSoftCheckAdmitsWithinHeadroom(t *testing.T) {
	tenantID := uuid.NewV7()
	ctx := auth.WithPrincipal(context.Background(), &auth.Principal{TenantID: tenantID})
	q := &QuotaSoftCheck{
		Reader: &fakeQuotaReader{q: admindomain.Quota{
			MaxTotalBytes:   new(int64(1000)),
			UsageTotalBytes: 950,
		}},
		UploadProcedures: map[string]struct{}{"/test/Upload": {}},
		Headroom:         0.10, // 10% → threshold 1100
	}
	// 950 + 100 = 1050 ≤ 1100 → admit
	if err := q.CheckUpload(ctx, "/test/Upload", &fakeUploadObjectRequest{sizeHint: 100}); err != nil {
		t.Errorf("expected admit, got %v", err)
	}
}

func TestQuotaSoftCheckObjectCountCap(t *testing.T) {
	tenantID := uuid.NewV7()
	ctx := auth.WithPrincipal(context.Background(), &auth.Principal{TenantID: tenantID})
	q := &QuotaSoftCheck{
		Reader: &fakeQuotaReader{q: admindomain.Quota{
			MaxObjectCount:   new(int64(5)),
			UsageObjectCount: 5,
		}},
		UploadProcedures: map[string]struct{}{"/test/Upload": {}},
	}
	err := q.CheckUpload(ctx, "/test/Upload", &fakeUploadObjectRequest{sizeHint: 1})
	if err == nil {
		t.Fatal("expected reject, got nil")
	}
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Errorf("got code %v, want ResourceExhausted", connect.CodeOf(err))
	}
}

func TestQuotaSoftCheckMissingQuotaIsUnlimited(t *testing.T) {
	tenantID := uuid.NewV7()
	ctx := auth.WithPrincipal(context.Background(), &auth.Principal{TenantID: tenantID})
	q := &QuotaSoftCheck{
		Reader:           &fakeQuotaReader{err: errors.New("not found")},
		UploadProcedures: map[string]struct{}{"/test/Upload": {}},
	}
	if err := q.CheckUpload(ctx, "/test/Upload", &fakeUploadObjectRequest{sizeHint: 1 << 30}); err != nil {
		t.Errorf("missing quota should pass, got %v", err)
	}
}

// ─── Per-day caps ───────────────────────────────────────────────────────────
//
// max_bytes_per_day / max_objects_per_day were stored, incremented and
// (since the reconciler landed) rolled at midnight, but nothing ever
// compared against them — an operator who set a daily budget got a number
// that moved and rejected nothing. These cover the enforcement.

const uploadProc = "/paladin.data.v1.ObjectService/UploadObject"

func tenantCtx(t *testing.T) context.Context {
	t.Helper()
	return auth.WithPrincipal(context.Background(),
		&auth.Principal{TenantID: uuid.NewV7()})
}

// gated builds an interceptor whose only gated procedure is UploadObject,
// with headroom off so thresholds are exact and the assertions read as the
// arithmetic they are.
func gated(reader QuotaReader) *QuotaSoftCheck {
	return &QuotaSoftCheck{
		Reader:           reader,
		UploadProcedures: map[string]struct{}{uploadProc: {}},
	}
}

func TestQuotaSoftCheck_DailyByteCapRejects(t *testing.T) {
	ctx := tenantCtx(t)
	q := gated(&fakeQuotaReader{q: admindomain.Quota{
		MaxBytesPerDay:  new(int64(1000)),
		UsageBytesToday: 900,
	}})

	err := q.CheckUpload(ctx, uploadProc, &fakeUploadObjectRequest{sizeHint: 200})
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("code = %v, want ResourceExhausted", connect.CodeOf(err))
	}
	if !strings.Contains(err.Error(), "max_bytes_per_day") {
		t.Errorf("message %q should name the cap that rejected", err)
	}
}

func TestQuotaSoftCheck_DailyByteCapAdmitsUnderBudget(t *testing.T) {
	ctx := tenantCtx(t)
	q := gated(&fakeQuotaReader{q: admindomain.Quota{
		MaxBytesPerDay:  new(int64(1000)),
		UsageBytesToday: 900,
	}})
	// 900 + 100 = 1000, exactly at the cap — the comparison is strict `>`,
	// so the request that lands the budget precisely on its limit is the
	// last one admitted.
	if err := q.CheckUpload(ctx, uploadProc, &fakeUploadObjectRequest{sizeHint: 100}); err != nil {
		t.Errorf("expected admit at exactly the cap, got %v", err)
	}
}

// Headroom exists to absorb concurrent presigns racing a lagging counter.
// It applies to byte caps in both scopes and both time windows.
func TestQuotaSoftCheck_DailyByteCapHonoursHeadroom(t *testing.T) {
	ctx := tenantCtx(t)
	q := gated(&fakeQuotaReader{q: admindomain.Quota{
		MaxBytesPerDay:  new(int64(1000)),
		UsageBytesToday: 950,
	}})
	q.Headroom = 0.10 // threshold 1100

	if err := q.CheckUpload(ctx, uploadProc, &fakeUploadObjectRequest{sizeHint: 100}); err != nil {
		t.Errorf("950+100 = 1050 is inside the 1100 headroom; got %v", err)
	}
	if err := q.CheckUpload(ctx, uploadProc, &fakeUploadObjectRequest{sizeHint: 200}); err == nil {
		t.Error("950+200 = 1150 exceeds the 1100 headroom; want reject")
	}
}

func TestQuotaSoftCheck_DailyObjectCapRejects(t *testing.T) {
	ctx := tenantCtx(t)
	q := gated(&fakeQuotaReader{q: admindomain.Quota{
		MaxObjectsPerDay:  new(int64(5)),
		UsageObjectsToday: 5,
	}})

	err := q.CheckUpload(ctx, uploadProc, &fakeUploadObjectRequest{sizeHint: 1})
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("code = %v, want ResourceExhausted", connect.CodeOf(err))
	}
	if !strings.Contains(err.Error(), "max_objects_per_day") {
		t.Errorf("message %q should name the cap that rejected", err)
	}
}

// Count caps are exact — headroom is for byte caps raced by concurrent
// presigns, and silently letting a 5-object budget admit a 6th would be a
// surprising reading of "5".
func TestQuotaSoftCheck_DailyObjectCapIgnoresHeadroom(t *testing.T) {
	ctx := tenantCtx(t)
	q := gated(&fakeQuotaReader{q: admindomain.Quota{
		MaxObjectsPerDay:  new(int64(5)),
		UsageObjectsToday: 5,
	}})
	q.Headroom = 0.50

	if err := q.CheckUpload(ctx, uploadProc, &fakeUploadObjectRequest{sizeHint: 1}); err == nil {
		t.Error("count caps must not get headroom slack")
	}
}

// A quota row with only lifetime caps set must not be affected by the new
// daily comparisons — the zero value of a daily cap means "no cap", and a
// tenant with a big lifetime budget and no daily budget must keep working.
func TestQuotaSoftCheck_UnsetDailyCapsAreUnlimited(t *testing.T) {
	ctx := tenantCtx(t)
	q := gated(&fakeQuotaReader{q: admindomain.Quota{
		MaxTotalBytes:     new(int64(1 << 40)),
		UsageBytesToday:   1 << 30,
		UsageObjectsToday: 1_000_000,
	}})

	if err := q.CheckUpload(ctx, uploadProc, &fakeUploadObjectRequest{sizeHint: 1 << 20}); err != nil {
		t.Errorf("unset daily caps must not reject, got %v", err)
	}
}

// ─── Regenerate-URL is not a create ─────────────────────────────────────────

type fakeRegenerateRequest struct{ name string }

func (r *fakeRegenerateRequest) GetName() string { return r.name }

// RegenerateUploadUrl re-binds a presigned PUT to an EXISTING pending row.
// Counting it as a new object would let a client burn its object budget by
// retrying a presign, and would double-count against the daily budget.
func TestQuotaSoftCheck_RegenerateDoesNotConsumeObjectSlots(t *testing.T) {
	ctx := tenantCtx(t)
	q := &QuotaSoftCheck{
		Reader: &fakeQuotaReader{q: admindomain.Quota{
			MaxObjectCount:    new(int64(5)),
			UsageObjectCount:  5,
			MaxObjectsPerDay:  new(int64(5)),
			UsageObjectsToday: 5,
		}},
		UploadProcedures: map[string]struct{}{regenerateUploadURLProc: {}},
	}

	err := q.CheckUpload(ctx, regenerateUploadURLProc,
		&fakeRegenerateRequest{name: "tenants/" + uuid.New().String() + "/collections/ok/objects/abc"})
	if err != nil {
		t.Errorf("regenerate must not consume an object slot, got %v", err)
	}
}

// ...but a regenerate on a tenant that is over its BYTE cap still rejects,
// because those bytes are already stored. Size hint is 0 for this
// procedure, so the check is against current usage alone.
func TestQuotaSoftCheck_RegenerateStillHonoursByteCap(t *testing.T) {
	ctx := tenantCtx(t)
	q := &QuotaSoftCheck{
		Reader: &fakeQuotaReader{q: admindomain.Quota{
			MaxTotalBytes:   new(int64(1000)),
			UsageTotalBytes: 2000,
		}},
		UploadProcedures: map[string]struct{}{regenerateUploadURLProc: {}},
	}

	if err := q.CheckUpload(ctx, regenerateUploadURLProc, &fakeRegenerateRequest{name: "ok"}); err == nil {
		t.Error("want reject: usage is already double the byte cap")
	}
}

// ─── Bucket-scoped enforcement ──────────────────────────────────────────────
//
// Bucket quota rows existed, were settable, and (once the reconciler
// landed) carried correct usage — but QuotaSoftCheck only read GetTenant,
// so a bucket cap rejected nothing. These cover the second scope.

// scopedReader answers tenant and bucket scopes independently so a test can
// assert which one rejected, and records what bucket it was asked about.
type scopedReader struct {
	tenant     admindomain.Quota
	tenantErr  error
	bucket     admindomain.Quota
	bucketErr  error
	askedBEnd  string
	askedBcket string
}

func (s *scopedReader) GetTenant(context.Context, uuid.UUID) (admindomain.Quota, error) {
	return s.tenant, s.tenantErr
}

func (s *scopedReader) GetBucket(_ context.Context, backendID, bucketName string) (admindomain.Quota, error) {
	s.askedBEnd, s.askedBcket = backendID, bucketName
	return s.bucket, s.bucketErr
}

type fakeBindings struct {
	backendID string
	bucket    string
	err       error
	calls     int
	askedKey  string
}

func (f *fakeBindings) LookupBucket(_ context.Context, _ uuid.UUID, collection string, _ bucketgate.Access) (string, string, error) {
	f.calls++
	f.askedKey = collection
	return f.backendID, f.bucket, f.err
}

type fakeUploadWithParent struct {
	parent   string
	sizeHint int64
}

func (r *fakeUploadWithParent) GetParent() string       { return r.parent }
func (r *fakeUploadWithParent) GetSizeHintBytes() int64 { return r.sizeHint }

func TestQuotaSoftCheck_BucketCapRejects(t *testing.T) {
	ctx := tenantCtx(t)
	reader := &scopedReader{
		tenantErr: errors.New("no tenant quota"), // tenant unlimited
		bucket:    admindomain.Quota{MaxTotalBytes: new(int64(1000)), UsageTotalBytes: 950},
	}
	bindings := &fakeBindings{backendID: "primary", bucket: "bkt-1"}
	q := gated(reader)
	q.WithBucketScope(bindings)

	err := q.CheckUpload(ctx, uploadProc,
		&fakeUploadWithParent{parent: "tenants/" + uuid.New().String() + "/collections/ok-1", sizeHint: 200})
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("code = %v, want ResourceExhausted", connect.CodeOf(err))
	}
	// The message must say which scope stopped them — the whole point of
	// having two.
	if !strings.HasPrefix(err.Error(), "resource_exhausted: bucket quota exceeded") {
		t.Errorf("message %q should attribute the rejection to the bucket scope", err)
	}
	if bindings.askedKey != "ok-1" {
		t.Errorf("resolved collection = %q, want ok-1", bindings.askedKey)
	}
	if reader.askedBEnd != "primary" || reader.askedBcket != "bkt-1" {
		t.Errorf("read quota for (%q,%q), want (primary,bkt-1)",
			reader.askedBEnd, reader.askedBcket)
	}
}

// Tenant scope is evaluated first, so when both are exhausted the tenant
// message wins — that is the cap an operator more likely set deliberately.
func TestQuotaSoftCheck_TenantScopeReportedFirst(t *testing.T) {
	ctx := tenantCtx(t)
	q := gated(&scopedReader{
		tenant: admindomain.Quota{MaxTotalBytes: new(int64(10)), UsageTotalBytes: 100},
		bucket: admindomain.Quota{MaxTotalBytes: new(int64(10)), UsageTotalBytes: 100},
	})
	q.WithBucketScope(&fakeBindings{backendID: "primary", bucket: "bkt-1"})

	err := q.CheckUpload(ctx, uploadProc, &fakeUploadWithParent{parent: "ok-1", sizeHint: 1})
	if err == nil || !strings.Contains(err.Error(), "tenant quota exceeded") {
		t.Errorf("err = %v, want the tenant-scope message", err)
	}
}

// A canonical (shape A) name already carries the binding, so the interceptor
// must not spend a database round-trip re-deriving it.
func TestQuotaSoftCheck_CanonicalNameSkipsBindingLookup(t *testing.T) {
	ctx := tenantCtx(t)
	reader := &scopedReader{
		tenantErr: errors.New("none"),
		bucket:    admindomain.Quota{MaxObjectCount: new(int64(1)), UsageObjectCount: 5},
	}
	bindings := &fakeBindings{}
	q := gated(reader)
	q.WithBucketScope(bindings)

	name := "storageBackends/be-2/buckets/bkt-2/tenants/" + uuid.New().String() + "/collections/ok-9"
	if err := q.CheckUpload(ctx, uploadProc, &fakeUploadWithParent{parent: name, sizeHint: 1}); err == nil {
		t.Fatal("want reject from the bucket object-count cap")
	}
	if bindings.calls != 0 {
		t.Errorf("binding lookup called %d times for a canonical name, want 0", bindings.calls)
	}
	if reader.askedBEnd != "be-2" || reader.askedBcket != "bkt-2" {
		t.Errorf("read quota for (%q,%q), want (be-2,bkt-2)", reader.askedBEnd, reader.askedBcket)
	}
}

// Every way the bucket lookup can fail must fail OPEN. A routing problem is
// the handler's to report accurately; surfacing it here as
// ResourceExhausted would tell the caller to delete data that isn't the
// problem.
func TestQuotaSoftCheck_BucketResolutionFailuresFailOpen(t *testing.T) {
	overCap := admindomain.Quota{MaxTotalBytes: new(int64(1)), UsageTotalBytes: 999}

	cases := []struct {
		name     string
		bindings BucketBindingLookup
		reader   *scopedReader
		msg      any
	}{
		{
			name:     "no bindings wired",
			bindings: nil,
			reader:   &scopedReader{tenantErr: errors.New("none"), bucket: overCap},
			msg:      &fakeUploadWithParent{parent: "ok-1", sizeHint: 1},
		},
		{
			name:     "request carries no object key name",
			bindings: &fakeBindings{backendID: "primary", bucket: "bkt-1"},
			reader:   &scopedReader{tenantErr: errors.New("none"), bucket: overCap},
			msg:      &fakeUploadObjectRequest{sizeHint: 1}, // no parent / name
		},
		{
			name:     "object key is unbound",
			bindings: &fakeBindings{err: errors.New("collection not found")},
			reader:   &scopedReader{tenantErr: errors.New("none"), bucket: overCap},
			msg:      &fakeUploadWithParent{parent: "ok-1", sizeHint: 1},
		},
		{
			name:     "bucket has no quota row",
			bindings: &fakeBindings{backendID: "primary", bucket: "bkt-1"},
			reader:   &scopedReader{tenantErr: errors.New("none"), bucketErr: errors.New("no row")},
			msg:      &fakeUploadWithParent{parent: "ok-1", sizeHint: 1},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tenantCtx(t)
			q := gated(tc.reader)
			q.Bindings = tc.bindings
			if err := q.CheckUpload(ctx, uploadProc, tc.msg); err != nil {
				t.Errorf("want pass-through, got %v", err)
			}
		})
	}
}

// The daily caps apply to the bucket scope too — the check is the same
// function, and this pins that so a future refactor can't quietly make
// daily budgets tenant-only.
func TestQuotaSoftCheck_BucketDailyCapRejects(t *testing.T) {
	ctx := tenantCtx(t)
	q := gated(&scopedReader{
		tenantErr: errors.New("none"),
		bucket:    admindomain.Quota{MaxObjectsPerDay: new(int64(2)), UsageObjectsToday: 2},
	})
	q.WithBucketScope(&fakeBindings{backendID: "primary", bucket: "bkt-1"})

	err := q.CheckUpload(ctx, uploadProc, &fakeUploadWithParent{parent: "ok-1", sizeHint: 1})
	if err == nil || !strings.Contains(err.Error(), "bucket daily quota exceeded") {
		t.Errorf("err = %v, want a bucket-scope daily rejection", err)
	}
}

// tenantRecordingReader answers the tenant scope per tenant, recording which
// tenant it was asked about and under which acting tenant.
type tenantRecordingReader struct {
	byTenant map[uuid.UUID]admindomain.Quota
	asked    uuid.UUID
	acting   uuid.UUID
}

func (r *tenantRecordingReader) GetTenant(ctx context.Context, tenant uuid.UUID) (admindomain.Quota, error) {
	r.asked = tenant
	r.acting, _ = auth.ActingTenant(ctx)
	if q, ok := r.byTenant[tenant]; ok {
		return q, nil
	}
	return admindomain.Quota{}, errors.New("no quota")
}

func (r *tenantRecordingReader) GetBucket(context.Context, string, string) (admindomain.Quota, error) {
	return admindomain.Quota{}, errors.New("no bucket quota")
}

// A platform admin uploading into another tenant writes into that tenant
// (ADR-0022), so that tenant's caps apply, read under its scope. Anyone
// else is counted against its own tenant: naming another one is refused
// further in.
func TestQuotaSoftCheck_CountsAnAdminUploadAgainstTheNamedTenant(t *testing.T) {
	own, target := uuid.New(), uuid.New()
	full := admindomain.Quota{MaxTotalBytes: new(int64(100)), UsageTotalBytes: 100}
	upload := &fakeUploadWithParent{parent: "tenants/" + target.String() + "/collections/docs", sizeHint: 1}

	for name, tc := range map[string]struct {
		roles     []string
		wantAsked uuid.UUID
		wantErr   bool
	}{
		"a platform admin": {[]string{"platform.admin"}, target, true},
		"anyone else":      {[]string{"tenant.admin"}, own, false},
	} {
		t.Run(name, func(t *testing.T) {
			reader := &tenantRecordingReader{byTenant: map[uuid.UUID]admindomain.Quota{target: full}}
			q := &QuotaSoftCheck{Reader: reader, UploadProcedures: map[string]struct{}{"/test/Upload": {}}}
			ctx := auth.WithPrincipal(context.Background(), &auth.Principal{TenantID: own, Roles: tc.roles})
			err := q.CheckUpload(ctx, "/test/Upload", upload)
			if reader.asked != tc.wantAsked {
				t.Errorf("tenant quota read for %v, want %v", reader.asked, tc.wantAsked)
			}
			if (err != nil) != tc.wantErr {
				t.Errorf("err = %v, want rejected=%v", err, tc.wantErr)
			}
			if tc.wantErr && reader.acting != target {
				t.Errorf("the target's quota was read acting on %v, want the target", reader.acting)
			}
		})
	}
}

// A nil cap is no cap; a cap of 0 refuses the first byte and the first
// object, headroom or not. 0 used to mean "no cap", which made a quota that
// stops all writes impossible to set.
func TestQuotaSoftCheckZeroCapRefusesAndNilAdmits(t *testing.T) {
	const headroom = 0.5
	ctx := auth.WithPrincipal(context.Background(), &auth.Principal{TenantID: uuid.NewV7()})
	for name, tc := range map[string]struct {
		quota  admindomain.Quota
		refuse bool
	}{
		"no caps":              {admindomain.Quota{}, false},
		"zero total bytes":     {admindomain.Quota{MaxTotalBytes: new(int64(0))}, true},
		"zero object count":    {admindomain.Quota{MaxObjectCount: new(int64(0))}, true},
		"zero bytes per day":   {admindomain.Quota{MaxBytesPerDay: new(int64(0))}, true},
		"zero objects per day": {admindomain.Quota{MaxObjectsPerDay: new(int64(0))}, true},
	} {
		q := &QuotaSoftCheck{
			Reader:           &fakeQuotaReader{q: tc.quota},
			UploadProcedures: map[string]struct{}{"/test/Upload": {}},
			Headroom:         headroom,
		}
		err := q.CheckUpload(ctx, "/test/Upload", &fakeUploadObjectRequest{sizeHint: 1})
		if refused := connect.CodeOf(err) == connect.CodeResourceExhausted; refused != tc.refuse {
			t.Errorf("%s: err = %v, want refused=%v", name, err, tc.refuse)
		}
	}
}

// fakeKeys answers LiveCollision with taken or err, and records the key and
// collection it was asked about.
type fakeKeys struct {
	taken      bool
	err        error
	askedKey   string
	askedColl  string
	askedCalls int
}

func (f *fakeKeys) LiveCollision(_ context.Context, _ uuid.UUID, collection, key string) (bool, error) {
	f.askedCalls++
	f.askedColl, f.askedKey = collection, key
	return f.taken, f.err
}

type fakeUploadWithKey struct {
	fakeUploadWithParent
	key string
}

func (r *fakeUploadWithKey) GetKey() string { return r.key }

// A tenant at its object caps may still upload a new version of a key it
// holds: a version stores bytes, not another object (ADR-0054). Any upload
// the lookup cannot place as a version counts as an object and is refused.
func TestQuotaSoftCheck_NewVersionTakesNoObjectSlot(t *testing.T) {
	atCaps := admindomain.Quota{
		MaxObjectCount: new(int64(5)), UsageObjectCount: 5,
		MaxObjectsPerDay: new(int64(5)), UsageObjectsToday: 5,
	}
	parent := "tenants/" + uuid.New().String() + "/collections/ok-1"
	for name, tc := range map[string]struct {
		keys    *fakeKeys
		key     string
		refused bool
	}{
		"a live key is a version":      {&fakeKeys{taken: true}, "doc.txt", false},
		"a free key is an object":      {&fakeKeys{}, "doc.txt", true},
		"no key named is an object":    {&fakeKeys{taken: true}, "", true},
		"a failed lookup is an object": {&fakeKeys{taken: true, err: errors.New("down")}, "doc.txt", true},
		"no lookup wired is an object": {nil, "doc.txt", true},
	} {
		t.Run(name, func(t *testing.T) {
			q := gated(&fakeQuotaReader{q: atCaps})
			if tc.keys != nil {
				q.WithKeyLookup(tc.keys)
			}
			err := q.CheckUpload(tenantCtx(t), uploadProc,
				&fakeUploadWithKey{fakeUploadWithParent{parent: parent, sizeHint: 1}, tc.key})
			if refused := connect.CodeOf(err) == connect.CodeResourceExhausted; refused != tc.refused {
				t.Fatalf("refused = %v (%v), want %v", refused, err, tc.refused)
			}
			if tc.keys != nil && tc.key != "" && (tc.keys.askedColl != "ok-1" || tc.keys.askedKey != tc.key) {
				t.Errorf("looked up %q in %q, want %q in ok-1", tc.keys.askedKey, tc.keys.askedColl, tc.key)
			}
		})
	}
}

// A new version still counts its bytes against the byte caps.
func TestQuotaSoftCheck_NewVersionCountsItsBytes(t *testing.T) {
	q := gated(&fakeQuotaReader{q: admindomain.Quota{MaxTotalBytes: new(int64(10)), UsageTotalBytes: 10}})
	q.WithKeyLookup(&fakeKeys{taken: true})
	err := q.CheckUpload(tenantCtx(t), uploadProc,
		&fakeUploadWithKey{fakeUploadWithParent{parent: "tenants/" + uuid.New().String() + "/collections/ok-1", sizeHint: 1}, "doc.txt"})
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("code = %v, want ResourceExhausted", connect.CodeOf(err))
	}
}

// A regenerate is not looked up: it creates nothing either way.
func TestQuotaSoftCheck_RegenerateLooksUpNoKey(t *testing.T) {
	keys := &fakeKeys{}
	q := NewQuotaSoftCheck(&fakeQuotaReader{q: admindomain.Quota{}}).WithKeyLookup(keys)
	if err := q.CheckUpload(tenantCtx(t), regenerateUploadURLProc, &fakeRegenerateRequest{name: "x"}); err != nil {
		t.Fatalf("regenerate: %v", err)
	}
	if keys.askedCalls != 0 {
		t.Errorf("a regenerate looked up %d keys", keys.askedCalls)
	}
}
