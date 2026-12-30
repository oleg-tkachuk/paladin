package admin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/systemh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/tenanth"
	"github.com/oleg-tkachuk/paladin/backend/internal/platformstats"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
)

// Each case below fails if its condition in this package's shims is
// inverted or weakened — the survivors of an exhaustive mutation run.

// ─── converters ────────────────────────────────────────────────────────────

func TestConvertersAnswerNilWithNil(t *testing.T) {
	if bucketToProto(nil) != nil || auditEntryToProto(nil) != nil ||
		quotaToProto(nil) != nil || eventSubToProto(nil) != nil {
		t.Error("a nil domain value became a message")
	}
	if kind, cfg := sinkToConfig(nil); kind != "" || cfg != nil {
		t.Errorf("no sink: kind %q, config %s", kind, cfg)
	}
}

// A sink given is a sink used: an inverted nil guard would answer every real
// one as "no sink", and nil alone cannot tell, since the proto getter on a
// nil sink is nil-safe.
func TestSinkToConfigReadsAGivenSink(t *testing.T) {
	const url = "https://hooks.example.com/paladin"
	kind, cfg := sinkToConfig(&pb.EventSink{Target: &pb.EventSink_Http{Http: &pb.HttpSink{Url: url}}})
	if kind != "http" || !strings.Contains(string(cfg), url) {
		t.Errorf("kind %q, config %s", kind, cfg)
	}
}

func TestQuotaNameByScope(t *testing.T) {
	tenant := uuid.New()
	cases := []struct {
		name string
		q    admindomain.Quota
		want string
	}{
		{"tenant", admindomain.Quota{TenantID: tenant}, "tenants/" + tenant.String() + "/quota"},
		{"bucket", admindomain.Quota{BackendID: "b1", BucketName: "n1"}, "storageBackends/b1/buckets/n1/quota"},
		{"backend without a bucket", admindomain.Quota{BackendID: "b1"}, ""},
		{"bucket without a backend", admindomain.Quota{BucketName: "n1"}, ""},
	}
	for _, c := range cases {
		if got := quotaToProto(&c.q).GetName(); got != c.want {
			t.Errorf("%s: name %q, want %q", c.name, got, c.want)
		}
	}
}

// A quota never set carries the version SetQuota creates it at, and no usage: a
// zero would claim somebody counted.
func TestQuotaToProto_NeverSet(t *testing.T) {
	got := quotaToProto(&admindomain.Quota{TenantID: uuid.New()})
	if got.GetResourceVersion() != QuotaNoRowVersion || got.Usage != nil || got.UpdatedAt != nil {
		t.Errorf("never set = %v, want version %q and neither usage nor update time", got, QuotaNoRowVersion)
	}
	set := quotaToProto(&admindomain.Quota{QuotaID: uuid.New(), TenantID: uuid.New(), ResourceVersion: 3})
	if set.GetResourceVersion() != "3" || set.Usage == nil {
		t.Errorf("set = %v, want version 3 and its usage", set)
	}
}

func TestResourceNameHelpers(t *testing.T) {
	if _, err := backendIDFromName("storageBackends//x"); err == nil {
		t.Error("a backend name with an empty first segment and a child was accepted")
	}
	if got, err := backendIDFromName("storageBackends/b1"); err != nil || got != "b1" {
		t.Errorf("backendIDFromName = %q, %v", got, err)
	}
	if b, n := admindomain.SplitBucketCursor("b1/n1"); b != "b1" || n != "n1" {
		t.Errorf("SplitBucketCursor = %q, %q", b, n)
	}
}

func TestTenantLabels(t *testing.T) {
	got := tenantDomainToProto(&tenanth.Tenant{Labels: []byte(`{"team":"a"}`)}, 0).GetLabels()
	if got["team"] != "a" {
		t.Errorf("labels = %v", got)
	}
	// An unreadable blob is dropped, not half-applied. `len(Labels) > 0`
	// against `>= 0` is equivalent: Unmarshal of nothing fails the same way.
	if got := tenantDomainToProto(&tenanth.Tenant{Labels: []byte(`{`)}, 0).GetLabels(); got != nil {
		t.Errorf("unreadable labels = %v", got)
	}
}

func TestTimeFromPB(t *testing.T) {
	if !timeFromPB(nil).IsZero() {
		t.Error("no timestamp is not the zero time")
	}
	at := time.Unix(1_767_225_600, 0).UTC()
	if got := timeFromPB(timestamppb.New(at)); !got.Equal(at) {
		t.Errorf("timeFromPB = %v, want %v", got, at)
	}
}

// ─── buckets and backends ──────────────────────────────────────────────────

func TestListBucketsNarrowsToTheParentBackend(t *testing.T) {
	h := &recordingBuckets{}
	if _, err := (&BucketServer{H: h}).ListBuckets(context.Background(),
		&pb.ListBucketsRequest{Parent: "storageBackends/b1"}); err != nil {
		t.Fatal(err)
	}
	if h.listArgs.BackendID != "b1" {
		t.Errorf("BackendID = %q, want b1", h.listArgs.BackendID)
	}
}

type recordingBackendCreate struct {
	failingBackend
	got admindomain.StorageBackend
}

func (r *recordingBackendCreate) CreateBackend(_ context.Context, b admindomain.StorageBackend) (*admindomain.StorageBackend, error) {
	r.got = b
	return &b, nil
}

func TestCreateBackendTakesTheCheckedID(t *testing.T) {
	const id = "from-request"
	for name, body := range map[string]string{"the body names none": "", "the body repeats it": id} {
		h := &recordingBackendCreate{}
		req := &pb.CreateBackendRequest{BackendId: id, Backend: &pb.StorageBackend{BackendId: body}}
		if _, err := (&BackendServer{H: h}).CreateBackend(context.Background(), req); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if h.got.BackendID != id {
			t.Errorf("%s: id %q, want %q", name, h.got.BackendID, id)
		}
	}

	// Only backend_id's format is checked, so another in the body is refused
	// rather than registered unchecked.
	h := &recordingBackendCreate{}
	_, err := (&BackendServer{H: h}).CreateBackend(context.Background(),
		&pb.CreateBackendRequest{BackendId: id, Backend: &pb.StorageBackend{BackendId: "a/b"}})
	if connect.CodeOf(err) != connect.CodeInvalidArgument || h.got.BackendID != "" {
		t.Errorf("err = %v, registered %q; want InvalidArgument and nothing registered", err, h.got.BackendID)
	}
}

func TestRotateCredentialsRefusesABadGracePeriod(t *testing.T) {
	_, err := (&BackendServer{H: failingBackend{}}).RotateCredentials(context.Background(),
		&pb.RotateCredentialsRequest{Name: "storageBackends/b1", GracePeriod: "soon"})
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("err = %v, want InvalidArgument", err)
	}
}

// ─── quotas ────────────────────────────────────────────────────────────────

func TestResetUsageRoutesByScopeAndReportsTheReset(t *testing.T) {
	tenant := uuid.New()
	h := &recordingQuota{}
	_, err := (&QuotaServer{H: h}).ResetUsage(context.Background(),
		&pb.ResetUsageRequest{Name: "tenants/" + tenant.String() + "/quota"})
	if h.tenantScope != tenant {
		t.Errorf("tenant scope = %v, want %v", h.tenantScope, tenant)
	}
	// The read succeeds and the reset fails: the reset's error is the answer.
	if !errors.Is(err, errBoom) {
		t.Errorf("err = %v, want the reset's", err)
	}

	h = &recordingQuota{}
	_, _ = (&QuotaServer{H: h}).ResetUsage(context.Background(),
		&pb.ResetUsageRequest{Name: "storageBackends/b1/buckets/n1/quota"})
	if h.bucketScope != [2]string{"b1", "n1"} || h.tenantScope != uuid.Nil() {
		t.Errorf("bucket scope = %v, tenant = %v", h.bucketScope, h.tenantScope)
	}
}

// resettingQuota keeps a quota whose daily counters ResetUsage clears.
type resettingQuota struct {
	failingQuota
	q admindomain.Quota
}

func (r *resettingQuota) GetTenantQuota(context.Context, uuid.UUID) (*admindomain.Quota, error) {
	q := r.q
	return &q, nil
}

func (r *resettingQuota) ResetUsage(context.Context, uuid.UUID) error {
	r.q.UsageBytesToday, r.q.UsageObjectsToday = 0, 0
	return nil
}

// The response is the quota after the reset. It used to be the row loaded to
// find the quota id, so a caller saw the counters it had just cleared.
func TestResetUsageAnswersWithTheClearedCounters(t *testing.T) {
	const bytesToday, objectsToday = 900, 9
	h := &resettingQuota{q: admindomain.Quota{
		QuotaID: uuid.New(), UsageBytesToday: bytesToday, UsageObjectsToday: objectsToday,
	}}
	resp, err := (&QuotaServer{H: h}).ResetUsage(context.Background(),
		&pb.ResetUsageRequest{Name: "tenants/" + uuid.New().String() + "/quota"})
	if err != nil {
		t.Fatalf("ResetUsage: %v", err)
	}
	if u := resp.GetUsage(); u.GetBytesToday() != 0 || u.GetObjectsToday() != 0 {
		t.Errorf("response usage today = %d bytes / %d objects, want 0 / 0",
			u.GetBytesToday(), u.GetObjectsToday())
	}
}

func TestParseQuotaNameNeedsTheTenantsPrefix(t *testing.T) {
	if _, err := parseQuotaName("collections/" + uuid.New().String() + "/quota"); err == nil {
		t.Error("a three-segment name that is not a tenant's was read as one")
	}
}

// ─── event subscriptions ───────────────────────────────────────────────────

type slugTenants struct{ id uuid.UUID }

func (s slugTenants) GetTenantBySlug(context.Context, string) (*tenanth.Tenant, error) {
	if s.id == uuid.Nil() {
		return nil, errBoom
	}
	return &tenanth.Tenant{TenantID: s.id}, nil
}

func TestSubscriptionNameBySlug(t *testing.T) {
	sub := uuid.New()
	name := "tenants/acme/eventSubscriptions/" + sub.String()
	if _, _, err := (&EventSubscriptionServer{Tenants: slugTenants{}}).resolveSubscriptionName(context.Background(), name); !errors.Is(err, errBoom) {
		t.Errorf("an unresolvable slug: err = %v", err)
	}
	tenant := uuid.New()
	gotTenant, gotSub, err := (&EventSubscriptionServer{Tenants: slugTenants{id: tenant}}).resolveSubscriptionName(context.Background(), name)
	if err != nil || gotTenant != tenant || gotSub != sub {
		t.Errorf("resolved %v %v, %v", gotTenant, gotSub, err)
	}
}

func TestListSubscriptionsCursor(t *testing.T) {
	after := uuid.New()
	for tok, want := range map[string]uuid.UUID{after.String(): after, "": uuid.Nil()} {
		h := &recordingSubs{}
		if _, err := (&EventSubscriptionServer{H: h}).ListSubscriptions(context.Background(),
			&pb.ListSubscriptionsRequest{Page: &commonv1.PageRequest{PageToken: tok}}); err != nil {
			t.Fatal(err)
		}
		if h.args.AfterID != want {
			t.Errorf("token %q: AfterID %v, want %v", tok, h.args.AfterID, want)
		}
	}
}

func TestListSubscriptions_RefusesAMalformedPageToken(t *testing.T) {
	_, err := (&EventSubscriptionServer{H: &recordingSubs{}}).ListSubscriptions(t.Context(),
		&pb.ListSubscriptionsRequest{Page: &commonv1.PageRequest{PageToken: "not-a-uuid"}})
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("error %v, want invalid_argument: dropping the token answers the first page again", err)
	}
}

type deliveringSubs struct{ failingEventSubscription }

func (deliveringSubs) TestSubscription(context.Context, uuid.UUID, uuid.UUID) error { return nil }

func TestTestSubscriptionReportsDelivery(t *testing.T) {
	resp, err := (&EventSubscriptionServer{H: deliveringSubs{}}).TestSubscription(context.Background(),
		&pb.TestSubscriptionRequest{Name: "tenants/" + uuid.New().String() + "/eventSubscriptions/" + uuid.New().String()})
	if err != nil || !resp.GetDelivered() {
		t.Fatalf("delivered = %v, %v", resp, err)
	}
}

// ─── system ────────────────────────────────────────────────────────────────

type reportingSystem struct {
	failingSystem
	asked *platformstats.TenantPage
}

func (reportingSystem) DispatcherStats(context.Context) (*worker.DeliveryStats, bool, error) {
	return &worker.DeliveryStats{Pending: 3, Failed: 1}, true, nil
}

func (r reportingSystem) PlatformStats(_ context.Context, page platformstats.TenantPage) (*systemh.PlatformStatsResult, error) {
	*r.asked = page
	return &systemh.PlatformStatsResult{
		ControlPlane: &platformstats.ControlPlane{Tenants: platformstats.TenantCensus{Total: 4}},
		RLS: &platformstats.RLSCensus{Objects: platformstats.ObjectCensus{
			TotalCount: 7, TenantsCut: 2, TenantsNext: "next",
		}},
		RLSAvailable: true,
	}, nil
}

func TestSystemStatsCarryWhatTheHandlerReported(t *testing.T) {
	var asked platformstats.TenantPage
	srv := &SystemServer{H: reportingSystem{asked: &asked}}
	ds, err := srv.GetDispatcherStats(context.Background(), &pb.GetDispatcherStatsRequest{})
	if err != nil || ds.GetPending() != 3 || ds.GetFailed() != 1 {
		t.Errorf("dispatcher stats = %v, %v", ds, err)
	}
	ps, err := srv.GetPlatformStats(context.Background(), &pb.GetPlatformStatsRequest{
		TenantPage: &commonv1.PageRequest{PageSize: 3, PageToken: "cursor"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := (platformstats.TenantPage{Size: 3, After: "cursor"}); asked != want {
		t.Errorf("handler was asked for %+v, want %+v", asked, want)
	}
	if o := ps.GetRls().GetObjects(); o.GetTenantsNextPageToken() != "next" || o.GetTenantsTruncated() != 2 {
		t.Errorf("tenant page = next %q, truncated %d; want next, 2",
			o.GetTenantsNextPageToken(), o.GetTenantsTruncated())
	}
	if ps.GetTenants().GetTotal() != 4 {
		t.Errorf("tenant total = %d, want 4", ps.GetTenants().GetTotal())
	}
	if ps.GetRls().GetObjects().GetTotalCount() != 7 {
		t.Errorf("object total = %d, want 7", ps.GetRls().GetObjects().GetTotalCount())
	}
}

// signalRecorder answers PlatformStatsTenants with one labelled tenant and
// records what it was asked.
type signalRecorder struct {
	failingSystem
	signal *platformstats.Signal
	page   *platformstats.TenantPage
}

func (r signalRecorder) PlatformStatsTenants(_ context.Context, sig platformstats.Signal, page platformstats.TenantPage) (*systemh.SignalTenantsResult, error) {
	*r.signal, *r.page = sig, page
	const id = "11111111-1111-1111-1111-111111111111"
	return &systemh.SignalTenantsResult{
		Tenants: &platformstats.SignalTenants{
			Signal:       sig,
			Tenants:      []platformstats.TenantCount{{TenantID: id, Count: 4}},
			TenantsCut:   2,
			TenantsNext:  "next",
			Unattributed: 1,
		},
		TenantNames: map[string]systemh.TenantName{id: {Slug: "acme", DisplayName: "Acme"}},
	}, nil
}

func TestListPlatformStatsTenants_MapsEverySignal(t *testing.T) {
	for wire, want := range signalFromPB {
		t.Run(wire.String(), func(t *testing.T) {
			var gotSig platformstats.Signal
			var gotPage platformstats.TenantPage
			srv := &SystemServer{H: signalRecorder{signal: &gotSig, page: &gotPage}}
			res, err := srv.ListPlatformStatsTenants(context.Background(), &pb.ListPlatformStatsTenantsRequest{
				Signal: wire,
				Page:   &commonv1.PageRequest{PageSize: 3, PageToken: "cursor"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if gotSig != want {
				t.Errorf("handler asked for %q, want %q", gotSig, want)
			}
			if wantPage := (platformstats.TenantPage{Size: 3, After: "cursor"}); gotPage != wantPage {
				t.Errorf("handler asked for page %+v, want %+v", gotPage, wantPage)
			}
			m := res
			if len(m.GetTenants()) != 1 {
				t.Fatalf("tenants = %v, want one", m.GetTenants())
			}
			tn := m.GetTenants()[0]
			if tn.GetSlug() != "acme" || tn.GetDisplayName() != "Acme" || tn.GetCount() != 4 {
				t.Errorf("tenant = %v, want acme/Acme with 4", tn)
			}
			if m.GetPage().GetNextPageToken() != "next" || m.GetTenantsTruncated() != 2 || m.GetUnattributed() != 1 {
				t.Errorf("page = next %q truncated %d unattributed %d; want next, 2, 1",
					m.GetPage().GetNextPageToken(), m.GetTenantsTruncated(), m.GetUnattributed())
			}
		})
	}
	if len(signalFromPB) != len(pb.PlatformStatsSignal_name)-1 {
		t.Errorf("%d signals mapped, but the enum has %d besides UNSPECIFIED",
			len(signalFromPB), len(pb.PlatformStatsSignal_name)-1)
	}
}

func TestListPlatformStatsTenants_RefusesAnUnnamedSignal(t *testing.T) {
	var sig platformstats.Signal
	var page platformstats.TenantPage
	srv := &SystemServer{H: signalRecorder{signal: &sig, page: &page}}
	const unknownSignal = 99
	for _, wire := range []pb.PlatformStatsSignal{
		pb.PlatformStatsSignal_PLATFORM_STATS_SIGNAL_UNSPECIFIED, unknownSignal,
	} {
		_, err := srv.ListPlatformStatsTenants(context.Background(), &pb.ListPlatformStatsTenantsRequest{Signal: wire})
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("signal %v: err = %v, want InvalidArgument", wire, err)
		}
	}
	if sig != "" {
		t.Errorf("the handler was asked for %q", sig)
	}
}

// ─── tenant budgets ────────────────────────────────────────────────────────

func TestTenantBudgetSetForwardsThePeriodEnd(t *testing.T) {
	store := &fakeUsageStore{}
	end := time.Unix(1_767_225_600, 0).UTC()
	if _, err := newServer(store).SetTenantBudget(asPlatformAdmin(context.Background()), &pb.SetTenantBudgetRequest{
		TenantId: uuid.New().String(), PeriodEnd: timestamppb.New(end), BudgetCeiling: unlimitedIn(""),
	}); err != nil {
		t.Fatal(err)
	}
	if !store.lastSet.PeriodEnd.Equal(end) {
		t.Errorf("PeriodEnd = %v, want %v", store.lastSet.PeriodEnd, end)
	}
}

// The mutants an exhaustive run leaves, each equivalent — a test for any of
// them could not fail:
//
//   - tenant_server.go, `len(t.Labels) > 0` to `>= 0`: Unmarshal of nothing
//     fails as an empty blob would (TestTenantLabels).
//   - operation_server.go, `len(name) <= len(prefix)` to `<`: uuid.Parse("")
//     refuses the bare prefix too (TestOperationID).
//   - audit_server.go, decodeAuditCursor's `idx <= 0` to `< 0`: at idx 0 the
//     following time.Parse("") returns the same zero cursor.
//   - bucket_server.go and collection_server.go: `true` inside the text of an
//     error message ("pass force=true to bypass"), which changes only prose.
