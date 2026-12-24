package sharelinkh

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"github.com/oleg-tkachuk/limes"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth/captest"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink/sharelinktest"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

const (
	testCollection = "docs"
	testKey        = "reports/q1.pdf"
	testSubject    = "alice"
)

// recordingPolicy answers every question the same and keeps the last one.
type recordingPolicy struct {
	deny     bool
	action   cedar.Action
	resource cedar.Resource
	context  cedar.RequestContext
}

func (p *recordingPolicy) IsAuthorized(_ context.Context, _ *cedar.Principal, action cedar.Action, resource *cedar.Resource, rc cedar.RequestContext) (cedar.Decision, error) {
	p.action, p.resource, p.context = action, *resource, rc
	if p.deny {
		return cedar.DecisionDeny, nil
	}
	return cedar.DecisionAllow, nil
}

type fixture struct {
	*Handler
	backend *sharelinktest.Backend
	policy  *recordingPolicy
	tenant  uuid.UUID
	object  uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	backend, svc := sharelinktest.New(t)
	f := &fixture{backend: backend, policy: &recordingPolicy{}, tenant: uuid.New(), object: uuid.New()}
	backend.Objects[f.object] = sharelink.PinnedObject{
		Available: true, CurrentVersionID: uuid.New(), Collection: testCollection, Key: testKey,
		CollectionID: uuid.New(), ContentType: "application/pdf", SizeBytes: 42,
	}
	f.Handler = NewHandler(svc, backend, f.policy)
	return f
}

func (f *fixture) ctx() context.Context {
	return auth.WithPrincipal(context.Background(), &auth.Principal{Subject: testSubject, TenantID: f.tenant})
}

// presenting is ctx with a capability that carries caveats.
func (f *fixture) presenting(t *testing.T, caveats limes.Caveats) context.Context {
	t.Helper()
	return auth.WithCapability(f.ctx(), captest.Verified(t, limes.Capability{Caveats: caveats}))
}

func (f *fixture) uri() string {
	return paladin.ObjectResource(f.tenant.String(), testCollection, testKey)
}

func (f *fixture) createArgs() CreateArgs {
	return CreateArgs{Collection: testCollection, ObjectID: f.object.String(), Request: sharelink.Request{TTL: time.Hour, MaxDownloads: 3}}
}

func (f *fixture) create(t *testing.T) sharelink.View {
	t.Helper()
	v, _, err := f.Create(f.ctx(), f.createArgs())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	return v
}

func assertCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if err == nil || connect.CodeOf(err) != want {
		t.Errorf("error %v, want code %v", err, want)
	}
}

func TestCreateMakesALinkForTheObject(t *testing.T) {
	f := newFixture(t)
	v, url, err := f.Create(f.ctx(), f.createArgs())
	if err != nil {
		t.Fatal(err)
	}
	obj := f.backend.Objects[f.object]
	if v.TenantID != f.tenant || v.ObjectID != f.object || v.ObjectKey != testKey || v.VersionID != obj.CurrentVersionID || v.CreatedBy != testSubject {
		t.Errorf("link %+v is not the caller's link to the object's current version", v.Link)
	}
	if v.State != sharelink.StateActive {
		t.Errorf("state = %v, want active", v.State)
	}
	if !strings.HasPrefix(url, sharelinktest.BaseURL) {
		t.Errorf("url %q is not under %s", url, sharelinktest.BaseURL)
	}
	if _, ok := f.backend.Links[v.ID]; !ok {
		t.Error("the link answered is not on record")
	}
}

// A policy bounds what is shared by the context the request carries.
func TestCreateTellsThePolicyWhatIsShared(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct {
		downloads int64
		unlimited bool
	}{{3, false}, {0, true}} {
		args := f.createArgs()
		args.Request.MaxDownloads = tc.downloads
		if _, _, err := f.Create(f.ctx(), args); err != nil {
			t.Fatal(err)
		}
		if r := f.policy.resource; f.policy.action != cedar.ActionCreateShareLink || r.TenantID != f.tenant || r.Collection != testCollection || r.Key != testKey {
			t.Errorf("asked %v on %+v", f.policy.action, r)
		}
		rc := f.policy.context
		if rc.ShareTTLSeconds != 3600 || rc.ShareMaxDownloads != tc.downloads || rc.ShareUnlimited != tc.unlimited || rc.SizeBytes != 42 || rc.ContentType != "application/pdf" {
			t.Errorf("max_downloads %d: context %+v", tc.downloads, rc)
		}
	}
}

func TestCreateRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		arrange func(*fixture, *CreateArgs)
		want    connect.Code
	}{
		"an object id that is no UUID": {func(_ *fixture, a *CreateArgs) { a.ObjectID = "nope" }, connect.CodeInvalidArgument},
		"an unknown object":            {func(_ *fixture, a *CreateArgs) { a.ObjectID = uuid.New().String() }, connect.CodeNotFound},
		"an object of another collection": {
			func(_ *fixture, a *CreateArgs) { a.Collection = "other" }, connect.CodeNotFound,
		},
		"a caller the policy denies": {func(f *fixture, _ *CreateArgs) { f.policy.deny = true }, connect.CodePermissionDenied},
		"a TTL over the limit": {
			func(_ *fixture, a *CreateArgs) { a.Request.TTL = sharelinktest.MaxTTL + time.Second }, connect.CodeInvalidArgument,
		},
		"a tenant at its quota": {func(f *fixture, _ *CreateArgs) { f.backend.Ceiling = new(int64) }, connect.CodeResourceExhausted},
		"a tainted object": {func(f *fixture, _ *CreateArgs) {
			o := f.backend.Objects[f.object]
			o.Tainted = true
			f.backend.Objects[f.object] = o
		}, connect.CodeFailedPrecondition},
		"a failing store": {func(f *fixture, _ *CreateArgs) { f.backend.Err = errors.New("down") }, connect.CodeInternal},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			args := f.createArgs()
			tc.arrange(f, &args)
			_, url, err := f.Create(f.ctx(), args)
			assertCode(t, err, tc.want)
			if url != "" || len(f.backend.Links) != 0 {
				t.Errorf("a refused create left url %q and %d links", url, len(f.backend.Links))
			}
		})
	}
}

func TestEveryCallNeedsAPrincipal(t *testing.T) {
	f := newFixture(t)
	id := f.create(t).ID.String()
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"Create": func() error { _, _, err := f.Create(ctx, f.createArgs()); return err },
		"Get":    func() error { _, err := f.Get(ctx, id); return err },
		"List":   func() error { _, _, err := f.List(ctx, ListArgs{}); return err },
		"Revoke": func() error { _, err := f.Revoke(ctx, id); return err },
	} {
		t.Run(name, func(t *testing.T) { assertCode(t, call(), connect.CodeUnauthenticated) })
	}
}

// Each call asks a capability for its own operation on the object: create for
// get and share, revoke for share, get and list for list.
func TestACapabilityNeedsTheOperation(t *testing.T) {
	f := newFixture(t)
	id := f.create(t).ID.String()
	calls := map[string]func(context.Context) error{
		"Create": func(ctx context.Context) error { _, _, err := f.Create(ctx, f.createArgs()); return err },
		"Get":    func(ctx context.Context) error { _, err := f.Get(ctx, id); return err },
		"List": func(ctx context.Context) error {
			_, _, err := f.List(ctx, ListArgs{ObjectID: f.object.String()})
			return err
		},
		"Revoke": func(ctx context.Context) error { _, err := f.Revoke(ctx, id); return err },
	}
	for name, needs := range map[string][]limes.Op{
		"Create": {limes.OpGet, limes.OpShare},
		"Get":    {limes.OpList},
		"List":   {limes.OpList},
		"Revoke": {limes.OpShare},
	} {
		t.Run(name, func(t *testing.T) {
			for _, missing := range needs {
				ops := slices.DeleteFunc([]limes.Op{limes.OpGet, limes.OpList, limes.OpShare}, func(op limes.Op) bool { return op == missing })
				t.Run("without "+string(missing), func(t *testing.T) {
					assertCode(t, calls[name](f.presenting(t, limes.Caveats{Ops: ops})), connect.CodePermissionDenied)
				})
			}
			t.Run("for another object", func(t *testing.T) {
				other := limes.Caveats{Ops: needs, ResourceURIs: []string{f.uri() + ".bak"}}
				assertCode(t, calls[name](f.presenting(t, other)), connect.CodePermissionDenied)
			})
			t.Run("with it", func(t *testing.T) {
				if err := calls[name](f.presenting(t, limes.Caveats{Ops: needs, ResourceURIs: []string{f.uri()}})); err != nil {
					t.Error(err)
				}
			})
		})
	}
}

func TestALinkRemembersTheCapabilityItWasMadeUnder(t *testing.T) {
	f := newFixture(t)
	parent := captest.Verified(t, limes.Capability{Caveats: limes.Caveats{Ops: []limes.Op{limes.OpGet, limes.OpShare}}})
	v, _, err := f.Create(auth.WithCapability(f.ctx(), parent), f.createArgs())
	if err != nil {
		t.Fatal(err)
	}
	if want := parent.Capability().ID; v.ParentCapabilityID != want {
		t.Errorf("parent capability = %s, want %s: revoking it would not reach the link", v.ParentCapabilityID, want)
	}
}

func TestACapabilityCannotShareMoreThanItHolds(t *testing.T) {
	f := newFixture(t)
	ctx := f.presenting(t, limes.Caveats{Ops: []limes.Op{limes.OpGet, limes.OpShare}, SourceIPCIDR: []string{"10.0.0.0/8"}})
	_, _, err := f.Create(ctx, f.createArgs())
	assertCode(t, err, connect.CodePermissionDenied)
}

func TestGetReadsTheLinkAndItsDownloads(t *testing.T) {
	f := newFixture(t)
	made := f.create(t)
	f.backend.Count[made.CapabilityID] = 2
	v, err := f.Get(f.ctx(), made.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	if v.ID != made.ID || v.Downloads != 2 || v.State != sharelink.StateActive {
		t.Errorf("view = %+v", v)
	}
	if f.policy.action != cedar.ActionListShareLinks || f.policy.resource.Key != testKey {
		t.Errorf("asked %v on %+v", f.policy.action, f.policy.resource)
	}
}

func TestRevokeEndsTheLinkAndItsCapability(t *testing.T) {
	f := newFixture(t)
	made := f.create(t)
	v, err := f.Revoke(f.ctx(), made.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	if v.State != sharelink.StateRevoked || v.RevokeReason != sharelink.ReasonCaller {
		t.Errorf("state %v, reason %q", v.State, v.RevokeReason)
	}
	if by := f.backend.Revoked[made.CapabilityID]; by != testSubject {
		t.Errorf("capability revoked by %q, want %q", by, testSubject)
	}
	if f.policy.action != cedar.ActionRevokeShareLink {
		t.Errorf("asked %v", f.policy.action)
	}
}

func TestGetAndRevokeRefuse(t *testing.T) {
	for name, call := range map[string]func(*fixture, string) error{
		"Get":    func(f *fixture, id string) error { _, err := f.Get(f.ctx(), id); return err },
		"Revoke": func(f *fixture, id string) error { _, err := f.Revoke(f.ctx(), id); return err },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			made := f.create(t)
			assertCode(t, call(f, "nope"), connect.CodeInvalidArgument)
			assertCode(t, call(f, uuid.New().String()), connect.CodeNotFound)
			f.policy.deny = true
			assertCode(t, call(f, made.ID.String()), connect.CodePermissionDenied)
			if !f.backend.Links[made.ID].RevokedAt.IsZero() {
				t.Error("a refused call revoked the link")
			}
			f.policy.deny, f.backend.Err = false, errors.New("down")
			assertCode(t, call(f, made.ID.String()), connect.CodeInternal)
		})
	}
}

func TestListScopesThePolicyToWhatItNames(t *testing.T) {
	f := newFixture(t)
	f.create(t)
	for name, tc := range map[string]struct {
		args            ListArgs
		collection, key string
		want            int
	}{
		"tenant":           {ListArgs{}, "", "", 1},
		"collection":       {ListArgs{Collection: testCollection}, testCollection, "", 1},
		"other collection": {ListArgs{Collection: "other"}, "other", "", 0},
		"object":           {ListArgs{ObjectID: f.object.String()}, testCollection, testKey, 1},
		"state":            {ListArgs{States: []sharelink.State{sharelink.StateRevoked}}, "", "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			views, _, err := f.List(f.ctx(), tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if len(views) != tc.want {
				t.Errorf("%d links, want %d", len(views), tc.want)
			}
			if r := f.policy.resource; f.policy.action != cedar.ActionListShareLinks || r.TenantID != f.tenant || r.Collection != tc.collection || r.Key != tc.key {
				t.Errorf("asked %v on %+v", f.policy.action, r)
			}
		})
	}
}

// The tenant's whole listing names no resource, so a capability restricted to
// some cannot read it.
func TestARestrictedCapabilityCannotListTheTenant(t *testing.T) {
	f := newFixture(t)
	restricted := f.presenting(t, limes.Caveats{Ops: []limes.Op{limes.OpList}, ResourceURIs: []string{f.uri()}})
	_, _, err := f.List(restricted, ListArgs{})
	assertCode(t, err, connect.CodePermissionDenied)
	if _, _, err := f.List(f.presenting(t, limes.Caveats{Ops: []limes.Op{limes.OpList}}), ListArgs{}); err != nil {
		t.Errorf("an unrestricted capability: %v", err)
	}
}

func TestListPagesThroughEveryLinkOnce(t *testing.T) {
	f := newFixture(t)
	want := map[uuid.UUID]bool{}
	for range 5 {
		want[f.create(t).ID] = true
	}
	token, pages := "", 0
	for {
		views, next, err := f.List(f.ctx(), ListArgs{PageSize: 2, PageToken: token})
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, v := range views {
			if !want[v.ID] {
				t.Errorf("link %s is unknown or came twice", v.ID)
			}
			delete(want, v.ID)
		}
		if next == "" {
			break
		}
		token = next
	}
	if len(want) != 0 || pages != 3 {
		t.Errorf("%d links missing after %d pages, want 0 after 3", len(want), pages)
	}
}

func TestListRefuses(t *testing.T) {
	encode := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, tc := range map[string]struct {
		args ListArgs
		want connect.Code
	}{
		"an object id that is no UUID":    {ListArgs{ObjectID: "nope"}, connect.CodeInvalidArgument},
		"an unknown object":               {ListArgs{ObjectID: uuid.New().String()}, connect.CodeNotFound},
		"a token that is not base64":      {ListArgs{PageToken: "%"}, connect.CodeInvalidArgument},
		"a token with no separator":       {ListArgs{PageToken: encode("1")}, connect.CodeInvalidArgument},
		"a token whose time is no number": {ListArgs{PageToken: encode("x." + uuid.New().String())}, connect.CodeInvalidArgument},
		"a token whose id is no UUID":     {ListArgs{PageToken: encode("1.x")}, connect.CodeInvalidArgument},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			_, _, err := f.List(f.ctx(), tc.args)
			assertCode(t, err, tc.want)
		})
	}
	t.Run("an object of another collection", func(t *testing.T) {
		f := newFixture(t)
		_, _, err := f.List(f.ctx(), ListArgs{Collection: "other", ObjectID: f.object.String()})
		assertCode(t, err, connect.CodeNotFound)
	})
	t.Run("a caller the policy denies", func(t *testing.T) {
		f := newFixture(t)
		f.policy.deny = true
		_, _, err := f.List(f.ctx(), ListArgs{})
		assertCode(t, err, connect.CodePermissionDenied)
	})
	t.Run("a failing store", func(t *testing.T) {
		f := newFixture(t)
		f.backend.Err = errors.New("down")
		for _, args := range []ListArgs{{}, {ObjectID: f.object.String()}} {
			_, _, err := f.List(f.ctx(), args)
			assertCode(t, err, connect.CodeInternal)
		}
	})
}

func TestPageSizeIsBounded(t *testing.T) {
	for n, want := range map[int]int{-1: defaultPageSize, 0: defaultPageSize, 1: 1, maxPageSize: maxPageSize, maxPageSize + 1: maxPageSize} {
		if got := pageSize(n); got != want {
			t.Errorf("pageSize(%d) = %d, want %d", n, got, want)
		}
	}
}

func TestParseNameReadsWhatNameWrites(t *testing.T) {
	tenant, id := uuid.New(), uuid.New()
	gotTenant, gotID, err := ParseName(Name(tenant, id))
	if err != nil || gotTenant != tenant.String() || gotID != id.String() {
		t.Errorf("ParseName = %q, %q, %v", gotTenant, gotID, err)
	}
	for _, name := range []string{"", "tenants/t", "tenants//shareLinks/l", "tenants/t/shareLinks/", "tenants/t/shareLinks/l/x", "shareLinks/l"} {
		_, _, err := ParseName(name)
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("ParseName(%q) = %v, want InvalidArgument", name, err)
		}
	}
}
