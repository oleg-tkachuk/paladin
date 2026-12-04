package policyh

import (
	"context"
	"errors"
	"strings"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
)

// fakeEngine is a configurable cedar.Authorizer. It records every
// IsAuthorized call so tests can assert the principal / resource / action the
// handler forwards, and decides the outcome via authzFn (which may branch on
// the action, letting a test allow the InspectPolicy gate but deny the
// simulated action).
type fakeEngine struct {
	authzFn func(action cedar.Action, r *cedar.Resource, p *cedar.Principal) (cedar.Decision, error)
	calls   []engineCall
}

type engineCall struct {
	action   cedar.Action
	resource *cedar.Resource
	princ    *cedar.Principal
}

func (f *fakeEngine) IsAuthorized(_ context.Context, p *cedar.Principal, action cedar.Action, r *cedar.Resource, _ cedar.RequestContext) (cedar.Decision, error) {
	f.calls = append(f.calls, engineCall{action: action, resource: r, princ: p})
	if f.authzFn != nil {
		return f.authzFn(action, r, p)
	}
	return cedar.DecisionAllow, nil
}

// allowEngine authorises every call.
func allowEngine() *fakeEngine { return &fakeEngine{} }

// denyEngine denies every call (drives the PermissionDenied branch of the
// InspectPolicy gate).
func denyEngine() *fakeEngine {
	return &fakeEngine{authzFn: func(cedar.Action, *cedar.Resource, *cedar.Principal) (cedar.Decision, error) {
		return cedar.DecisionDeny, nil
	}}
}

// errEngine fails the InspectPolicy gate with an engine-level error (drives
// the Internal branch).
func errEngine() *fakeEngine {
	return &fakeEngine{authzFn: func(cedar.Action, *cedar.Resource, *cedar.Principal) (cedar.Decision, error) {
		return cedar.DecisionDeny, errors.New("engine boom")
	}}
}

// fakeStore is a configurable cedar.Store; only Fetch is exercised by the
// handler. Watch satisfies the interface and is never called here.
type fakeStore struct {
	fetchFn func(ctx context.Context, tenantID uuid.UUID, collection string) (cedar.Layers, []byte, string, error)
}

func (f *fakeStore) Fetch(ctx context.Context, tenantID uuid.UUID, collection string) (cedar.Layers, []byte, string, error) {
	return f.fetchFn(ctx, tenantID, collection)
}

func (f *fakeStore) Watch(context.Context) (<-chan cedar.ChangeEvent, error) { return nil, nil }

func authedCtx(tid uuid.UUID) context.Context {
	return auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "u1", TenantID: tid})
}

func wantCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %v, got nil", want)
	}
	if got := connect.CodeOf(err); got != want {
		t.Fatalf("error code: got %v, want %v (err=%v)", got, want, err)
	}
}

func TestNewHandler(t *testing.T) {
	t.Run("nil engine panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic on nil engine")
			}
		}()
		NewHandler(nil, &fakeStore{})
	})

	t.Run("nil store panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic on nil store")
			}
		}()
		NewHandler(allowEngine(), nil)
	})

	t.Run("both set returns handler", func(t *testing.T) {
		if NewHandler(allowEngine(), &fakeStore{}) == nil {
			t.Fatal("expected non-nil handler")
		}
	})
}

func TestValidatePolicy(t *testing.T) {
	tid := uuid.New()
	const validPolicy = `permit (
  principal,
  action,
  resource
);`

	t.Run("unauthenticated", func(t *testing.T) {
		h := NewHandler(allowEngine(), &fakeStore{})
		_, err := h.ValidatePolicy(context.Background(), validPolicy)
		wantCode(t, err, connect.CodeUnauthenticated)
	})

	t.Run("authz denied → permission denied", func(t *testing.T) {
		h := NewHandler(denyEngine(), &fakeStore{})
		_, err := h.ValidatePolicy(authedCtx(tid), validPolicy)
		wantCode(t, err, connect.CodePermissionDenied)
	})

	t.Run("engine error → internal", func(t *testing.T) {
		h := NewHandler(errEngine(), &fakeStore{})
		_, err := h.ValidatePolicy(authedCtx(tid), validPolicy)
		wantCode(t, err, connect.CodeInternal)
	})

	t.Run("valid policy → ok, no diagnostics", func(t *testing.T) {
		h := NewHandler(allowEngine(), &fakeStore{})
		out, err := h.ValidatePolicy(authedCtx(tid), validPolicy)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !out.OK || len(out.Diagnostics) != 0 {
			t.Fatalf("valid policy: got %+v, want ok and no diagnostics", out)
		}
	})

	t.Run("unparseable policy → not ok, one error, not a protocol error", func(t *testing.T) {
		h := NewHandler(allowEngine(), &fakeStore{})
		out, err := h.ValidatePolicy(authedCtx(tid), "this is not cedar")
		if err != nil {
			t.Fatalf("parser failure must come back as a diagnostic, not err: %v", err)
		}
		if out.OK || len(out.Diagnostics) != 1 || out.Diagnostics[0].Severity != DiagnosticError {
			t.Fatalf("got %+v, want ok=false and one error", out)
		}
	})

	// It compiles, so it would be stored — and denies at request time, because
	// a Bucket has no tenant_id. The schema check is what says so.
	t.Run("policy the schema rejects → ok, with a warning", func(t *testing.T) {
		h := NewHandler(allowEngine(), &fakeStore{})
		out, err := h.ValidatePolicy(authedCtx(tid), `permit (principal, action == Action::"ManageBucket", resource)
when { principal.tenant_id == resource.tenant_id };`)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !out.OK || len(out.Diagnostics) != 1 || out.Diagnostics[0].Severity != DiagnosticWarning {
			t.Fatalf("got %+v, want ok=true and one warning", out)
		}
		if !strings.Contains(out.Diagnostics[0].Message, "tenant_id") {
			t.Errorf("warning %q does not name the attribute", out.Diagnostics[0].Message)
		}
	})

	t.Run("gate uses InspectPolicy action with empty resource", func(t *testing.T) {
		fe := allowEngine()
		h := NewHandler(fe, &fakeStore{})
		if _, err := h.ValidatePolicy(authedCtx(tid), validPolicy); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(fe.calls) != 1 {
			t.Fatalf("expected exactly 1 authz call, got %d", len(fe.calls))
		}
		if fe.calls[0].action != cedar.ActionInspectPolicy {
			t.Fatalf("gate action: got %q want %q", fe.calls[0].action, cedar.ActionInspectPolicy)
		}
		if fe.calls[0].resource.TenantID != uuid.Nil() || fe.calls[0].resource.Collection != "" {
			t.Fatalf("ValidatePolicy must pass an empty resource, got %+v", fe.calls[0].resource)
		}
	})
}

// The explanation names the verdict in words and quotes the caller's resource
// name: it printed the decision as a number and the name raw.
func TestExplanationQuotesTheResourceAndNamesTheVerdict(t *testing.T) {
	if got, want := explanation(cedar.ActionGetObject, "tenants/a\x10", true), `simulated: GetObject on "tenants/a\x10" → allow`; got != want {
		t.Errorf("explanation = %q, want %q", got, want)
	}
	if got := explanation(cedar.ActionGetObject, "tenants/a", false); !strings.HasSuffix(got, "→ "+verdictDeny) {
		t.Errorf("explanation = %q, want the deny verdict", got)
	}
}

func TestSimulateAuthz(t *testing.T) {
	tid := uuid.New()

	t.Run("invalid resource name → parse error before authz", func(t *testing.T) {
		fe := allowEngine()
		h := NewHandler(fe, &fakeStore{})
		_, err := h.SimulateAuthz(authedCtx(tid), SimulateAuthzInput{
			ResourceName: "tenants/not-a-uuid/collections/k",
		})
		wantCode(t, err, connect.CodeInvalidArgument)
		if !strings.Contains(err.Error(), "invalid tenant id") {
			t.Fatalf("expected parse error, got %v", err)
		}
		if len(fe.calls) != 0 {
			t.Fatalf("authz must not run before the resource parses: %d calls", len(fe.calls))
		}
	})

	t.Run("unauthenticated", func(t *testing.T) {
		h := NewHandler(allowEngine(), &fakeStore{})
		_, err := h.SimulateAuthz(context.Background(), SimulateAuthzInput{
			ResourceName: "tenants/" + tid.String(),
		})
		wantCode(t, err, connect.CodeUnauthenticated)
	})

	t.Run("gate denied → permission denied", func(t *testing.T) {
		h := NewHandler(denyEngine(), &fakeStore{})
		_, err := h.SimulateAuthz(authedCtx(tid), SimulateAuthzInput{
			ResourceName: "tenants/" + tid.String(),
		})
		wantCode(t, err, connect.CodePermissionDenied)
	})

	// A name the schema does not declare is a malformed question. Answering
	// Deny would tell the caller its policy refuses an action no policy can name.
	t.Run("undeclared action → invalid argument, simulated call never made", func(t *testing.T) {
		fe := allowEngine()
		h := NewHandler(fe, &fakeStore{})
		_, err := h.SimulateAuthz(authedCtx(tid), SimulateAuthzInput{
			Action:       "issue",
			ResourceName: "tenants/" + tid.String(),
		})
		wantCode(t, err, connect.CodeInvalidArgument)
		for _, c := range fe.calls {
			if c.action != cedar.ActionInspectPolicy {
				t.Fatalf("the engine was asked about %q; only the inspect gate may run", c.action)
			}
		}
	})

	t.Run("engine error on the simulated call is wrapped", func(t *testing.T) {
		fe := &fakeEngine{authzFn: func(action cedar.Action, _ *cedar.Resource, _ *cedar.Principal) (cedar.Decision, error) {
			if action == cedar.ActionInspectPolicy {
				return cedar.DecisionAllow, nil // gate passes
			}
			return cedar.DecisionDeny, errors.New("kaboom")
		}}
		h := NewHandler(fe, &fakeStore{})
		_, err := h.SimulateAuthz(authedCtx(tid), SimulateAuthzInput{
			Action:       cedar.ActionGetObject.String(),
			ResourceName: "tenants/" + tid.String(),
		})
		wantCode(t, err, connect.CodeInternal)
		if !strings.Contains(err.Error(), "authz") {
			t.Fatalf("expected wrapped authz error, got %v", err)
		}
	})

	t.Run("allowed forwards principal + resource + action from parsed name", func(t *testing.T) {
		objTenant := uuid.New()
		fe := allowEngine()
		h := NewHandler(fe, &fakeStore{})
		in := SimulateAuthzInput{
			PrincipalSubject: "svc-1",
			PrincipalRoles:   []string{"tenant.admin"},
			Action:           cedar.ActionGetObject.String(),
			ResourceName:     "tenants/" + objTenant.String() + "/collections/logs",
		}
		out, err := h.SimulateAuthz(authedCtx(tid), in)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !out.Allowed {
			t.Fatal("expected Allowed=true")
		}
		if !strings.Contains(out.Explanation, cedar.ActionGetObject.String()) || !strings.Contains(out.Explanation, in.ResourceName) {
			t.Fatalf("explanation missing action/resource: %q", out.Explanation)
		}
		// Call 0 is the InspectPolicy gate; call 1 is the simulated action.
		if len(fe.calls) != 2 {
			t.Fatalf("expected 2 authz calls (gate + simulate), got %d", len(fe.calls))
		}
		sim := fe.calls[1]
		if sim.action != cedar.ActionGetObject {
			t.Fatalf("simulated action: got %q want %q", sim.action, cedar.ActionGetObject)
		}
		if sim.resource.TenantID != objTenant || sim.resource.Collection != "logs" {
			t.Fatalf("resource from name: got tenant=%v key=%q want %v/logs", sim.resource.TenantID, sim.resource.Collection, objTenant)
		}
		if sim.princ.Subject != "svc-1" {
			t.Fatalf("principal subject: got %q want svc-1", sim.princ.Subject)
		}
		if len(sim.princ.Roles) != 1 || sim.princ.Roles[0] != "tenant.admin" {
			t.Fatalf("principal roles not forwarded: %+v", sim.princ.Roles)
		}
		if sim.princ.TenantID != objTenant {
			t.Fatalf("principal tenant should be the parsed resource tenant: got %v want %v", sim.princ.TenantID, objTenant)
		}
	})

	t.Run("denied decision → Allowed=false, no error", func(t *testing.T) {
		fe := &fakeEngine{authzFn: func(action cedar.Action, _ *cedar.Resource, _ *cedar.Principal) (cedar.Decision, error) {
			if action == cedar.ActionInspectPolicy {
				return cedar.DecisionAllow, nil // gate passes
			}
			return cedar.DecisionDeny, nil // simulated action denied
		}}
		h := NewHandler(fe, &fakeStore{})
		out, err := h.SimulateAuthz(authedCtx(tid), SimulateAuthzInput{
			Action:       cedar.ActionDeleteObject.String(),
			ResourceName: "tenants/" + tid.String(),
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if out.Allowed {
			t.Fatal("expected Allowed=false for a denied decision")
		}
	})
}

func TestGetEffectivePolicy(t *testing.T) {
	tid := uuid.New()

	t.Run("invalid resource name → parse error", func(t *testing.T) {
		h := NewHandler(allowEngine(), &fakeStore{})
		_, err := h.GetEffectivePolicy(authedCtx(tid), "tenants/bad-uuid", tid)
		wantCode(t, err, connect.CodeInvalidArgument)
		if !strings.Contains(err.Error(), "invalid tenant id") {
			t.Fatalf("expected parse error, got %v", err)
		}
	})

	t.Run("unauthenticated", func(t *testing.T) {
		h := NewHandler(allowEngine(), &fakeStore{})
		_, err := h.GetEffectivePolicy(context.Background(), "tenants/"+tid.String(), tid)
		wantCode(t, err, connect.CodeUnauthenticated)
	})

	t.Run("authz denied → permission denied", func(t *testing.T) {
		h := NewHandler(denyEngine(), &fakeStore{})
		_, err := h.GetEffectivePolicy(authedCtx(tid), "tenants/"+tid.String(), tid)
		wantCode(t, err, connect.CodePermissionDenied)
	})

	t.Run("store fetch error propagates", func(t *testing.T) {
		fs := &fakeStore{fetchFn: func(context.Context, uuid.UUID, string) (cedar.Layers, []byte, string, error) {
			return cedar.Layers{}, nil, "", errors.New("db down")
		}}
		h := NewHandler(allowEngine(), fs)
		_, err := h.GetEffectivePolicy(authedCtx(tid), "tenants/"+tid.String(), tid)
		if err == nil || !strings.Contains(err.Error(), "db down") {
			t.Fatalf("expected store error to propagate, got %v", err)
		}
		wantCode(t, err, connect.CodeInternal)
	})

	// The built-in layer comes first and the merged text is what the engine
	// compiles: the same function builds both.
	t.Run("tenant-only resource → built-in and tenant layers", func(t *testing.T) {
		const tenantRule = "permit(principal, action, resource);"
		fs := &fakeStore{fetchFn: func(_ context.Context, _ uuid.UUID, key string) (cedar.Layers, []byte, string, error) {
			if key != "" {
				t.Fatalf("tenant-only name must fetch empty collection, got %q", key)
			}
			return cedar.Layers{Tenant: tenantRule}, nil, "", nil
		}}
		h := NewHandler(allowEngine(), fs)
		out, err := h.GetEffectivePolicy(authedCtx(tid), "tenants/"+tid.String(), tid)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if want := cedar.CompiledText(tenantRule); out.MergedCedarPolicy != want {
			t.Fatalf("merged text is not what the engine compiles:\n%s", out.MergedCedarPolicy)
		}
		if len(out.Layers) != 2 {
			t.Fatalf("expected the built-in and tenant layers, got %d", len(out.Layers))
		}
		if l := out.Layers[0]; l.Source != BuiltinLayerSource || l.CedarPolicy != cedar.BuiltinPolicy() {
			t.Fatalf("first layer = %q, want the built-in", l.Source)
		}
		if l := out.Layers[1]; l.Source != "tenants/"+tid.String() || l.CedarPolicy != tenantRule ||
			l.EvaluatedCedarPolicy != tenantRule || l.Frozen {
			t.Fatalf("tenant layer = %+v", l)
		}
	})

	// Attribution comes off the store's own layers now. It used to be
	// recovered by splitting a joined string on a comment marker, which a
	// tenant policy containing that text would have defeated.
	t.Run("collection resource → tenant + collection layers, attributed", func(t *testing.T) {
		const tenantRule, objRule = `permit(principal, action == Action::"GetObject", resource);`,
			`forbid(principal, action == Action::"DeleteObject", resource);`
		objTenant := uuid.New()
		var gotTenant uuid.UUID
		var gotKey string
		fs := &fakeStore{fetchFn: func(_ context.Context, tenant uuid.UUID, key string) (cedar.Layers, []byte, string, error) {
			gotTenant, gotKey = tenant, key
			return cedar.Layers{Tenant: tenantRule, Collection: objRule}, nil, "", nil
		}}
		h := NewHandler(allowEngine(), fs)
		out, err := h.GetEffectivePolicy(authedCtx(tid), "tenants/"+objTenant.String()+"/collections/logs", tid)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if gotTenant != objTenant || gotKey != "logs" {
			t.Fatalf("store fetched (%v,%q), want %v/logs", gotTenant, gotKey, objTenant)
		}
		if len(out.Layers) != 3 {
			t.Fatalf("expected 3 layers, got %d", len(out.Layers))
		}
		if out.Layers[1].CedarPolicy != tenantRule {
			t.Fatalf("tenant layer text: %q", out.Layers[1].CedarPolicy)
		}
		if l := out.Layers[2]; l.CedarPolicy != objRule ||
			l.Source != "tenants/"+objTenant.String()+"/collections/logs" {
			t.Fatalf("collection layer = %+v", l)
		}
	})

	// The bucket layer sits between them, named by the bucket, and the merged
	// text carries it in the same order the engine compiles it.
	t.Run("collection in a bucket with a policy → tenant, bucket, collection", func(t *testing.T) {
		const bucket = "storageBackends/primary/buckets/shared"
		const tenantRule, bucketRule, objRule = `permit(principal, action == Action::"GetObject", resource);`,
			`permit(principal, action == Action::"PutObject", resource);`,
			`forbid(principal, action == Action::"DeleteObject", resource);`
		fs := &fakeStore{fetchFn: func(context.Context, uuid.UUID, string) (cedar.Layers, []byte, string, error) {
			return cedar.Layers{Tenant: tenantRule, Bucket: bucketRule, BucketName: bucket, Collection: objRule}, nil, "", nil
		}}
		h := NewHandler(allowEngine(), fs)
		out, err := h.GetEffectivePolicy(authedCtx(tid), "tenants/"+tid.String()+"/collections/logs", tid)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(out.Layers) != 4 || out.Layers[2].Source != bucket || out.Layers[2].CedarPolicy != bucketRule {
			t.Fatalf("layers = %+v, want the bucket's between the tenant's and the collection's", out.Layers)
		}
		b, c := strings.Index(out.MergedCedarPolicy, bucketRule), strings.Index(out.MergedCedarPolicy, objRule)
		if b < 0 || c < b {
			t.Fatalf("merged text out of order:\n%s", out.MergedCedarPolicy)
		}
	})

	// A stored layer that does not compile is not what the authorizer runs:
	// it runs a freeze over the layer's scope. The page has to say so, or an
	// operator debugging a deny reads rules nothing evaluates.
	t.Run("a layer that does not parse is shown frozen", func(t *testing.T) {
		const broken = "this is not cedar"
		fs := &fakeStore{fetchFn: func(context.Context, uuid.UUID, string) (cedar.Layers, []byte, string, error) {
			return cedar.Layers{Tenant: broken}, nil, "", nil
		}}
		h := NewHandler(allowEngine(), fs)
		out, err := h.GetEffectivePolicy(authedCtx(tid), "tenants/"+tid.String(), tid)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		l := out.Layers[1]
		if !l.Frozen || l.CedarPolicy != broken || l.EvaluatedCedarPolicy == broken ||
			!strings.Contains(l.EvaluatedCedarPolicy, "forbid") {
			t.Fatalf("tenant layer = %+v, want frozen with the freeze evaluated", l)
		}
		if strings.Contains(out.MergedCedarPolicy, broken) {
			t.Errorf("merged text carries the text nothing evaluates")
		}
	})

	// A collection with no policy of its own, in a bucket with none, still
	// lists both: the tab shows what a request on it is subject to, and the
	// answer "nothing more" is part of that. They were dropped, so picking
	// a collection changed nothing on the page.
	t.Run("empty bucket and collection layers are listed", func(t *testing.T) {
		const bucket = "storageBackends/primary/buckets/shared"
		fs := &fakeStore{fetchFn: func(context.Context, uuid.UUID, string) (cedar.Layers, []byte, string, error) {
			return cedar.Layers{Tenant: `permit(principal, action, resource);`, BucketName: bucket}, nil, "", nil
		}}
		h := NewHandler(allowEngine(), fs)
		out, err := h.GetEffectivePolicy(authedCtx(tid), "tenants/"+tid.String()+"/collections/logs", tid)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		var sources []string
		for _, l := range out.Layers {
			sources = append(sources, l.Source)
		}
		want := []string{BuiltinLayerSource, "tenants/" + tid.String(), bucket, "tenants/" + tid.String() + "/collections/logs"}
		if strings.Join(sources, ",") != strings.Join(want, ",") {
			t.Fatalf("layers = %v, want %v", sources, want)
		}
		if out.Layers[2].CedarPolicy != "" || out.Layers[3].CedarPolicy != "" {
			t.Errorf("empty layers carry text: %+v", out.Layers[2:])
		}
	})

	t.Run("a name that is not one is InvalidArgument", func(t *testing.T) {
		h := NewHandler(allowEngine(), &fakeStore{})
		_, err := h.GetEffectivePolicy(authedCtx(tid), "tenants/not-a-uuid", tid)
		wantCode(t, err, connect.CodeInvalidArgument)
	})
}

func TestParseSimulateResource(t *testing.T) {
	fallback := uuid.New()
	tenant := uuid.New()

	t.Run("tenant + collection name", func(t *testing.T) {
		gotT, gotK, err := parseSimulateResource("tenants/"+tenant.String()+"/collections/logs", fallback)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if gotT != tenant || gotK != "logs" {
			t.Fatalf("got (%v,%q), want %v/logs", gotT, gotK, tenant)
		}
	})

	// A collection may contain '/'. Taking the next path segment read
	// "e2e/logs" as "e2e" — another collection, with another policy.
	t.Run("a collection containing a slash", func(t *testing.T) {
		gotT, gotK, err := parseSimulateResource("tenants/"+tenant.String()+"/collections/e2e/logs", fallback)
		if err != nil || gotT != tenant || gotK != "e2e/logs" {
			t.Fatalf("got (%v,%q,%v), want %v/e2e/logs", gotT, gotK, err, tenant)
		}
	})

	t.Run("an object in such a collection", func(t *testing.T) {
		name := "tenants/" + tenant.String() + "/collections/e2e/logs/objects/" + uuid.New().String()
		gotT, gotK, err := parseSimulateResource(name, fallback)
		if err != nil || gotT != tenant || gotK != "e2e/logs" {
			t.Fatalf("got (%v,%q,%v), want %v/e2e/logs", gotT, gotK, err, tenant)
		}
	})

	t.Run("tenant-only name", func(t *testing.T) {
		gotT, gotK, err := parseSimulateResource("tenants/"+tenant.String(), fallback)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if gotT != tenant || gotK != "" {
			t.Fatalf("got (%v,%q), want %v/empty", gotT, gotK, tenant)
		}
	})

	t.Run("invalid tenant uuid in 4-part name errors", func(t *testing.T) {
		if _, _, err := parseSimulateResource("tenants/nope/collections/k", fallback); err == nil {
			t.Fatal("expected error for invalid tenant uuid")
		}
	})

	t.Run("invalid tenant uuid in 2-part name errors", func(t *testing.T) {
		if _, _, err := parseSimulateResource("tenants/nope", fallback); err == nil {
			t.Fatal("expected error for invalid tenant uuid")
		}
	})

	t.Run("backend/bucket name falls back to principal tenant", func(t *testing.T) {
		gotT, gotK, err := parseSimulateResource("storageBackends/s3-eu", fallback)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if gotT != fallback || gotK != "" {
			t.Fatalf("got (%v,%q), want fallback %v/empty", gotT, gotK, fallback)
		}
	})
}

// The simulated principal must carry the credential KIND, or a simulation
// cannot reproduce a decision from a policy that reads `principal.kind` — the
// built-in permit letting a machine delete its own objects is one — and would
// answer "denied" for a call that succeeds in production.
func TestSimulateAuthz_CarriesThePrincipalKind(t *testing.T) {
	tid := uuid.New()
	fe := allowEngine()
	h := NewHandler(fe, &fakeStore{})

	_, err := h.SimulateAuthz(authedCtx(tid), SimulateAuthzInput{
		PrincipalSubject: "acme",
		PrincipalKind:    "capability",
		Action:           "DeleteObject",
		ResourceName:     "tenants/" + tid.String() + "/collections/k",
	})
	if err != nil {
		t.Fatalf("SimulateAuthz: %v", err)
	}
	// Two calls: the InspectPolicy gate, then the simulation itself.
	if len(fe.calls) == 0 {
		t.Fatal("the engine was never asked")
	}
	last := fe.calls[len(fe.calls)-1]
	if last.princ.Kind != "capability" {
		t.Fatalf("simulated principal kind = %q, want %q", last.princ.Kind, "capability")
	}
}

// The simulated principal is of the tenant the request names, as a real
// caller is of its own. One of another tenant reaches the resource only as a
// platform admin, so any other is refused before a policy is asked, and a
// platform admin is evaluated as of its own tenant, as Cedar sees it. With no
// tenant named it is the resource's, a member's question.
func TestSimulateAuthz_PrincipalTenant(t *testing.T) {
	resourceTenant, otherTenant := uuid.New(), uuid.New()
	for _, tc := range []struct {
		name        string
		tenant      uuid.UUID
		roles       []string
		wantAsked   bool
		wantTenant  uuid.UUID
		wantAllowed bool
	}{
		{name: "no tenant named is a member", wantAsked: true, wantTenant: resourceTenant, wantAllowed: true},
		{name: "the resource's tenant", tenant: resourceTenant, wantAsked: true, wantTenant: resourceTenant, wantAllowed: true},
		{name: "another tenant is refused before policy", tenant: otherTenant, roles: []string{"tenant.admin"}},
		{name: "a platform admin of another tenant is asked as itself", tenant: otherTenant,
			roles: []string{apiutil.RolePlatformAdmin}, wantAsked: true, wantTenant: otherTenant, wantAllowed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fe := allowEngine()
			h := NewHandler(fe, &fakeStore{})
			out, err := h.SimulateAuthz(authedCtx(resourceTenant), SimulateAuthzInput{
				PrincipalSubject: "someone", PrincipalTenantID: tc.tenant, PrincipalRoles: tc.roles,
				Action: "GetObject", ResourceName: "tenants/" + resourceTenant.String() + "/collections/k",
			})
			if err != nil {
				t.Fatalf("SimulateAuthz: %v", err)
			}
			var simulated []engineCall
			for _, c := range fe.calls {
				if c.action != cedar.ActionInspectPolicy {
					simulated = append(simulated, c)
				}
			}
			if asked := len(simulated) > 0; asked != tc.wantAsked {
				t.Fatalf("policy asked %v, want %v", asked, tc.wantAsked)
			}
			if tc.wantAsked && simulated[0].princ.TenantID != tc.wantTenant {
				t.Fatalf("principal tenant %v, want %v", simulated[0].princ.TenantID, tc.wantTenant)
			}
			if out.Allowed != tc.wantAllowed {
				t.Fatalf("allowed = %v, want %v (%s)", out.Allowed, tc.wantAllowed, out.Explanation)
			}
		})
	}
}
