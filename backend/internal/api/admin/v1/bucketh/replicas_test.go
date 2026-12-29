package bucketh

import (
	"context"
	"slices"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	celpkg "github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
)

// redriveCall is one redrive the handler asked of the repository: the tenant
// the call acted as, and the tenant and location it named.
type redriveCall struct {
	acting   uuid.UUID
	crossRd  bool
	tenantID uuid.UUID
	loc      *admindomain.ReplicaLocation
}

// fakeReplicas records what the handler asks of the replica repository.
type fakeReplicas struct {
	page    []admindomain.FailedReplica
	next    *admindomain.ReplicaLocation
	listErr error
	// rest is the page after next, and restNext where the one after it starts.
	rest     []admindomain.FailedReplica
	restNext *admindomain.ReplicaLocation
	listCtx  context.Context
	args     admindomain.ListFailedReplicasArgs

	tenants    []uuid.UUID
	tenantsErr error
	tenantsCtx context.Context
	// redriven is how many rows each tenant's redrive makes due.
	redriven   map[uuid.UUID]int64
	redriveErr error
	calls      []redriveCall
}

func (f *fakeReplicas) ListFailedReplicas(ctx context.Context, args admindomain.ListFailedReplicasArgs) ([]admindomain.FailedReplica, *admindomain.ReplicaLocation, error) {
	f.listCtx, f.args = ctx, args
	if f.listErr != nil {
		return nil, nil, f.listErr
	}
	if args.After != nil && args.After == f.next {
		return slices.Clone(f.rest), f.restNext, nil
	}
	return slices.Clone(f.page), f.next, nil
}

func (f *fakeReplicas) FailedReplicaTenants(ctx context.Context, _, _ string) ([]uuid.UUID, error) {
	f.tenantsCtx = ctx
	return f.tenants, f.tenantsErr
}

func (f *fakeReplicas) record(ctx context.Context, tenant uuid.UUID, loc *admindomain.ReplicaLocation) (int64, error) {
	acting, _ := auth.ActingTenant(ctx)
	f.calls = append(f.calls, redriveCall{acting: acting, crossRd: auth.CrossTenantRead(ctx), tenantID: tenant, loc: loc})
	if f.redriveErr != nil {
		return 0, f.redriveErr
	}
	return f.redriven[tenant], nil
}

func (f *fakeReplicas) RedriveFailedReplicas(ctx context.Context, _, _ string, tenant uuid.UUID) (int64, error) {
	return f.record(ctx, tenant, nil)
}

func (f *fakeReplicas) RedriveFailedReplica(ctx context.Context, _, _ string, loc admindomain.ReplicaLocation) (int64, error) {
	return f.record(ctx, loc.TenantID, &loc)
}

// actionAuthorizer allows what allow names and records each decision.
type actionAuthorizer struct {
	allow   map[cedar.Action]bool
	actions []cedar.Action
	owners  []uuid.UUID
}

func (a *actionAuthorizer) IsAuthorized(_ context.Context, _ *cedar.Principal, act cedar.Action, r *cedar.Resource, _ cedar.RequestContext) (cedar.Decision, error) {
	a.actions = append(a.actions, act)
	a.owners = append(a.owners, r.OwnerTenantID)
	if a.allow[act] {
		return cedar.DecisionAllow, nil
	}
	return cedar.DecisionDeny, nil
}

// codeIs reports whether err is of code want, where 0 is no error at all.
func codeIs(err error, want connect.Code) bool {
	if want == 0 {
		return err == nil
	}
	return code(err) == want
}

func replicasHandler(stored admindomain.Bucket, replicas *fakeReplicas, authz cedar.Authorizer) *Handler {
	h := NewHandler(&fakeRepo{getBucket: stored}, okProvisioner{}, authz)
	h.SetReplicas(replicas)
	return h
}

// replicatedBucket is a bucket that replicates to another.
func replicatedBucket() admindomain.Bucket {
	b := validBucket()
	b.Replication = admindomain.BucketReplication{Enabled: true, DestinationBucket: "storageBackends/dr/buckets/acme-copy"}
	return b
}

func failedAt(tenant uuid.UUID, key string, attempts int32, lastErr string) admindomain.FailedReplica {
	return admindomain.FailedReplica{
		ReplicaLocation: admindomain.ReplicaLocation{TenantID: tenant, Collection: "docs", Key: key},
		Attempts:        attempts, LastError: lastErr,
		NextAttemptAt: time.Now().Add(time.Hour), UpdatedAt: time.Now(),
	}
}

// The failed replicas are read by a platform or bucket admin, with ReadBucket
// on the bucket as stored, across tenants; nobody else reads them, since the
// list names every tenant's keys.
func TestListFailedReplicasAuthorization(t *testing.T) {
	stored := replicatedBucket()
	for _, tc := range []struct {
		name  string
		roles []string
		allow map[cedar.Action]bool
		want  connect.Code
	}{
		{"bucket admin", []string{apiutil.RoleBucketAdmin}, map[cedar.Action]bool{cedar.ActionReadBucket: true}, 0},
		{"platform admin", []string{apiutil.RolePlatformAdmin}, map[cedar.Action]bool{cedar.ActionReadBucket: true}, 0},
		{"tenant admin", []string{apiutil.RoleTenantAdmin}, map[cedar.Action]bool{cedar.ActionReadBucket: true}, connect.CodePermissionDenied},
		{"tenant user", []string{apiutil.RoleTenantUser}, map[cedar.Action]bool{cedar.ActionReadBucket: true}, connect.CodePermissionDenied},
		{"provisioner", []string{apiutil.RoleTenantProvisioner}, map[cedar.Action]bool{cedar.ActionReadBucket: true}, connect.CodePermissionDenied},
		{"cedar denies", []string{apiutil.RoleBucketAdmin}, nil, connect.CodePermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replicas := &fakeReplicas{page: []admindomain.FailedReplica{failedAt(uuid.New(), "a", 1, "boom")}}
			authz := &actionAuthorizer{allow: tc.allow}
			h := replicasHandler(stored, replicas, authz)
			got, _, err := h.ListFailedReplicas(ctxAs(tc.roles...),
				admindomain.ListFailedReplicasArgs{BackendID: stored.BackendID, BucketName: stored.BucketName}, "")
			if !codeIs(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.want != 0 {
				if replicas.listCtx != nil {
					t.Fatal("a refused caller reached the store")
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("got %v, want the page", got)
			}
			if !slices.Equal(authz.actions, []cedar.Action{cedar.ActionReadBucket}) || authz.owners[0] != stored.OwnerTenantID {
				t.Fatalf("decided %v on owners %v, want ReadBucket on the stored owner", authz.actions, authz.owners)
			}
			if !auth.CrossTenantRead(replicas.listCtx) {
				t.Fatal("the listing did not read across tenants; RLS would hide other tenants' rows")
			}
			if replicas.args.BackendID != stored.BackendID || replicas.args.BucketName != stored.BucketName {
				t.Fatalf("listed %+v, want the named bucket", replicas.args)
			}
		})
	}
}

// The filter reaches the store, the page is filled from the rows after the
// ones it refused, and the cursor is where that read ended; one that does not compile is the caller's error; the error text is one
// printable line.
func TestListFailedReplicasFilterAndText(t *testing.T) {
	stored := replicatedBucket()
	tenant := uuid.New()
	next := &admindomain.ReplicaLocation{TenantID: tenant, Collection: "docs", Key: "z"}
	replicas := &fakeReplicas{
		page: []admindomain.FailedReplica{
			failedAt(tenant, "a", 1, "slow down"),
			failedAt(tenant, "b", 5, "503\x1b[31m\nretry"),
		},
		next:     &admindomain.ReplicaLocation{TenantID: tenant, Collection: "docs", Key: "b"},
		rest:     []admindomain.FailedReplica{failedAt(tenant, "z", 7, "slow down")},
		restNext: next,
	}
	h := replicasHandler(stored, replicas, allowAuthorizer{})
	args := admindomain.ListFailedReplicasArgs{BackendID: stored.BackendID, BucketName: stored.BucketName}

	got, gotNext, err := h.ListFailedReplicas(ctxAs(apiutil.RoleBucketAdmin), args, `attempts > 3`)
	if err != nil || len(got) != 2 || got[0].Key != "b" || got[1].Key != "z" {
		t.Fatalf("filtered = %+v, %v; want b and z", got, err)
	}
	if gotNext != next {
		t.Fatalf("next = %v, want the cursor of the last read", gotNext)
	}
	if replicas.args.PageSize != 1 {
		t.Fatalf("second read asked for %d rows, want the 1 still missing", replicas.args.PageSize)
	}
	if replicas.args.Filter != `attempts > 3` {
		t.Fatalf("store asked with filter %q, want the caller's, to narrow in SQL", replicas.args.Filter)
	}
	if want := `503\x1b[31m\nretry`; got[0].LastError != want {
		t.Fatalf("last_error = %q, want %q", got[0].LastError, want)
	}

	if _, _, err := h.ListFailedReplicas(ctxAs(apiutil.RoleBucketAdmin), args, `attempts >`); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("a filter that does not compile: %v, want InvalidArgument", err)
	}
	if _, _, err := h.ListFailedReplicas(ctxAs(apiutil.RoleBucketAdmin), args, `nope == 1`); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("a filter on an unknown field: %v, want InvalidArgument", err)
	}
}

// Every field the schema declares is projected, so a filter on any of them
// matches what it says.
func TestFailedReplicaRowCoversTheSchema(t *testing.T) {
	row := failedReplicaRow(failedAt(uuid.New(), "a", 1, "x"))
	for _, f := range celpkg.FailedReplicaSchema.Fields() {
		if _, ok := row[f]; !ok {
			t.Errorf("the projection lacks %q", f)
		}
	}
	if len(row) != len(celpkg.FailedReplicaSchema.Fields()) {
		t.Errorf("projection %v holds fields the schema does not declare", row)
	}
}

// A store that fails is internal; an unwired store is unavailable.
func TestListFailedReplicasFailures(t *testing.T) {
	stored := replicatedBucket()
	args := admindomain.ListFailedReplicasArgs{BackendID: stored.BackendID, BucketName: stored.BucketName}
	failing := replicasHandler(stored, &fakeReplicas{listErr: errStore}, allowAuthorizer{})
	if _, _, err := failing.ListFailedReplicas(ctxAs(apiutil.RoleBucketAdmin), args, ""); code(err) != connect.CodeInternal {
		t.Fatalf("failing store: %v, want internal", err)
	}
	unwired := NewHandler(&fakeRepo{getBucket: stored}, okProvisioner{}, allowAuthorizer{})
	if _, _, err := unwired.ListFailedReplicas(ctxAs(apiutil.RoleBucketAdmin), args, ""); code(err) != connect.CodeUnavailable {
		t.Fatalf("no replica repository: %v, want unavailable", err)
	}
	missing := NewHandler(&fakeRepo{getErr: admindomain.ErrNotFound}, okProvisioner{}, allowAuthorizer{})
	missing.SetReplicas(&fakeReplicas{})
	if _, _, err := missing.ListFailedReplicas(ctxAs(apiutil.RoleBucketAdmin), args, ""); code(err) != connect.CodeNotFound {
		t.Fatalf("no such bucket: %v, want not found", err)
	}
}

// A redrive is configuring the bucket's replication: a platform or bucket
// admin, with ConfigureReplication on the bucket as stored. ReadBucket alone
// does not redrive.
func TestRedriveReplicasAuthorization(t *testing.T) {
	stored := replicatedBucket()
	loc := admindomain.ReplicaLocation{TenantID: uuid.New(), Collection: "docs", Key: "a"}
	for _, tc := range []struct {
		name  string
		roles []string
		allow map[cedar.Action]bool
		want  connect.Code
	}{
		{"bucket admin", []string{apiutil.RoleBucketAdmin}, map[cedar.Action]bool{cedar.ActionConfigureReplication: true}, 0},
		{"platform admin", []string{apiutil.RolePlatformAdmin}, map[cedar.Action]bool{cedar.ActionConfigureReplication: true}, 0},
		{"tenant admin", []string{apiutil.RoleTenantAdmin}, map[cedar.Action]bool{cedar.ActionConfigureReplication: true}, connect.CodePermissionDenied},
		{"provisioner", []string{apiutil.RoleTenantProvisioner}, map[cedar.Action]bool{cedar.ActionConfigureReplication: true}, connect.CodePermissionDenied},
		{"read only", []string{apiutil.RoleBucketAdmin}, map[cedar.Action]bool{cedar.ActionReadBucket: true}, connect.CodePermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, redrive := range []func(*Handler) (int64, error){
				func(h *Handler) (int64, error) {
					return h.RedriveReplica(ctxAs(tc.roles...), stored.BackendID, stored.BucketName, loc)
				},
				func(h *Handler) (int64, error) {
					return h.RedriveFailedReplicas(ctxAs(tc.roles...), stored.BackendID, stored.BucketName)
				},
			} {
				replicas := &fakeReplicas{tenants: []uuid.UUID{loc.TenantID}}
				authz := &actionAuthorizer{allow: tc.allow}
				_, err := redrive(replicasHandler(stored, replicas, authz))
				if !codeIs(err, tc.want) {
					t.Fatalf("err = %v, want %v", err, tc.want)
				}
				if tc.want != 0 && (len(replicas.calls) != 0 || replicas.tenantsCtx != nil) {
					t.Fatal("a refused caller reached the store")
				}
				if tc.want == 0 && (!slices.Contains(authz.actions, cedar.ActionConfigureReplication) || authz.owners[0] != stored.OwnerTenantID) {
					t.Fatalf("decided %v on %v, want ConfigureReplication on the stored owner", authz.actions, authz.owners)
				}
			}
		})
	}
}

// One replica is redriven as its own tenant — RLS admits the write for that
// tenant only — and one that is not failed is no error, and counts nothing.
func TestRedriveReplica(t *testing.T) {
	stored := replicatedBucket()
	loc := admindomain.ReplicaLocation{TenantID: uuid.New(), Collection: "docs", Key: "a/b"}
	replicas := &fakeReplicas{redriven: map[uuid.UUID]int64{loc.TenantID: 1}}
	h := replicasHandler(stored, replicas, allowAuthorizer{})
	n, err := h.RedriveReplica(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName, loc)
	if err != nil || n != 1 {
		t.Fatalf("redrive = %d, %v; want 1", n, err)
	}
	c := replicas.calls[0]
	if c.acting != loc.TenantID || c.crossRd || c.loc == nil || *c.loc != loc {
		t.Fatalf("call = %+v, want the location as its own tenant, not across tenants", c)
	}

	replicas.redriven = nil
	if n, err := h.RedriveReplica(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName, loc); err != nil || n != 0 {
		t.Fatalf("a replica that is not failed: %d, %v; want 0, no error", n, err)
	}

	if _, err := h.RedriveReplica(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName,
		admindomain.ReplicaLocation{TenantID: uuid.Nil(), Collection: "docs", Key: "a"}); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("no tenant: %v, want InvalidArgument", err)
	}
	if _, err := h.RedriveReplica(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName,
		admindomain.ReplicaLocation{TenantID: loc.TenantID, Key: "a"}); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("no collection: %v, want InvalidArgument", err)
	}
}

// Every failed replica of the bucket is redriven tenant by tenant, each as
// that tenant, after the tenants are read across them; the count is the sum.
func TestRedriveFailedReplicas(t *testing.T) {
	stored := replicatedBucket()
	a, b := uuid.New(), uuid.New()
	replicas := &fakeReplicas{tenants: []uuid.UUID{a, b}, redriven: map[uuid.UUID]int64{a: 2, b: 3}}
	h := replicasHandler(stored, replicas, allowAuthorizer{})
	n, err := h.RedriveFailedReplicas(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName)
	if err != nil || n != 5 {
		t.Fatalf("redrive = %d, %v; want 5", n, err)
	}
	if !auth.CrossTenantRead(replicas.tenantsCtx) {
		t.Fatal("the tenants were not read across tenants")
	}
	if len(replicas.calls) != 2 {
		t.Fatalf("calls = %+v, want one per tenant", replicas.calls)
	}
	for i, want := range []uuid.UUID{a, b} {
		c := replicas.calls[i]
		if c.acting != want || c.tenantID != want || c.crossRd || c.loc != nil {
			t.Fatalf("call %d = %+v, want the bucket's rows of %s as that tenant", i, c, want)
		}
	}

	none := replicasHandler(stored, &fakeReplicas{}, allowAuthorizer{})
	if n, err := none.RedriveFailedReplicas(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName); err != nil || n != 0 {
		t.Fatalf("nothing failed: %d, %v; want 0", n, err)
	}
}

// A store that fails is internal, whichever step failed.
func TestRedriveFailures(t *testing.T) {
	stored := replicatedBucket()
	loc := admindomain.ReplicaLocation{TenantID: uuid.New(), Collection: "docs", Key: "a"}
	for name, replicas := range map[string]*fakeReplicas{
		"tenants": {tenantsErr: errStore},
		"redrive": {tenants: []uuid.UUID{loc.TenantID}, redriveErr: errStore},
	} {
		h := replicasHandler(stored, replicas, allowAuthorizer{})
		if _, err := h.RedriveFailedReplicas(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName); code(err) != connect.CodeInternal {
			t.Errorf("%s fails: %v, want internal", name, err)
		}
	}
	h := replicasHandler(stored, &fakeReplicas{redriveErr: errStore}, allowAuthorizer{})
	if _, err := h.RedriveReplica(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName, loc); code(err) != connect.CodeInternal {
		t.Errorf("one replica: %v, want internal", err)
	}
	unwired := NewHandler(&fakeRepo{getBucket: stored}, okProvisioner{}, allowAuthorizer{})
	if _, err := unwired.RedriveFailedReplicas(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName); code(err) != connect.CodeUnavailable {
		t.Errorf("no replica repository: %v, want unavailable", err)
	}
}

// A redrive the worker would not act on is refused, and says why: a bucket
// with replication off, or naming no destination, is never claimed. Its
// failures are still listed.
func TestRedriveRefusedWithoutReplication(t *testing.T) {
	loc := admindomain.ReplicaLocation{TenantID: uuid.New(), Collection: "docs", Key: "a"}
	for name, r := range map[string]admindomain.BucketReplication{
		"off":            {DestinationBucket: "storageBackends/dr/buckets/acme-copy"},
		"no destination": {Enabled: true},
	} {
		t.Run(name, func(t *testing.T) {
			stored := validBucket()
			stored.Replication = r
			replicas := &fakeReplicas{tenants: []uuid.UUID{loc.TenantID}, page: []admindomain.FailedReplica{failedAt(loc.TenantID, "a", 1, "x")}}
			h := replicasHandler(stored, replicas, allowAuthorizer{})
			core, logs := observer.New(zapcore.WarnLevel)
			h.SetLogger(zap.New(core))
			if _, err := h.RedriveReplica(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName, loc); code(err) != connect.CodeFailedPrecondition {
				t.Fatalf("one: %v, want FailedPrecondition", err)
			}
			if _, err := h.RedriveFailedReplicas(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName); code(err) != connect.CodeFailedPrecondition {
				t.Fatalf("all: %v, want FailedPrecondition", err)
			}
			if len(replicas.calls) != 0 || replicas.tenantsCtx != nil {
				t.Fatal("a refused redrive reached the store")
			}
			if n := logs.FilterMessage("bucket operation refused").Len(); n != 2 {
				t.Fatalf("refusals logged = %d, want 2: %v", n, logs.All())
			}
			if got, _, err := h.ListFailedReplicas(ctxAs(apiutil.RoleBucketAdmin),
				admindomain.ListFailedReplicasArgs{BackendID: stored.BackendID, BucketName: stored.BucketName}, ""); err != nil || len(got) != 1 {
				t.Fatalf("list = %v, %v; want the failures listed", got, err)
			}
		})
	}
}

// A redrive is logged once at info — how many, on which bucket, by whom, and
// which replica — and a store failure once at error with its cause.
func TestRedriveIsLogged(t *testing.T) {
	stored := replicatedBucket()
	loc := admindomain.ReplicaLocation{TenantID: uuid.New(), Collection: "docs", Key: "a/b"}
	core, logs := observer.New(zapcore.InfoLevel)
	replicas := &fakeReplicas{tenants: []uuid.UUID{loc.TenantID}, redriven: map[uuid.UUID]int64{loc.TenantID: 3}}
	h := replicasHandler(stored, replicas, allowAuthorizer{})
	h.SetLogger(zap.New(core))

	if _, err := h.RedriveReplica(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName, loc); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RedriveFailedReplicas(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName); err != nil {
		t.Fatal(err)
	}
	lines := logs.FilterMessage("failed replicas redriven").All()
	if len(lines) != 2 {
		t.Fatalf("lines = %v, want one per redrive", logs.All())
	}
	one, all := lines[0].ContextMap(), lines[1].ContextMap()
	if one["op"] != opRedriveReplica || one[logRedriven] != int64(3) || one["actor"] != "tester" ||
		one[logReplicaKey] != loc.Key || one[logReplicaTenant] != loc.TenantID.String() || one["bucket_name"] != stored.BucketName {
		t.Errorf("one replica's line = %v", one)
	}
	if all["op"] != opRedriveReplicas || all[logRedriven] != int64(3) || all["actor"] != "tester" {
		t.Errorf("the bucket's line = %v", all)
	}

	logs.TakeAll()
	replicas.redriveErr = errStore
	if _, err := h.RedriveReplica(ctxAs(apiutil.RoleBucketAdmin), stored.BackendID, stored.BucketName, loc); code(err) != connect.CodeInternal {
		t.Fatalf("failing store: %v", err)
	}
	failed := logs.FilterLevelExact(zapcore.ErrorLevel).All()
	if len(failed) != 1 || failed[0].ContextMap()["error"] == nil || failed[0].ContextMap()["op"] != opRedriveReplica {
		t.Fatalf("failure lines = %v, want one error line with the cause", logs.All())
	}
}
