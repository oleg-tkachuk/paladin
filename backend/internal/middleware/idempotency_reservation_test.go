package middleware

import (
	"context"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/unary/unarytest"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1/paladindatav1connect"
	iamv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/iam/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/iam/v1/paladiniamv1connect"
)

// heldSettings runs UpdateMine until the test lets it finish.
type heldSettings struct {
	paladiniamv1connect.UnimplementedUserSettingsServiceHandler
	entered chan struct{}
	finish  chan struct{}
}

func (s *heldSettings) UpdateMine(context.Context, *iamv1.UpdateMineRequest) (*iamv1.UserSettings, error) {
	s.entered <- struct{}{}
	<-s.finish
	return &iamv1.UserSettings{Name: "users/me/settings"}, nil
}

func newHeldServer(store IdempotencyStore) (paladiniamv1connect.UserSettingsServiceClient, *heldSettings) {
	svc := &heldSettings{entered: make(chan struct{}, 2), finish: make(chan struct{})}
	return paladiniamv1connect.NewUserSettingsServiceClient(unarytest.Client(func(s *connect.Server) {
		paladiniamv1connect.RegisterUserSettingsServiceHandler(s, svc)
	}, NewIdempotencyInterceptor(store, IdempotencyConfig{TTL: time.Minute}))), svc
}

// Two calls with one key that overlap used to run the handler twice: neither
// found a response to replay. The second is told to retry, and then gets the
// first one's response.
func TestConcurrentCallsWithOneKeyRunOnce(t *testing.T) {
	client, svc := newHeldServer(newMemStore())
	ctx := withIdempotencyKey(principalCtx(uuid.New()), "k")

	first := make(chan error, 1)
	go func() {
		_, err := client.UpdateMine(ctx, &iamv1.UpdateMineRequest{})
		first <- err
	}()
	<-svc.entered

	_, err := client.UpdateMine(ctx, &iamv1.UpdateMineRequest{})
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("a call while the first runs = %v, want Unavailable", err)
	}
	close(svc.finish)
	if err := <-first; err != nil {
		t.Fatalf("first call: %v", err)
	}
	if _, err := client.UpdateMine(ctx, &iamv1.UpdateMineRequest{}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if len(svc.entered) != 0 {
		t.Error("the handler ran a second time")
	}
}

// finishedMeanwhile has the first call's response only from the second lookup
// on: it finished between the retry's lookup and its reservation.
type finishedMeanwhile struct {
	*memStore
	gets int
}

func (s *finishedMeanwhile) Get(ctx context.Context, k IdempotencyKey) (IdempotencyRecord, bool, error) {
	s.gets++
	if s.gets == 1 {
		return IdempotencyRecord{}, false, nil
	}
	return s.memStore.Get(ctx, k)
}

func TestResponseKeptBeforeTheReservationIsReplayed(t *testing.T) {
	store := newMemStore()
	client, svc, ctx := newSystemServer(t, store, IdempotencyConfig{})
	ctx = withIdempotencyKey(ctx, "k")
	if _, err := client.UpdateMine(ctx, &iamv1.UpdateMineRequest{}); err != nil {
		t.Fatal(err)
	}
	client, late, _ := newSystemServer(t, &finishedMeanwhile{memStore: store}, IdempotencyConfig{})
	if _, err := client.UpdateMine(ctx, &iamv1.UpdateMineRequest{}); err != nil {
		t.Fatal(err)
	}
	if svc.calls != 1 || late.calls != 0 {
		t.Errorf("the handler ran %d and %d times, want 1 and 0", svc.calls, late.calls)
	}
	if len(store.held) != 0 {
		t.Error("the replay kept its reservation")
	}
}

// A failed call gives its key back, so its retry runs at once.
func TestFailedCallReleasesItsKey(t *testing.T) {
	store := newMemStore()
	client, svc, ctx := newSystemServer(t, store, IdempotencyConfig{})
	svc.failOnce = true
	if _, err := client.UpdateMine(withIdempotencyKey(ctx, "k"), &iamv1.UpdateMineRequest{}); err == nil {
		t.Fatal("the first call must fail")
	}
	if len(store.held) != 0 {
		t.Error("a failed call kept its reservation")
	}
}

// A client that gave up is the one that will retry, so its response is kept.
func TestResponseIsKeptForACallerThatLeft(t *testing.T) {
	store := newMemStore()
	i := &idempotencyInterceptor{store: store, cfg: IdempotencyConfig{TTL: time.Minute}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !i.keep(ctx, IdempotencyKey{Key: "k"}, uuid.New(), nil, &iamv1.UserSettings{}) || len(store.data) != 1 {
		t.Error("the response was not kept")
	}
}

// A replay runs no Cedar check, so one caller's key must not read another
// caller's response.
func TestKeyOfAnotherPrincipalIsNotReplayed(t *testing.T) {
	client, svc, _ := newSystemServer(t, newMemStore(), IdempotencyConfig{})
	tenant := uuid.New()
	for _, p := range []*auth.Principal{
		{TenantID: tenant, Subject: "alice", Kind: auth.PrincipalKindUser},
		{TenantID: tenant, Subject: "bob", Kind: auth.PrincipalKindUser},
		{TenantID: tenant, Subject: "bob", Kind: auth.PrincipalKindApiKey},
	} {
		ctx := withIdempotencyKey(auth.WithPrincipal(context.Background(), p), "k")
		if _, err := client.UpdateMine(ctx, &iamv1.UpdateMineRequest{}); err != nil {
			t.Fatal(err)
		}
	}
	if svc.calls != 3 {
		t.Errorf("the handler ran %d times, want once per principal", svc.calls)
	}
}

// A signed URL is never memoised, whatever a caller configures.
func TestPresigningIsSkipped(t *testing.T) {
	for _, proc := range []string{
		paladindatav1connect.ObjectServiceDownloadObjectProcedure,
		paladindatav1connect.PresignServicePresignDownloadProcedure,
		paladindatav1connect.MultipartUploadServicePresignPartProcedure,
	} {
		if !presigningProcedures[proc] {
			t.Errorf("%s would store a signed URL in idempotency_keys", proc)
		}
		if requiresIdempotencyKey(proc) {
			t.Errorf("%s requires a key it ignores", proc)
		}
	}
}
