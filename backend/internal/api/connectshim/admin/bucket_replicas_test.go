package admin

import (
	"context"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
)

// replicaHandler answers the replica calls and records what it was asked;
// every other call fails, as failingBucket's do.
type replicaHandler struct {
	failingBucket
	args     admindomain.ListFailedReplicasArgs
	filter   string
	page     []admindomain.FailedReplica
	next     *admindomain.ReplicaLocation
	one      *admindomain.ReplicaLocation
	all      bool
	redriven int64
}

func (h *replicaHandler) ListFailedReplicas(_ context.Context, args admindomain.ListFailedReplicasArgs, filter string) ([]admindomain.FailedReplica, *admindomain.ReplicaLocation, error) {
	h.args, h.filter = args, filter
	return h.page, h.next, nil
}

func (h *replicaHandler) RedriveReplica(_ context.Context, _, _ string, loc admindomain.ReplicaLocation) (int64, error) {
	h.one = &loc
	return h.redriven, nil
}

func (h *replicaHandler) RedriveFailedReplicas(context.Context, string, string) (int64, error) {
	h.all = true
	return h.redriven, nil
}

const replicaBucketName = "storageBackends/primary/buckets/b1"

// A page of failed replicas carries each one's location and state, and a
// token that resumes after the last; the token comes back as the location.
func TestListFailedReplicasPages(t *testing.T) {
	tenant := uuid.New()
	when := time.Date(2026, 11, 29, 1, 2, 3, 0, time.UTC)
	last := admindomain.ReplicaLocation{TenantID: tenant, Collection: "docs", Key: "a/b c"}
	h := &replicaHandler{
		page: []admindomain.FailedReplica{{
			ReplicaLocation: last, Attempts: 4, LastError: "SlowDown",
			NextAttemptAt: when, UpdatedAt: when.Add(-time.Minute), InFlight: true,
		}},
		next: &last,
	}
	s := &BucketServer{H: h}
	res, err := s.ListFailedReplicas(context.Background(), &pb.ListFailedReplicasRequest{
		Name: replicaBucketName, Filter: "attempts > 1", TenantId: tenant.String(),
		Page: &commonv1.PageRequest{PageSize: 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	if h.args.BackendID != "primary" || h.args.BucketName != "b1" || h.args.PageSize != 10 ||
		h.args.TenantID == nil || *h.args.TenantID != tenant || h.args.After != nil || h.filter != "attempts > 1" {
		t.Fatalf("asked %+v filter %q, want the first page of the bucket for the tenant", h.args, h.filter)
	}
	r := res.GetReplicas()[0]
	if r.GetLocation().GetTenantId() != tenant.String() || r.GetLocation().GetCollection() != "docs" ||
		r.GetLocation().GetKey() != "a/b c" || r.GetAttempts() != 4 || r.GetLastError() != "SlowDown" ||
		!r.GetNextAttemptAt().AsTime().Equal(when) || !r.GetUpdatedAt().AsTime().Equal(when.Add(-time.Minute)) || !r.GetInFlight() {
		t.Fatalf("replica = %v", r)
	}
	tok := res.GetPage().GetNextPageToken()
	if tok == "" {
		t.Fatal("a full page returned no token")
	}
	h.next = nil
	res, err = s.ListFailedReplicas(context.Background(), &pb.ListFailedReplicasRequest{
		Name: replicaBucketName, Page: &commonv1.PageRequest{PageToken: tok},
	})
	if err != nil || h.args.After == nil || *h.args.After != last || h.args.TenantID != nil {
		t.Fatalf("resumed after %v (tenant %v), %v; want after %v for every tenant", h.args.After, h.args.TenantID, err, last)
	}
	if res.GetPage().GetNextPageToken() != "" {
		t.Fatal("the last page returned a token")
	}
}

// What the shim refuses before asking the handler: a bucket name, a tenant
// or a page token it cannot read.
func TestListFailedReplicasRefusesBadInput(t *testing.T) {
	s := &BucketServer{H: &replicaHandler{}}
	for name, req := range map[string]*pb.ListFailedReplicasRequest{
		"bucket name": {Name: "buckets/b1"},
		"tenant":      {Name: replicaBucketName, TenantId: "acme"},
		"token":       {Name: replicaBucketName, Page: &commonv1.PageRequest{PageToken: "%%%"}},
		"token shape": {Name: replicaBucketName, Page: &commonv1.PageRequest{PageToken: "e30"}},
	} {
		if _, err := s.ListFailedReplicas(context.Background(), req); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, want InvalidArgument", name, err)
		}
	}
}

// A redrive names one replica or every failed one, never neither.
func TestRedriveReplicasTargets(t *testing.T) {
	tenant := uuid.New()
	h := &replicaHandler{redriven: 3}
	s := &BucketServer{H: h}
	res, err := s.RedriveReplicas(context.Background(), &pb.RedriveReplicasRequest{
		Name: replicaBucketName, Target: &pb.RedriveReplicasRequest_AllFailed{AllFailed: true},
	})
	if err != nil || !h.all || h.one != nil || res.GetRedriven() != 3 {
		t.Fatalf("all: %v, %v (all=%v one=%v)", res, err, h.all, h.one)
	}

	h.all = false
	res, err = s.RedriveReplicas(context.Background(), &pb.RedriveReplicasRequest{
		Name: replicaBucketName, Target: &pb.RedriveReplicasRequest_Replica{Replica: &pb.ReplicaLocation{
			TenantId: tenant.String(), Collection: "docs", Key: "a",
		}},
	})
	want := admindomain.ReplicaLocation{TenantID: tenant, Collection: "docs", Key: "a"}
	if err != nil || h.all || h.one == nil || *h.one != want || res.GetRedriven() != 3 {
		t.Fatalf("one: %v, %v (all=%v one=%v)", res, err, h.all, h.one)
	}

	for name, req := range map[string]*pb.RedriveReplicasRequest{
		"no target": {Name: replicaBucketName},
		"all false": {Name: replicaBucketName, Target: &pb.RedriveReplicasRequest_AllFailed{}},
		"tenant": {Name: replicaBucketName, Target: &pb.RedriveReplicasRequest_Replica{Replica: &pb.ReplicaLocation{
			TenantId: "acme", Collection: "docs", Key: "a",
		}}},
		"bucket name": {Name: "b1", Target: &pb.RedriveReplicasRequest_AllFailed{AllFailed: true}},
	} {
		h.all, h.one = false, nil
		if _, err := s.RedriveReplicas(context.Background(), req); connect.CodeOf(err) != connect.CodeInvalidArgument || h.all || h.one != nil {
			t.Errorf("%s: %v (all=%v one=%v), want InvalidArgument before the handler", name, err, h.all, h.one)
		}
	}
}

// A replica page token decodes back to the location it was minted from.
func TestReplicaCursorRoundTrip(t *testing.T) {
	for _, loc := range []admindomain.ReplicaLocation{
		{TenantID: uuid.New(), Collection: "docs", Key: "a/b/c"},
		{TenantID: uuid.New(), Collection: "c", Key: "é \n/"},
	} {
		got, err := decodeReplicaCursor(encodeReplicaCursor(loc))
		if err != nil || got != loc {
			t.Fatalf("round trip of %v = %v, %v", loc, got, err)
		}
	}
}
