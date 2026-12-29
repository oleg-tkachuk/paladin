// Package cedar wraps the Cedar policy engine for Paladin authorization decisions.
//
// Decisions are synchronous, in-process, and sub-millisecond. Policies are
// loaded from Postgres (see Store) and compiled on change. Hot-path callers
// get a pre-compiled *cedar.PolicySet via Engine.loadCompiled.
package cedar

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	cedar "github.com/cedar-policy/cedar-go"
	cedartypes "github.com/cedar-policy/cedar-go/types"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/capop"
	"github.com/oleg-tkachuk/paladin/backend/internal/clientip"
	"github.com/oleg-tkachuk/paladin/backend/internal/clienttext"
)

// Decision is the outcome of an authorization check.
type Decision uint8

const (
	DecisionDeny Decision = iota
	DecisionAllow
)

// Action names a Cedar action. Its one field is unexported, so the only
// values that exist are the ones declared below: a handler cannot pass a bare
// string the schema does not know, which is how CapabilityService once asked
// Cedar about "issue" — an action no policy could name, so every role but
// platform.admin was denied. The zero Action is never valid; the engine
// refuses it rather than deny it quietly.
type Action struct{ name string }

// String is the action's Cedar name, as `Action::"<name>"` spells it.
func (a Action) String() string { return a.name }

// declared is every action in declaration order; the schema tests hold it
// equal to the actions policies/schema.cedarschema declares.
var declared []Action

func declare(name string) Action {
	a := Action{name: name}
	declared = append(declared, a)
	return a
}

// Actions returns every declared action.
func Actions() []Action { return slices.Clone(declared) }

// LookupAction resolves a Cedar action name supplied at run time — a policy
// simulation request — to its declared Action.
func LookupAction(name string) (Action, bool) {
	for _, a := range declared {
		if a.name == name {
			return a, true
		}
	}
	return Action{}, false
}

// ErrUndeclaredAction is returned for the zero Action.
var ErrUndeclaredAction = errors.New("undeclared action")

// Action identifiers mirror the Cedar schema (policies/schema.cedarschema).
var (
	// Object-scoped actions (data plane).
	ActionPutObject     = declare("PutObject")
	ActionPresignPut    = declare("PresignPut")
	ActionGetObject     = declare("GetObject")
	ActionPresignGet    = declare("PresignGet")
	ActionHeadObject    = declare("HeadObject")
	ActionDeleteObject  = declare("DeleteObject")
	ActionRestoreObject = declare("RestoreObject")
	ActionUpdateObject  = declare("UpdateObject")
	ActionCopyObject    = declare("CopyObject")

	// Object Lock (ADR-0013). Separate from UpdateObject: a COMPLIANCE
	// retention window cannot be shortened by anyone, so this action lets its
	// holder make an object permanently undeletable. Write access to a
	// collection must not imply it. Legal hold is split off again because it
	// is reversible and so safe to delegate more widely.
	ActionSetObjectRetention = declare("SetObjectRetention")
	ActionSetObjectLegalHold = declare("SetObjectLegalHold")
	ActionReadObjectLock     = declare("ReadObjectLock")

	// SetObjectTaint flags or clears an object's taint signals. Its own
	// action: clearing a flag re-opens content to agents whose capability
	// lacks AllowTaintedRead, which write access must not imply.
	ActionSetObjectTaint = declare("SetObjectTaint")

	// Share links (ADR-0053). Creating a link publishes an object to anyone
	// holding its URL, so it is its own action, which GetObject does not
	// imply. The context carries ttl_seconds, max_downloads and unlimited,
	// so a policy can bound the links it allows. GetShareLink is authorised
	// as ListShareLinks.
	ActionCreateShareLink = declare("CreateShareLink")
	ActionListShareLinks  = declare("ListShareLinks")
	ActionRevokeShareLink = declare("RevokeShareLink")

	// ReadObjectPlacement reveals where an object physically lives — its
	// storage backend, bucket and key inside the bucket (Object.placement).
	// Its own action because that is infrastructure detail, not object
	// content: GetObject does not imply it. No default tenant policy grants
	// it, so only platform.admin (the built-in permit) sees placement until a
	// tenant policy permits it to someone. Evaluated after the read itself is
	// authorised, on the same resource; a denial leaves the field unset and
	// never fails the read.
	ActionReadObjectPlacement = declare("ReadObjectPlacement")

	// Collection-scoped actions (admin plane).
	ActionManageCollection       = declare("ManageCollection")
	ActionBindCollectionToBucket = declare("BindCollectionToBucket")

	// Backend-scoped actions.
	ActionManageBackend = declare("ManageBackend")
	ActionReadBackend   = declare("ReadBackend")

	// Bucket-scoped actions.
	ActionManageBucket = declare("ManageBucket")
	ActionReadBucket   = declare("ReadBucket")

	// EnsureTenantStorage — data-plane self-provisioning. A tenant member
	// (including an api_token principal, aud=data) idempotently ensures its
	// OWN shared bucket + object-keys without a platform-admin credential.
	// The handler forces the resource tenant to the caller's own tenant, so
	// the default-policy permit is self-scoped via `principal in Tenant`
	// membership — the same gate that admits the PAT for PresignPut.
	ActionEnsureTenantStorage = declare("EnsureTenantStorage")

	// Granular bucket sub-actions. Splitting ManageBucket lets compliance
	// roles get fine-grained authority — e.g. ConfigureLock without
	// SetReplication (data-residency risk) — without granting full bucket
	// ownership.
	ActionConfigureBucketPolicy = declare("ConfigureBucketPolicy")
	ActionConfigureLifecycle    = declare("ConfigureLifecycle")
	ActionConfigureLock         = declare("ConfigureLock")
	ActionConfigureVersioning   = declare("ConfigureVersioning")
	ActionConfigureReplication  = declare("ConfigureReplication")

	// ConfigurePublicRead makes data readable by anyone with its URL: creating
	// a public bucket or a public collection (ADR-0027). Its own action, so
	// that holding ManageBucket or ManageCollection is not enough to publish.
	ActionConfigurePublicRead = declare("ConfigurePublicRead")

	// Sensitive backend ops. Separate action so a "secrets.rotator" role
	// can rotate credentials without inheriting full ManageBackend rights.
	ActionRotateBackendCredentials = declare("RotateBackendCredentials")

	// Policy engine introspection. Gates ValidatePolicy / SimulateAuthz /
	// GetEffectivePolicy — these leak schema/policy text and shouldn't be
	// open to any authenticated principal.
	ActionInspectPolicy = declare("InspectPolicy")

	// Tenant-scoped actions.
	ActionManageTenant = declare("ManageTenant")
	ActionReadTenant   = declare("ReadTenant")

	// IAM User-scoped actions (manage other users, not the principal).
	ActionManageUser    = declare("ManageUser")
	ActionReadUser      = declare("ReadUser")
	ActionResetPassword = declare("ResetPassword")
	ActionGrantScopes   = declare("GrantScopes")

	// User-settings actions. Resource is the User entity (the user whose
	// settings are read/written). The principal-as-target case (a user
	// editing their own settings) is the common path — handlers short-circuit
	// to allow without a Cedar round-trip when subject matches. Cedar still
	// gates the cross-user case (admin viewing a teammate's timezone).
	ActionReadUserSettings   = declare("ReadUserSettings")
	ActionManageUserSettings = declare("ManageUserSettings")

	// The OAuth grants a user gave clients (ADR-0035): listing them and
	// ending one. Resource is the User holding them. A user's own, and a
	// tenant admin's for the tenant's users, are built-in permits.
	ActionReadOAuthGrants  = declare("ReadOAuthGrants")
	ActionRevokeOAuthGrant = declare("RevokeOAuthGrant")

	// The capabilities acting on a user's behalf: those exchanged under the
	// user's OAuth grants. Resource is the User; built-in permits as for the
	// grants.
	ActionReadUserCapabilities = declare("ReadUserCapabilities")

	// Quota-scoped actions. Resource is the Tenant or Bucket entity (no
	// dedicated Quota entity — quota config attaches 1:1 to the parent).
	ActionManageQuota     = declare("ManageQuota")
	ActionReadQuota       = declare("ReadQuota")
	ActionResetQuotaUsage = declare("ResetQuotaUsage")

	// AuditLog-scoped actions. Resource is the Tenant entity (audit lines
	// are tenant-scoped via actor_tenant_id).
	ActionReadAuditLog   = declare("ReadAuditLog")
	ActionExportAuditLog = declare("ExportAuditLog")

	// EventSubscription-scoped actions. Resource is the Tenant entity.
	ActionManageSubscription = declare("ManageSubscription")
	ActionReadSubscription   = declare("ReadSubscription")
	ActionTestSubscription   = declare("TestSubscription")

	// Operation-scoped actions (long-running async ops: BatchDelete /
	// BatchCopy / etc.). Resource is the Tenant entity carrying the
	// op's tenant_id.
	ActionReadOperation   = declare("ReadOperation")
	ActionCancelOperation = declare("CancelOperation")

	// OAuth consent (ADR-0009). Checked at /oauth/authorize when a user
	// approves an OAuth client. Resource is the Tenant entity; the request
	// context carries oauth_client_id + oauth_scopes so a tenant policy can
	// forbid specific clients/scopes. Permitted by default for any
	// authenticated principal via the built-in policy.
	ActionAuthorizeOAuth = declare("AuthorizeOAuth")

	// Billing-scoped actions. Resource is the Tenant entity. Used by
	// BillingService (admin plane) over the charges ledger from
	// the schema baseline (001_initial_schema.sql).
	ActionReadBilling = declare("ReadBilling")

	// Tenant-budget actions (admin plane, TenantBudgetService). Resource is
	// the Tenant entity whose budget is read or set. Reading it — its ceiling,
	// spend and holds — is a tenant admin's for its own tenant (a built-in
	// permit); setting it is the platform's, as the ceiling bounds what the
	// tenant may spend.
	ActionReadTenantBudget   = declare("ReadTenantBudget")
	ActionManageTenantBudget = declare("ManageTenantBudget")

	// Capability actions (admin plane, CapabilityService). Resource is the
	// CALLER's own Tenant entity: which tenant a call may reach beyond its own
	// is decided in the handler (capabilityh.spansTenants), not here. Read
	// covers GetCapability, ListCapabilities, GetCapabilityUsage and GetBiscuitUsage; Revoke covers RevokeBiscuit.
	// Delegate asks DelegateCapability as the presented capability, in that
	// capability's own tenant.
	ActionIssueCapability    = declare("IssueCapability")
	ActionDelegateCapability = declare("DelegateCapability")
	ActionRevokeCapability   = declare("RevokeCapability")
	ActionReadCapability     = declare("ReadCapability")

	// API-token actions (admin plane, APITokenService). Named apart from the
	// capability actions on purpose: a grant to revoke or read one credential
	// type must not carry over to the other. Resource is the caller's own
	// Tenant; another tenant's tokens are handler-gated to platform.admin.
	ActionCreateAPIToken = declare("CreateAPIToken")
	ActionRevokeAPIToken = declare("RevokeAPIToken")
	ActionReadAPIToken   = declare("ReadAPIToken")

	// InspectMCP gates the read-only MCP inspection surface (MCPInspectService:
	// live sessions, profiles and tool catalog, bridge status). Resource is the
	// caller's own Tenant.
	ActionInspectMCP = declare("InspectMCP")

	// ManageOAuthClient gates deleting an OAuth Authorization Server client
	// (OAuthClientService). A client's grants span every tenant, so the
	// handler holds it to platform.admin first; the resource is the caller's
	// own Tenant, which lets a tenant policy forbid it.
	ActionManageOAuthClient = declare("ManageOAuthClient")
)

// Entity type names — must match the Cedar schema exactly.
const (
	entityTypeTenant         = "Tenant"
	entityTypeCollection     = "Collection"
	entityTypeBucket         = "Bucket"         // physical S3 bucket
	entityTypeStorageBackend = "StorageBackend" // physical backend
	entityTypeObject         = "Object"
	entityTypeUser           = "User"
	entityTypeAction         = "Action"
)

// Principal represents the authenticated caller, matching Cedar entity `User`.
//
// TenantSlug is optional. When set, it becomes the canonical Cedar `Tenant::"…"`
// UID key (so policies read `Tenant::"acme"` rather than the UUID). The UUID
// stays as a `tenant_id` attribute for policies that key on it. When unset,
// the UID falls back to the UUID string for backwards compatibility.
type Principal struct {
	Subject    string
	TenantID   uuid.UUID
	TenantSlug string
	// Kind is the wire name of the credential type behind this principal
	// ("user", "api_key", "service_account", "capability") — see
	// auth.PrincipalKind.String(). Exposed to Cedar as `principal.kind` so a
	// policy can distinguish a machine credential from a person: the built-in
	// delete permit turns on exactly that difference.
	//
	// Empty when the constructing path does not carry it. A policy comparing
	// against a kind then matches nothing, which is the fail-closed default.
	Kind  string
	Roles []string
	// Scopes are the JWT-carried scope strings (already in wire form,
	// e.g. "objects:read:tenant_id/collection/key"). Exposed to Cedar as
	// `principal.scopes` so policies can match scope prefixes for
	// fine-grained delegation. Empty when the principal carries roles only.
	Scopes []string
	// OAuthClientID and OAuthScopes are the OAuth grant the principal acts
	// under (ADR-0035). IsAuthorized exposes them as context.oauth_client_id
	// and context.oauth_scopes when the caller's RequestContext names none.
	OAuthClientID string
	OAuthScopes   []string
}

// Resource is the entity under authorization. Different fields are
// populated depending on the action target:
//
//   - Object:        TenantID + Collection + Key + ObjectID + bucket fields
//   - Collection:     TenantID + Collection  (+ bucket fields if known)
//   - Bucket:        BackendID + BucketName + (optional OwnerTenantID)
//   - StorageBackend: BackendID
//   - Tenant:        TenantID
//
// The engine uses the populated fields to emit only the relevant Cedar
// entities. Unknown fields stay zero-valued.
type Resource struct {
	// Tenant scope.
	TenantID   uuid.UUID
	TenantSlug string // optional; preferred for Cedar Tenant UID when set

	// Collection + Object.
	Collection  string
	Key         string
	ObjectID    uuid.UUID
	State       string
	SizeBytes   int64
	ContentType string
	Tags        map[string]string

	// Physical bucket + backend (admin plane).
	BackendID     string
	BucketName    string
	OwnerTenantID uuid.UUID // empty = shared bucket

	// IAM target identity (the user BEING managed — distinct from the
	// principal, who is always a User keyed by Subject).
	TargetUserID  uuid.UUID
	TargetSubject string // user's login subject — exposed to Cedar as resource.subject
}

// RequestContext carries per-request attributes matched against Cedar context.
type RequestContext struct {
	SizeBytes   int64
	ContentType string
	Now         time.Time
	IP          string

	// OAuth context (ADR-0009, ADR-0035): at consent, the client being
	// authorized and the scopes it requested; on any other check, the grant
	// the principal acts under. Exposed to policies as context.oauth_client_id
	// + context.oauth_scopes so a tenant can forbid specific clients/scopes.
	// Zero values when no OAuth client is involved.
	OAuthClientID string
	OAuthScopes   []string

	// Share link context (CreateShareLink): the link's TTL in seconds, its
	// download limit, and whether it has none. Zero on any other check.
	ShareTTLSeconds   int64
	ShareMaxDownloads int64
	ShareUnlimited    bool
}

// Engine is a thread-safe Cedar authorizer with a compiled-policy cache.
//
// The cache is keyed by (tenant, collection). Empty collection means "tenant-level
// inherited policy only". Cache entries are invalidated by Store.Watch
// events.
type Engine struct {
	store Store

	// compiled is a sync.Map[cacheKey] *compiledPolicy{hash, policy, expiresAt}
	compiled sync.Map

	// ttl bounds how long a cached compile is served before re-fetch.
	// Set short (~30s) so a missed invalidation event self-corrects.
	ttl time.Duration

	// canonicalCollectionEUID switches the Collection entity UID from the legacy
	// `{tenant_uuid}/{collection}` form to the canonical A-shape name
	// (ADR-0014). Only takes effect where (backend, bucket) are in scope on the
	// request; attribute/parent-based policies are unaffected by the UID string
	// either way. Default off; flip per-environment after confirming no policy
	// hardcodes a `resource == Collection::"…"` literal.
	canonicalCollectionEUID bool

	// log surfaces policy-EVALUATION errors (a policy that fails to evaluate is
	// SKIPPED by cedar — a skipped forbid could otherwise flip a deny to an
	// allow). Nil-safe: NewEngine defaults it to a no-op.
	log *zap.Logger

	// recorder is told of decisions (SetRecorder); nil for none.
	recorder DecisionRecorder

	m metrics
}

// EngineOption configures an Engine at construction.
type EngineOption func(*Engine)

// WithCanonicalCollectionEUID enables the canonical A-shape Collection entity
// UID (ADR-0014, Phase 1). Off by default.
func WithCanonicalCollectionEUID(on bool) EngineOption {
	return func(e *Engine) { e.canonicalCollectionEUID = on }
}

// WithLogger wires a logger so policy-evaluation errors are surfaced (not just
// counted). Default: no-op.
func WithLogger(l *zap.Logger) EngineOption {
	return func(e *Engine) {
		if l != nil {
			e.log = l
		}
	}
}

type cacheKey struct {
	tenant     uuid.UUID
	collection string
}

type compiledPolicy struct {
	hash []byte
	// recordHash names the whole compiled text to the decision recorder.
	recordHash [sha256.Size]byte
	policySet  *cedar.PolicySet
	// degraded names the tenant-authored layers (LayerTenant, LayerBucket, LayerCollection) that
	// did not parse and were replaced by a freeze. Empty in the normal case.
	// Kept so a reader can tell a scope that denies from a scope that cannot
	// answer.
	degraded []string
	// tenantSlug is the DB-authoritative slug for this policy's tenant
	// (ADR-0016). Cached with the policy so keying tenant membership on the
	// trusted slug costs no extra query on the authz hot path.
	tenantSlug string
	// perObjectEval is true when at least one policy in the set reads a
	// per-object resource attribute (analysed once at compile time). List
	// handlers use it to decide between a single collection-scoped Cedar check
	// and a per-row check. See NeedsPerObjectEval.
	perObjectEval bool
	expiresAt     time.Time
}

// NewEngine constructs an Engine. Call Start to kick off the invalidation loop.
func NewEngine(store Store, ttl time.Duration, opts ...EngineOption) *Engine {
	if ttl == 0 {
		ttl = 30 * time.Second
	}
	e := &Engine{store: store, ttl: ttl, log: zap.NewNop()}
	for _, o := range opts {
		o(e)
	}
	return e
}

// Start begins watching the Store for policy changes. Cancel ctx to stop.
func (e *Engine) Start(ctx context.Context) error {
	events, err := e.store.Watch(ctx)
	if err != nil {
		return fmt.Errorf("cedar: watch store: %w", err)
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				if ev.ResyncAll {
					// The watcher reconnected after a dropped LISTEN and may
					// have missed invalidations. Drop the whole compiled cache;
					// every scope re-fetches on next use (bounded staleness
					// ends now instead of at the TTL).
					e.m.watchResyncs.Add(1)
					e.flushCompiled()
					continue
				}
				if ev.AllScopes {
					// A bucket policy changed. Every collection bound to that
					// bucket, in any tenant, compiled it in, and the engine
					// does not know which those are.
					e.flushCompiled()
					continue
				}
				if ev.Collection == "" {
					// Tenant-level change: the inherited text is concatenated
					// into every collection-scoped compile, so drop all of the
					// tenant's entries, not just the tenant-level one.
					e.compiled.Range(func(k, _ any) bool {
						if k.(cacheKey).tenant == ev.TenantID {
							e.compiled.Delete(k)
						}
						return true
					})
				} else {
					e.compiled.Delete(cacheKey{tenant: ev.TenantID, collection: ev.Collection})
				}
			}
		}
	}()
	return nil
}

// flushCompiled drops every compiled policy; each scope re-fetches on use.
func (e *Engine) flushCompiled() {
	e.compiled.Range(func(k, _ any) bool {
		e.compiled.Delete(k)
		return true
	})
}

// IsAuthorized evaluates the applicable policies for (principal, action, resource).
//
// Authorizer is the narrow interface handlers depend on. *Engine is the
// production implementation; tests inject a permissive or recording fake.
type Authorizer interface {
	IsAuthorized(ctx context.Context, p *Principal, action Action, r *Resource, rc RequestContext) (Decision, error)
}

// Returns DecisionAllow only when ≥1 `permit` matches AND no `forbid` matches.
// Errors indicate engine faults (policy fetch/compile), not denials.
func (e *Engine) IsAuthorized(ctx context.Context, p *Principal, action Action, r *Resource, rc RequestContext) (Decision, error) {
	if action == (Action{}) {
		return DecisionDeny, ErrUndeclaredAction
	}
	// loadCompiled loads the resource-tenant's policy by the TRUSTED UUID and
	// returns that tenant's DB-authoritative slug. The slug — never the
	// JWT-supplied one — keys tenant membership in the entity graph (ADR-0016),
	// so a spoofed tenant_slug claim cannot satisfy a member permit.
	cp, err := e.loadCompiled(ctx, r.TenantID, r.Collection)
	if err != nil {
		e.m.compileErrs.Add(1)
		return DecisionDeny, err
	}

	req := DecisionRequest{Principal: *p, Action: action, Resource: *r, Context: rc, CapabilityOp: capop.Admitted(ctx)}
	// context.oauth_*: the grant the principal acts under, on every request
	// and not only at consent, unless the caller set one (ADR-0035).
	if rc.OAuthClientID == "" {
		req.Context.OAuthClientID, req.Context.OAuthScopes = p.OAuthClientID, p.OAuthScopes
	}
	// context.ip: the client address the listener resolved from its trusted
	// proxies (clientip.Middleware), unless the caller set one.
	if rc.IP == "" {
		if a, ok := clientip.FromContext(ctx); ok {
			req.Context.IP = a.String()
		}
	}
	if rc.Now.IsZero() {
		req.Context.Now = time.Now()
	}

	decision, diag := e.evaluate(cp.policySet, cp.tenantSlug, &req)
	errored := len(diag.Errors) > 0
	// A resource of no tenant is decided by the built-in layer alone, which no
	// tenant's policy changes.
	if e.recorder != nil && r.TenantID != uuid.Nil() && !unrecorded(ctx) {
		e.recorder.RecordDecision(&RecordedDecision{
			Request: req, Allowed: bool(decision) && !errored, Errored: errored, PolicyHash: cp.recordHash,
		})
	}
	if errored {
		// A policy that errors at evaluation is SKIPPED by cedar — including,
		// possibly, a `forbid` that should have matched, which would flip a
		// deny into an accidental ALLOW. Never let an eval error become an
		// allow: fail closed, count it, and log which policies faulted so the
		// broken policy gets fixed rather than silently mis-authorising.
		e.m.evalErrs.Add(1)
		e.log.Warn("cedar: policy evaluation errors; denying (fail-closed)",
			zap.Stringer("action", action),
			zap.Int("error_count", len(diag.Errors)),
			zap.String("errors", fmt.Sprint(diag.Errors)),
		)
		e.m.authzDenied.Add(1)
		return DecisionDeny, nil
	}
	if bool(decision) {
		e.m.authzAllowed.Add(1)
		return DecisionAllow, nil
	}
	e.m.authzDenied.Add(1)
	return DecisionDeny, nil
}

// loadCompiled returns the cached (or freshly fetched + compiled) policy entry
// for the scope, refreshing on TTL expiry. The per-object-eval flag is analysed
// once here, on the compile path, so the authz hot path never re-inspects the
// policy AST.
func (e *Engine) loadCompiled(ctx context.Context, tenantID uuid.UUID, collection string) (*compiledPolicy, error) {
	key := cacheKey{tenant: tenantID, collection: collection}
	if v, ok := e.compiled.Load(key); ok {
		cp := v.(*compiledPolicy)
		if time.Now().Before(cp.expiresAt) {
			e.m.cacheHits.Add(1)
			return cp, nil
		}
	}
	e.m.cacheMisses.Add(1)

	layers, hash, slug, err := e.store.Fetch(ctx, tenantID, collection)
	if err != nil {
		return nil, fmt.Errorf("cedar: fetch policy: %w", err)
	}
	text, degraded := e.degradeUnparseableLayers(layers, tenantID, collection)
	set, err := compile(text)
	if err != nil {
		// Reaching here means the BUILT-IN layer does not compile, or the
		// degradation above produced something that does not. Tenant-authored
		// text can no longer get this far: degradeUnparseableLayers has already
		// replaced any layer that fails to parse.
		//
		// So this is a bug in the binary rather than a state of the data, and
		// TestBuiltinPolicyCompiles exists to catch it before a process ever
		// serves a request.
		return nil, fmt.Errorf("%w for tenant %s collection %q: %w",
			ErrPolicyUnparseable, tenantID, collection, err)
	}
	if len(degraded) > 0 {
		e.m.compileErrs.Add(1)
		e.log.Warn("cedar: stored policy layer does not compile; scope frozen except its own repair",
			zap.String("tenant_id", tenantID.String()),
			zap.String("collection", collection),
			zap.Strings("degraded_layers", degraded),
		)
	}
	cp := &compiledPolicy{
		hash:          hash,
		recordHash:    recordedPolicyHash(hash),
		policySet:     set,
		degraded:      degraded,
		tenantSlug:    slug,
		perObjectEval: policyReadsPerObjectResourceAttr(set),
		expiresAt:     time.Now().Add(e.ttl),
	}
	e.compiled.Store(key, cp)
	return cp, nil
}

// PerObjectEvaluator is the optional capability an Authorizer may expose so a
// list handler can choose between one collection-scoped Cedar check and per-row
// checks. *Engine implements it; permissive test fakes need not — the handler
// then takes the cheap single-check path.
type PerObjectEvaluator interface {
	NeedsPerObjectEval(ctx context.Context, tenantID uuid.UUID, collection string) (bool, error)
}

// NeedsPerObjectEval reports whether the policies applicable to (tenantID,
// collection) decide on per-object resource attributes (tags, state, size, …),
// so a list handler must Cedar-check each returned object individually. It is
// false when every applicable policy is constant across the collection scope
// (reads only tenant_id/collection, or no resource attributes at all), in which
// case the single up-front collection-scoped check already covers the whole page.
//
// Only a policy whose action scope can take one of listingPerRowActions counts:
// the per-row pass asks for those and nothing else, and a policy scoped to other actions
// (the default policy's upload blocklist reads resource.key under PutObject and
// PresignPut) matches none of those requests. The schema declares no action
// groups, so a scope naming actions takes exactly them. Before this, that one
// upload rule put nearly every tenant's listing on per-row evaluation and
// withheld its facet counts.
func (e *Engine) NeedsPerObjectEval(ctx context.Context, tenantID uuid.UUID, collection string) (bool, error) {
	cp, err := e.loadCompiled(ctx, tenantID, collection)
	if err != nil {
		e.m.compileErrs.Add(1)
		return false, err
	}
	return cp.perObjectEval, nil
}

// constantResourceAttrs are the Object resource attributes that do NOT vary
// across a ListObjects page — they ARE the collection scope. A policy reading
// only these decides identically for every object under the collection, so the
// single up-front check suffices. Every other resource attribute (key, state,
// size_bytes, content_type, tags, bucket_name, backend_id, and any future one)
// varies per object and forces per-row evaluation.
var constantResourceAttrs = map[string]bool{
	"tenant_id":  true,
	"collection": true,
	// scope_keys is the Go-precomputed set of scope-strings that admit the
	// resource (see resourceScopeKeys / the scope-enforcement built-in). Within
	// a single Collection scope it is CONSTANT — a Collection binds to one bucket
	// under one backend in one tenant, so tenant:/backend:/bucket:/collection:
	// are all fixed across a ListObjects page. Marking it constant keeps the
	// scope-enforcement forbid (present in every compiled set) from forcing
	// per-row Cedar evaluation on every list handler. Real tenant policies that
	// read a genuinely per-object attr (tags/state/size/…) still trigger per-row
	// eval on that attr; this entry only neutralizes the built-in's own read.
	"scope_keys": true,
	// user_id and subject belong to the User resource of the settings and user
	// actions, never to an Object, so on a ListObjects page they are absent for
	// every row alike. Listed so the own-settings built-in, which reads
	// user_id, does not force per-row evaluation on every list.
	"user_id": true,
	"subject": true,
}

// policyReadsPerObjectResourceAttr walks every policy in the set (via its Cedar
// JSON form) and reports whether any reads a per-object resource attribute. On a
// marshal/parse fault it returns true — the safe default is to evaluate per row
// rather than risk skipping a policy that declines individual objects.
func policyReadsPerObjectResourceAttr(set *cedar.PolicySet) bool {
	for _, p := range set.All() {
		js, err := p.MarshalJSON()
		if err != nil {
			return true // conservative: don't skip a policy we can't inspect
		}
		var tree map[string]any
		if err := json.Unmarshal(js, &tree); err != nil {
			return true
		}
		if mayApplyToAnyAction(tree, listingPerRowActions) && walkReadsPerObjectResourceAttr(tree) {
			return true
		}
	}
	return false
}

// Cedar JSON's action-scope operators.
const (
	scopeOpAll = "All"
	scopeOpEq  = "=="
	scopeOpIn  = "in"
)

// listingPerRowActions are the actions a listing decides object by object:
// whether the caller may see each row, and whether it may see where the row
// is stored.
var listingPerRowActions = []Action{ActionGetObject, ActionReadObjectPlacement}

// mayApplyToAnyAction reports whether a policy, in its Cedar JSON form, can
// match a request for one of actions. A scope it does not recognise counts as
// yes: skipping a policy that might apply is the one mistake this must not make.
func mayApplyToAnyAction(policy map[string]any, actions []Action) bool {
	scope, ok := policy["action"].(map[string]any)
	if !ok {
		return true
	}
	switch scope["op"] {
	case scopeOpAll:
		return true
	case scopeOpEq, scopeOpIn:
		var named []any
		if e, ok := scope["entity"]; ok {
			named = append(named, e)
		}
		if es, ok := scope["entities"].([]any); ok {
			named = append(named, es...)
		}
		if len(named) == 0 {
			return true
		}
		for _, e := range named {
			m, ok := e.(map[string]any)
			if !ok {
				return true
			}
			for _, a := range actions {
				if m["id"] == a.String() {
					return true
				}
			}
		}
		return false
	}
	return true
}

// walkReadsPerObjectResourceAttr recursively scans a decoded Cedar JSON
// expression tree for an attribute access (`.`) or presence test (`has`) rooted
// directly at the `resource` variable whose attribute is not a collection-scope
// constant. Cedar JSON encodes `resource.tags` as
// {".": {"left": {"Var": "resource"}, "attr": "tags"}}.
func walkReadsPerObjectResourceAttr(n any) bool {
	switch v := n.(type) {
	case map[string]any:
		for _, op := range [...]string{".", "has"} {
			acc, ok := v[op].(map[string]any)
			if !ok {
				continue
			}
			if isResourceVar(acc["left"]) {
				if attr, ok := acc["attr"].(string); ok && !constantResourceAttrs[attr] {
					return true
				}
			}
		}
		for _, sub := range v {
			if walkReadsPerObjectResourceAttr(sub) {
				return true
			}
		}
	case []any:
		for _, sub := range v {
			if walkReadsPerObjectResourceAttr(sub) {
				return true
			}
		}
	}
	return false
}

func isResourceVar(n any) bool {
	m, ok := n.(map[string]any)
	if !ok {
		return false
	}
	name, ok := m["Var"].(string)
	return ok && name == "resource"
}

// builtinPolicy is concatenated with every fetched tenant/bucket/collection
// policy before compile. It carries the platform-admin escape hatch:
// any principal whose `roles` set contains "platform.admin" gets ALLOW
// on every action and resource. Without this, cross-tenant RPCs whose
// resource has TenantID=uuid.Nil (e.g. TenantService.ListTenants) load
// an empty policy from the store and Cedar's deny-by-default kicks in,
// surfacing as `[permission_denied] denied by policy` even for the
// bootstrap admin who's supposed to be able to do everything.
//
// Tenant-scoped policies in the store can still `forbid` specific
// actions; Cedar's first-forbid wins so an explicit ban beats this.
const builtinPolicy = `// Built-in: platform.admin gets unconditional ALLOW. Edit at your own
// risk — removing this strands a fresh cluster's bootstrap admin.
permit (
  principal,
  action,
  resource
)
when {
  principal has roles && principal.roles.contains("platform.admin")
};

// Built-in: any authenticated principal may consent to an OAuth client
// (AuthorizeOAuth) granting access to their own account — standard OAuth
// self-service. A tenant policy can still forbid it for specific principals
// or clients/scopes (first-forbid wins), e.g.
//   forbid(principal, action == Action::"AuthorizeOAuth", resource)
//   when { context.oauth_client_id == "some-client" };
permit (
  principal,
  action == Action::"AuthorizeOAuth",
  resource
);

// Built-in: any member may read their OWN tenant's record — the UI resolves
// the display name / slug for every signed-in user, so this is self-service
// like the OAuth consent above, not an admin grant. Matters especially for
// tenants with an EMPTY stored policy (the bootstrap tenant), which
// otherwise deny everything to non-platform-admins. Cross-tenant reads are
// handler-gated to platform.admin before Cedar runs, and a tenant policy
// can still forbid this (first-forbid wins).
permit (
  principal,
  action == Action::"ReadTenant",
  resource
)
when {
  principal has tenant_id &&
  resource has tenant_id &&
  principal.tenant_id == resource.tenant_id
};

// Built-in: self-service storage provisioning. A member may ensure its OWN
// tenant's storage (bucket + object-keys) via EnsureTenantStorage using a
// data-plane PAT — self-service like ReadTenant / AuthorizeOAuth above, gated
// on tenant_id equality (the handler pins the resource tenant to the caller's).
// Placing it here (not the per-tenant default template) makes it apply to ALL
// tenants — including existing ones whose stored policy was frozen at creation —
// without a per-tenant re-seed. A tenant policy can still forbid it for specific
// principals (first-forbid wins).
permit (
  principal,
  action == Action::"EnsureTenantStorage",
  resource
)
when {
  principal has tenant_id &&
  resource has tenant_id &&
  principal.tenant_id == resource.tenant_id
};

// Built-in: share links (ADR-0053). A member of a tenant may create, list and
// revoke links to its own tenant's objects; a capability may only when the
// request admitted share, which the handler asserts with
// auth.AssertCapabilityShare after the object's get. Built-in so it reaches
// tenants whose stored policy predates share links. A tenant forbids what it
// will not allow — every link of a collection, or one longer than a day
// (context.ttl_seconds) — and first-forbid wins.
permit (
  principal,
  action in [
    Action::"CreateShareLink",
    Action::"ListShareLinks",
    Action::"RevokeShareLink"
  ],
  resource
)
when {
  principal has tenant_id &&
  resource has tenant_id &&
  principal.tenant_id == resource.tenant_id &&
  (!(principal has kind) ||
   principal.kind != "capability" ||
   context.capability_op == "share")
};

// Built-in: a user may read and change its OWN settings — self-service like
// ReadTenant above. The resource is the target User; it is the caller when its
// user_id is the principal's subject, which an IAM token carries as the user's
// UUID (ADR-0017) — not the login name, which is resource.subject. The tenant
// comparison keeps the grant inside the caller's own tenant regardless.
//
// Not "principal == resource": the principal's UID is its subject and the
// resource's is tenant/user-id, so the two never match. The default tenant
// policy said exactly that and so admitted nobody to their own settings.
// Built-in rather than per-tenant so the fix reaches tenants whose stored
// policy was frozen at creation. A tenant policy can still forbid it.
permit (
  principal,
  action in [Action::"ReadUserSettings", Action::"ManageUserSettings"],
  resource
)
when {
  resource has user_id &&
  principal.subject == resource.user_id &&
  resource has tenant_id &&
  principal.tenant_id == resource.tenant_id
};

// Built-in: a user may list and end the OAuth grants it gave clients, and
// list the capabilities acting on its behalf under them; a tenant admin those
// of its tenant's users — self-service like the settings above, and built-in
// so the actions reach tenants whose stored policy was frozen before they
// existed. A tenant policy can still forbid them.
permit (
  principal,
  action in [Action::"ReadOAuthGrants", Action::"RevokeOAuthGrant", Action::"ReadUserCapabilities"],
  resource
)
when {
  resource has tenant_id &&
  principal.tenant_id == resource.tenant_id &&
  ((resource has user_id && principal.subject == resource.user_id) ||
   (principal has roles && principal.roles.contains("tenant.admin")))
};

// Built-in: a tenant admin may read its OWN tenant's budget — the ceiling,
// what has been spent and reserved against it, and the holds that make up the
// reservation. Built-in so it reaches tenants whose stored policy was frozen
// before the action existed. Setting a budget (ManageTenantBudget) has no
// permit here: the ceiling is the platform's to set, and the handler also
// requires platform.admin for it. A tenant policy can still forbid the read.
permit (
  principal,
  action == Action::"ReadTenantBudget",
  resource
)
when {
  principal has roles &&
  principal.roles.contains("tenant.admin") &&
  principal has tenant_id &&
  resource has tenant_id &&
  principal.tenant_id == resource.tenant_id
};

// Built-in: a MACHINE principal may delete and restore objects in its OWN
// tenant.
//
// The per-tenant default policy gates the delete family on "collection:admin" or
// "platform.admin", which is right for people — deletion is destructive and a
// tenant member should not do it casually — and wrong for the service that owns
// the object lifecycle. A consumer records an object, later removes the record,
// and must be able to remove the object with it; a garbage collector must be
// able to reap what nothing references. Neither can hold a role: an API token's
// principal carries none, and a capability carries none BY DESIGN (ADR-0010).
//
// Before this, the consequence was silent. A consumer's avatar replacement deleted
// the previous object best-effort and swallowed the denial into a warning, so
// every replacement orphaned a file; the sweeper written to reap those orphans
// ran in dry-run and had never attempted a delete. Nothing failed loudly enough
// to be found until somebody went looking.
//
// The grant is bounded three ways: the principal must be a machine credential
// (minted deliberately — a platform admin issues an API token, a
// capability-issuer issues a capability), the object must be in that
// principal's OWN tenant, and a capability is additionally confined by its own
// caveats, which the interceptor checks before Cedar ever runs. Deletion here is
// also the soft kind: the row is marked, RestoreObject brings it back, and
// physical removal is a separate lifecycle path.
//
// Built-in rather than per-tenant so it reaches tenants whose stored policy was
// frozen at creation — the same reason EnsureTenantStorage lives here. A tenant
// that wants machines held to the role can still "forbid" it; first-forbid wins.
permit (
  principal,
  action in [Action::"DeleteObject", Action::"RestoreObject"],
  resource
)
when {
  principal has kind &&
  (principal.kind == "api_key" ||
   principal.kind == "service_account" ||
   principal.kind == "capability") &&
  principal has tenant_id &&
  resource has tenant_id &&
  principal.tenant_id == resource.tenant_id
};

// Built-in: a capability does what its caveats allowed, in its own tenant
// (ADR-0038). A capability carries no role by design (ADR-0010), so without
// this a tenant with no stored policy denied every read and upload a
// capability was issued for, and the refusal said only "denied by policy".
//
// context.capability_op is the operation auth.AssertCapabilityOp (or, for
// share, auth.AssertCapabilityShare) checked against the caveats in this
// request — its prefix, resource URIs, request
// and budget ceilings, taint — before the handler asked Cedar; it is "" for
// any request that presented no capability or whose handler asserted nothing.
// Each permit binds an operation to the data-plane actions that operation
// names, so a "get" admitted on one object cannot authorize a PresignPut.
// "object:tag" is the batch tag change's: BatchUpdateTags asserts it on every
// object and then asks for UpdateObject. "delete" needs no line here: the
// machine delete permit above grants it. "object:presign" is only asserted
// beside "get" or "put", and the request authorizes under the one asserted
// last. "share" is asserted by auth.AssertCapabilityShare and grants
// DelegateCapability, which Delegate asks with the presented capability as
// the principal and its own tenant as the resource. "manage" gets none on
// purpose — taint, Object Lock and operation cancellation stay with a tenant
// policy that names them. CapabilityOperationGrants is this, as the API serves
// it.
//
// A tenant that wants capabilities held to its own rules can still "forbid";
// first-forbid wins.
permit (
  principal,
  action in [Action::"GetObject", Action::"PresignGet"],
  resource
)
when {
  principal has kind &&
  principal.kind == "capability" &&
  (context.capability_op == "get" || context.capability_op == "list") &&
  principal has tenant_id &&
  resource has tenant_id &&
  principal.tenant_id == resource.tenant_id
};

permit (
  principal,
  action == Action::"UpdateObject",
  resource
)
when {
  principal has kind &&
  principal.kind == "capability" &&
  context.capability_op == "object:tag" &&
  principal has tenant_id &&
  resource has tenant_id &&
  principal.tenant_id == resource.tenant_id
};

permit (
  principal,
  action in [
    Action::"PutObject",
    Action::"PresignPut",
    Action::"UpdateObject",
    Action::"CopyObject"
  ],
  resource
)
when {
  principal has kind &&
  principal.kind == "capability" &&
  context.capability_op == "put" &&
  principal has tenant_id &&
  resource has tenant_id &&
  principal.tenant_id == resource.tenant_id
};

permit (
  principal,
  action == Action::"DelegateCapability",
  resource
)
when {
  principal has kind &&
  principal.kind == "capability" &&
  context.capability_op == "share" &&
  principal has tenant_id &&
  resource has tenant_id &&
  principal.tenant_id == resource.tenant_id
};

// Built-in: tenant provisioning. A principal holding
// "platform.tenant-provisioner" may bring ANY tenant's storage into
// existence — the tenant row, its bucket, its object keys, and its inherited
// policy — and nothing else.
//
// Cross-tenant on purpose: the whole point is a consumer that creates an
// account and needs the matching tenant to exist without a human running a
// command. Before this, the only credential that could do it was
// platform.admin, which the built-in above grants EVERYTHING — including
// deleting any tenant and reading any object. This is the narrow slice of that
// authority which provisioning actually needs.
//
// The action list is exhaustive by intent, and the omissions are the point:
// no DeleteObject/GetObject/PutObject (no data-plane reach at all), no
// ManageBackend (it may bind to an existing backend, not create or rotate
// one), no IAM or token actions (it cannot mint a credential), and nothing
// that removes a tenant — DeleteTenant/PurgeTenant/RestoreTenant all route
// through ManageTenant, so the handler-side gates
// keep those on platform.admin and this permit alone cannot reach them.
//
// ManageCollection covers both reading and creating a collection: the
// collection handler authorises Get with the same action as Create.
// ManageBucket also lets it grant a bucket to a tenant it provisions
// (ADR-0032); revoking a grant stays with the bucket-admin roles.
// ConfigurePublicRead lets it provision a tenant's public bucket and
// collections (ADR-0027) — publishing is a provisioning decision, made when
// the tenant's storage is laid out, never a data-plane one.
// A tenant policy can still forbid it (first-forbid wins).
permit (
  principal,
  action in [
    Action::"ManageTenant",
    Action::"ReadTenant",
    Action::"ManageBucket",
    Action::"ReadBucket",
    Action::"ManageCollection",
    Action::"BindCollectionToBucket",
    Action::"ConfigurePublicRead"
  ],
  resource
)
when {
  principal has roles && principal.roles.contains("platform.tenant-provisioner")
};

// Built-in: capability issuing. A principal holding
// "platform.capability-issuer" may issue a capability, revoke one, and read
// capabilities and their usage — and nothing else.
//
// It exists for a consumer serving many tenants: it mints a short-lived,
// tenant-scoped capability per tenant instead of holding a long-lived
// credential per tenant or platform.admin. Until this permit the role was
// named in the handlers and the roles list but granted nothing here, so every
// CapabilityService call it made was denied before the handler's cross-tenant
// check ran, and only platform.admin could issue.
//
// Cedar sees the CALLER's own tenant as the resource. Reaching another
// tenant's capabilities is decided by the handler (capabilityh.spansTenants),
// which admits this role; this permit only says the role may perform the
// action at all.
//
// The action list is exhaustive by intent, and the omissions are the point:
// no DelegateCapability (Delegate asks it as the presented capability, never
// as the role; a consumer narrows by issuing a narrower capability), no
// API-token action (it cannot mint, revoke or read a long-lived credential),
// no tenant, bucket, collection or IAM action, and no data-plane reach.
// A tenant policy can still forbid it (first-forbid wins).
permit (
  principal,
  action in [
    Action::"IssueCapability",
    Action::"RevokeCapability",
    Action::"ReadCapability"
  ],
  resource
)
when {
  principal has roles && principal.roles.contains("platform.capability-issuer")
};

// Built-in: OPT-IN resource-scope enforcement. A principal that carries a
// NON-EMPTY scopes set (and not the "*" wildcard) is confined to resources
// whose admitting scope-strings intersect its scopes. Principals with an EMPTY
// scopes set — JWT users, roles-only callers, and unscoped API tokens — are
// COMPLETELY UNAFFECTED: the "when" guard is false for them, so this forbid
// never applies. Wildcard-scoped principals ("*", reserved for platform
// admins) are exempt for the same reason.
//
// resource.scope_keys is precomputed in Go (buildEntities → resourceScopeKeys)
// as the Set<String> of every scope that admits the resource
// (tenant:/backend:/bucket:/collection:<bucket>/<collection>). Matching is a
// pure set-intersection here: the wire format is produced ONCE, in Go, and is
// never re-derived in Cedar. That is deliberate — Cedar has no string
// concatenation, so a policy that tried to rebuild "collection:"+bucket+"/"+key
// would be a type error (skipped policy → fail-open). Keeping the format in Go
// makes the Go side and this policy structurally incapable of disagreeing.
//
// forbid beats permit in Cedar, so this is a hard ceiling: a scoped principal
// is denied on any out-of-scope resource even when a tenant permit would allow
// it. Empty/wildcard principals keep exactly today's behavior.
forbid (
  principal,
  action,
  resource
)
when {
  principal has scopes &&
  !principal.scopes.isEmpty() &&
  !principal.scopes.contains("*")
}
unless {
  resource has scope_keys &&
  principal.scopes.containsAny(resource.scope_keys)
};
`

// compile parses the policy text into a cedar.PolicySet, prepending the
// built-in platform-admin permit. Empty input still produces a non-empty
// set because of the builtin, which is the whole point.
func compile(text string) (*cedar.PolicySet, error) {
	return cedar.NewPolicySetFromBytes("", []byte(CompiledText(text)))
}

// tenantPolicyMarker opens the tenant-authored text in the compiled set.
const tenantPolicyMarker = "// --- tenant policy follows ---"

// CompiledText is the exact text the authorizer compiles for the
// tenant-authored text EvaluatedLayers joins: the built-in layer, then it.
func CompiledText(text string) string {
	if text == "" {
		return builtinPolicy
	}
	return builtinPolicy + "\n" + tenantPolicyMarker + "\n" + text
}

// BuiltinPolicy is the layer every compiled set starts with (builtinPolicy).
func BuiltinPolicy() string { return builtinPolicy }

// EvaluatedLayer is one tenant-authored layer as the authorizer evaluates it.
type EvaluatedLayer struct {
	// Name is the layer: LayerTenant, LayerBucket or LayerCollection.
	Name string
	// Stored is the text as written.
	Stored string
	// Evaluated is what is compiled in its place: Stored, or a freeze when
	// Stored does not parse (Frozen).
	Evaluated string
	Frozen    bool
}

// EvaluatedLayers returns the tenant, bucket and collection layers of l as
// the authorizer evaluates them, and the text it joins them into (which
// CompiledText completes). Empty bucket and collection layers are left out;
// the tenant layer is always first, even empty.
//
// A layer that does not parse is replaced by a freeze over the scope it
// governs (see freezeExcept for why that is safe and how it is repaired).
func EvaluatedLayers(l Layers) ([]EvaluatedLayer, string) {
	layers := []EvaluatedLayer{evaluatedLayer(LayerTenant, l.Tenant, ActionManageTenant)}
	// The bucket's repair, SetBucketPolicy, is checked against the Bucket with
	// no collection in scope, so it never loads this layer: the freeze can
	// name ConfigureBucketPolicy and still cannot block it.
	if l.Bucket != "" {
		layers = append(layers, evaluatedLayer(LayerBucket, l.Bucket, ActionConfigureBucketPolicy))
	}
	if l.Collection != "" {
		layers = append(layers, evaluatedLayer(LayerCollection, l.Collection, ActionManageCollection))
	}
	text := layers[0].Evaluated
	for _, layer := range layers[1:] {
		if text != "" {
			text += "\n"
		}
		text += layerMarkers[layer.Name] + "\n" + layer.Evaluated
	}
	return layers, text
}

func evaluatedLayer(name, stored string, repair Action) EvaluatedLayer {
	out := EvaluatedLayer{Name: name, Stored: stored, Evaluated: stored}
	if stored != "" && layerParses(stored) != nil {
		out.Evaluated, out.Frozen = freezeExcept(repair), true
	}
	return out
}

// ErrPolicyUnparseable marks a STORED Cedar policy the engine cannot compile.
//
// Distinct from a validation failure on the way in, which the write path now
// rejects outright: this is text already in the database, so every operation
// on the entity — including the delete that would remove it — fails until a
// human replaces it. Registered to FailedPrecondition so the answer names a
// state the caller can fix rather than an outage they cannot.
var ErrPolicyUnparseable = errors.New("stored policy does not compile")

// degradeUnparseableLayers joins the built-in layer with the tenant-authored
// ones, replacing any layer that does not parse with a freeze over the scope
// it governs.
//
// The freeze is a Cedar rule, not a code path that skips authorization: there
// is no bypass to get wrong. `forbid` beats every `permit` in Cedar, so the
// scope stops answering yes to anything — EXCEPT the management action for
// that same layer, which is carved out so the layer can be replaced.
//
// Who may take that carved-out action is deliberately NOT stated here. It is
// decided by the layers that still compile, which is the recovery hierarchy
// the layering already implies:
//
//	collection layer broken → the tenant layer decides who repairs it
//	tenant layer broken     → the built-in decides (platform.admin)
//	built-in broken         → a build-time bug; TestBuiltinPolicyCompiles
//
// So the authority to repair is exactly the authority to write that layer
// normally. Repair IS a write to the layer; what changed is the state of the
// data, not the principal, and making authority depend on the corruption would
// be incoherent.
//
// Granularity note: the carve-out is the management action, which also covers
// delete. A finer "replace the policy only" action would need its own entry in
// the action vocabulary. Carving out management grants nothing new — whoever
// holds it could delete the entity while the policy was valid — and it beats
// the alternative, which was an entity nobody could ever remove.
func (e *Engine) degradeUnparseableLayers(l Layers, _ uuid.UUID, _ string) (string, []string) {
	layers, text := EvaluatedLayers(l)
	var degraded []string
	for _, layer := range layers {
		if layer.Frozen {
			degraded = append(degraded, layer.Name)
		}
	}
	return text, degraded
}

// Layer names, as compiledPolicy.degraded, the warning log and
// EvaluatedLayer report them.
const (
	LayerTenant     = "tenant"
	LayerBucket     = "bucket"
	LayerCollection = "collection"
)

// Comment lines that open each layer in the joined policy text, so a reader
// of a compiled set can tell where one layer's rules start.
const (
	bucketLayerMarker     = "// --- bucket-scoped ---"
	collectionLayerMarker = "// --- collection-scoped ---"
)

var layerMarkers = map[string]string{
	LayerBucket:     bucketLayerMarker,
	LayerCollection: collectionLayerMarker,
}

// layerParses reports whether one tenant-authored layer compiles on its own.
// Cedar statements are self-contained, so a layer that parses alone parses in
// the join — which is what lets a broken layer be identified rather than
// merely suspected.
func layerParses(text string) error {
	_, err := cedar.NewPolicySetFromBytes("", []byte(text))
	return err
}

// freezeExcept renders the replacement for a layer that will not parse.
func freezeExcept(action Action) string {
	return "// --- layer did not parse; frozen except its own repair ---\n" +
		"forbid(principal, action, resource)\n" +
		"unless { action == Action::\"" + action.String() + "\" };\n"
}

// Validate parses the policy text and returns the parser error (or nil).
// Exposed for pre-save UI validation; does not persist or compile into cache.
//
// The error is the client's to read: the text is parsed on its own first, so
// a position is in the operator's text rather than in the compiled set the
// built-in layer leads, and the parser's echo of the token it could not read
// is escaped where it does not print.
func Validate(text string) error {
	if _, err := cedar.NewPolicySetFromBytes("", []byte(text)); err != nil {
		return errors.New(clienttext.Printable(err.Error()))
	}
	if _, err := compile(text); err != nil {
		return errors.New(clienttext.Printable(err.Error()))
	}
	return nil
}

func userUID(p *Principal) cedartypes.EntityUID {
	return cedartypes.NewEntityUID(entityTypeUser, cedartypes.String(p.Subject))
}

// tenantUID encodes the Tenant entity UID. Slug wins when set so that Cedar
// policies (and the resource_name format `tenants/{slug}`) read with
// human-friendly identifiers; UUID is the fallback for legacy callers and
// for tenants that have not yet been migrated to a slug.
func tenantUID(tenantID uuid.UUID, slug string) cedartypes.EntityUID {
	if slug != "" {
		return cedartypes.NewEntityUID(entityTypeTenant, cedartypes.String(slug))
	}
	return cedartypes.NewEntityUID(entityTypeTenant, cedartypes.String(tenantID.String()))
}

func collectionUID(tenantID uuid.UUID, collection string) cedartypes.EntityUID {
	// Namespace by tenant to keep collection IDs unique across tenants.
	return cedartypes.NewEntityUID(entityTypeCollection, cedartypes.String(tenantID.String()+"/"+collection))
}

// Canonical A-shape Collection name segments (ADR-0014). Inlined here rather
// than importing internal/api/admin/v1/collectionh (that package imports cedar —
// importing it back would cycle).
const (
	cedarCanonBackendPrefix = "storageBackends/"
	cedarCanonBucketSep     = "/buckets/"
	cedarCanonTenantSep     = "/tenants/"
	cedarCanonCollectionSep = "/collections/"
)

// collectionUIDFor returns the Collection entity UID for the resource. When the
// canonical-EUID flag is on AND (backend, bucket) are in scope, it emits the
// canonical A-shape name; otherwise the legacy `{tenant_uuid}/{collection}`
// form. Both keep identical entity attributes/parents, so attribute/parent
// policies are unaffected — only a hardcoded `resource == Collection::"literal"`
// would see the difference (Paladin ships none; see cedar-authoring.md §4).
func (e *Engine) collectionUIDFor(r *Resource) cedartypes.EntityUID {
	if e.canonicalCollectionEUID && r.BackendID != "" && r.BucketName != "" {
		name := cedarCanonBackendPrefix + r.BackendID +
			cedarCanonBucketSep + r.BucketName +
			cedarCanonTenantSep + r.TenantID.String() +
			cedarCanonCollectionSep + r.Collection
		return cedartypes.NewEntityUID(entityTypeCollection, cedartypes.String(name))
	}
	return collectionUID(r.TenantID, r.Collection)
}

func physicalBucketUID(backendID, bucketName string) cedartypes.EntityUID {
	return cedartypes.NewEntityUID(entityTypeBucket, cedartypes.String(backendID+"/"+bucketName))
}

func storageBackendUID(backendID string) cedartypes.EntityUID {
	return cedartypes.NewEntityUID(entityTypeStorageBackend, cedartypes.String(backendID))
}

// resourceUID picks the most-specific entity type populated on the resource:
//   - Object         when Key/ObjectID set
//   - Collection      when Collection set (without Object)
//   - Bucket         when BackendID+BucketName set (without Collection)
//   - StorageBackend when only BackendID set
//   - User           when TargetUserID or TargetSubject set
//   - Tenant         when only TenantID set (admin tenant ops)
func (e *Engine) resourceUID(r *Resource, authSlug string) cedartypes.EntityUID {
	if r.Key != "" || r.ObjectID != uuid.Nil() {
		id := r.ObjectID.String()
		if r.ObjectID == uuid.Nil() {
			id = r.Collection + "/" + r.Key
		}
		return cedartypes.NewEntityUID(entityTypeObject, cedartypes.String(id))
	}
	if r.Collection != "" {
		return e.collectionUIDFor(r)
	}
	if r.BackendID != "" && r.BucketName != "" {
		return physicalBucketUID(r.BackendID, r.BucketName)
	}
	if r.BackendID != "" {
		return storageBackendUID(r.BackendID)
	}
	if r.TargetUserID != uuid.Nil() || r.TargetSubject != "" {
		return targetUserUID(r.TenantID, r.TargetUserID, r.TargetSubject)
	}
	// Tenant-as-resource: key on the DB-authoritative slug so this UID matches
	// the Tenant entity buildEntities emits (ADR-0016).
	return tenantUID(r.TenantID, authSlug)
}

// targetUserUID encodes a user-as-resource UID. The principal-User entity
// is keyed by Subject (set in userUID); this resource-User entity is keyed
// by tenant + UUID so policies can write `principal != resource` cleanly.
func targetUserUID(tenantID, userID uuid.UUID, subject string) cedartypes.EntityUID {
	id := tenantID.String() + "/"
	if userID != uuid.Nil() {
		id += userID.String()
	} else {
		id += subject
	}
	return cedartypes.NewEntityUID(entityTypeUser, cedartypes.String(id))
}

func actionUID(name string) cedartypes.EntityUID {
	return cedartypes.NewEntityUID(entityTypeAction, cedartypes.String(name))
}

// resourceScopeKeys returns every scope wire-string that ADMITS resource r,
// derived from whichever identifying fields are populated. This is the single
// Go-side source of truth for the scope wire format, and it MUST stay
// byte-for-byte identical to auth.Scope.String() / auth.MatchScope
// (internal/auth/scope.go):
//
//	tenant:<tenant_uuid>
//	backend:<backend_id>
//	bucket:<bucket_name>
//	collection:<bucket_name>/<collection>   (requires BOTH bucket and collection)
//
// The scope-enforcement built-in policy matches principal.scopes against the
// Set<String> this produces (exposed as resource.scope_keys) via containsAny,
// so the wire format is asserted in exactly one place. collection deliberately
// requires the physical bucket to be known — mirroring MatchScope — so a
// resource whose bucket is not resolved at authz time simply won't carry an
// collection/bucket key and a principal scoped by those is denied (fail-closed).
func resourceScopeKeys(r *Resource) []string {
	keys := make([]string, 0, 4)
	if r.TenantID != uuid.Nil() {
		keys = append(keys, "tenant:"+r.TenantID.String())
	}
	if r.BackendID != "" {
		keys = append(keys, "backend:"+r.BackendID)
	}
	if r.BucketName != "" {
		keys = append(keys, "bucket:"+r.BucketName)
	}
	if r.Collection != "" && r.BucketName != "" {
		keys = append(keys, "collection:"+r.BucketName+"/"+r.Collection)
	}
	return keys
}

// scopeKeysValue builds the Cedar Set<String> value emitted as
// resource.scope_keys on every resource-side entity.
func scopeKeysValue(r *Resource) cedartypes.Value {
	ks := resourceScopeKeys(r)
	vals := make([]cedartypes.Value, 0, len(ks))
	for _, k := range ks {
		vals = append(vals, cedartypes.String(k))
	}
	return cedartypes.NewSet(vals...)
}

// buildEntities assembles the transient entity graph passed to Authorize.
// Paladin treats all attribute data as request-scoped — nothing is stored as
// long-lived entities in cedar-go.
//
// Entities are emitted only when the corresponding resource fields are
// populated, so admin-plane requests against a StorageBackend don't bring
// along an unrelated Tenant entity that the policy never references.
// authSlug is the DB-authoritative slug of the resource's tenant (from the
// policy fetch). It — not r.TenantSlug — keys the resource Tenant entity, and
// the User's membership anchors on the resource tenant only when the principal
// provably belongs to it (trusted-UUID equality). See ADR-0016.
func (e *Engine) buildEntities(p *Principal, r *Resource, authSlug string) cedartypes.EntityMap {
	uUID := userUID(p)
	rolesSet := make([]cedartypes.Value, 0, len(p.Roles))
	for _, role := range p.Roles {
		rolesSet = append(rolesSet, cedartypes.String(role))
	}
	scopesSet := make([]cedartypes.Value, 0, len(p.Scopes))
	for _, sc := range p.Scopes {
		scopesSet = append(scopesSet, cedartypes.String(sc))
	}

	// scopeKeys is the set of scope-strings that admit THIS resource, computed
	// once in Go and stamped as `scope_keys` on every resource-side entity below
	// (never on the principal-User). The scope-enforcement built-in matches
	// principal.scopes against it.
	scopeKeys := scopeKeysValue(r)

	m := cedartypes.EntityMap{}

	// Tenant (resource scope) — keyed on the DB-AUTHORITATIVE slug (authSlug),
	// not the request/JWT slug, so the entity graph reflects the tenant's real
	// identity. The Collection/Object hierarchy parents under this entity.
	var tUID cedartypes.EntityUID
	if r.TenantID != uuid.Nil() || r.TenantSlug != "" {
		tUID = tenantUID(r.TenantID, authSlug)
		m[tUID] = cedartypes.Entity{
			UID: tUID,
			Attributes: cedartypes.NewRecord(cedartypes.RecordMap{
				"tenant_id":    cedartypes.String(r.TenantID.String()),
				"slug":         cedartypes.String(authSlug),
				"display_name": cedartypes.String(""),
				"labels":       cedartypes.NewSet(),
				"scope_keys":   scopeKeys,
			}),
		}
	}

	// User membership — anchored on the PRINCIPAL's tenant, gated by
	// trusted-UUID equality (ADR-0016). The principal is placed under the
	// resource's Tenant entity ONLY when p.TenantID == r.TenantID (both trusted
	// UUIDs), so `principal in Tenant::"<slug>"` means "this caller really
	// belongs to this tenant" — making Cedar an independent second isolation
	// layer, not a rubber stamp for whatever tenant the resource is in. When
	// the tenants differ (a cross-tenant admin, or a call that slipped past
	// assertJWTTenant), the User is anchored under the principal's own
	// UUID-keyed Tenant, which cannot match a slug-keyed member permit → deny
	// (role permits like platform.admin are unaffected — they don't key on
	// membership).
	userParents := cedartypes.EntityUIDSet{}
	if p.TenantID != uuid.Nil() || p.TenantSlug != "" {
		var pTUID cedartypes.EntityUID
		if r.TenantID != uuid.Nil() && p.TenantID == r.TenantID {
			pTUID = tUID // same tenant → the DB-authoritative resource Tenant entity
		} else {
			// Different (or no) resource tenant → anchor under the principal's
			// own UUID-keyed Tenant. Never the JWT slug (attacker-controlled).
			pTUID = tenantUID(p.TenantID, "")
			if _, ok := m[pTUID]; !ok {
				m[pTUID] = cedartypes.Entity{
					UID: pTUID,
					Attributes: cedartypes.NewRecord(cedartypes.RecordMap{
						"tenant_id":    cedartypes.String(p.TenantID.String()),
						"slug":         cedartypes.String(""),
						"display_name": cedartypes.String(""),
						"labels":       cedartypes.NewSet(),
					}),
				}
			}
		}
		userParents = cedartypes.NewEntityUIDSet(pTUID)
	}
	m[uUID] = cedartypes.Entity{
		UID:     uUID,
		Parents: userParents,
		Attributes: cedartypes.NewRecord(cedartypes.RecordMap{
			"subject":     cedartypes.String(p.Subject),
			"tenant_id":   cedartypes.String(p.TenantID.String()),
			"tenant_slug": cedartypes.String(p.TenantSlug),
			// Always present, empty when unknown: a policy that reads
			// `principal.kind` must not hit an evaluation error (Cedar fails
			// closed on those, denying a legitimate call for the wrong reason).
			"kind":   cedartypes.String(p.Kind),
			"roles":  cedartypes.NewSet(rolesSet...),
			"scopes": cedartypes.NewSet(scopesSet...),
			// Resource-side attribute, zero-valued here: the schema declares
			// one User shape for both families.
			"user_id": cedartypes.String(""),
		}),
	}

	// StorageBackend — admin-plane only.
	var sbUID cedartypes.EntityUID
	if r.BackendID != "" {
		sbUID = storageBackendUID(r.BackendID)
		m[sbUID] = cedartypes.Entity{
			UID: sbUID,
			Attributes: cedartypes.NewRecord(cedartypes.RecordMap{
				"backend_id": cedartypes.String(r.BackendID),
				"scope_keys": scopeKeys,
			}),
		}
	}

	// Bucket (physical) — child of StorageBackend.
	var bUID cedartypes.EntityUID
	if r.BackendID != "" && r.BucketName != "" {
		bUID = physicalBucketUID(r.BackendID, r.BucketName)
		bucketParents := cedartypes.NewEntityUIDSet(sbUID)
		bucketEntity := cedartypes.Entity{
			UID:     bUID,
			Parents: bucketParents,
			Attributes: cedartypes.NewRecord(cedartypes.RecordMap{
				"bucket_name":     cedartypes.String(r.BucketName),
				"backend_id":      cedartypes.String(r.BackendID),
				"owner_tenant_id": cedartypes.String(r.OwnerTenantID.String()),
				"labels":          cedartypes.NewSet(),
				"scope_keys":      scopeKeys,
			}),
		}
		m[bUID] = bucketEntity
	}

	// Collection — child of Tenant (and Bucket when bucket is in scope).
	var okUID cedartypes.EntityUID
	if r.Collection != "" && r.TenantID != uuid.Nil() {
		okUID = e.collectionUIDFor(r)
		parents := cedartypes.NewEntityUIDSet(tUID)
		if r.BackendID != "" && r.BucketName != "" {
			parents = cedartypes.NewEntityUIDSet(tUID, bUID)
		}
		m[okUID] = cedartypes.Entity{
			UID:     okUID,
			Parents: parents,
			Attributes: cedartypes.NewRecord(cedartypes.RecordMap{
				"collection":  cedartypes.String(r.Collection),
				"tenant_id":   cedartypes.String(r.TenantID.String()),
				"bucket_name": cedartypes.String(r.BucketName),
				"backend_id":  cedartypes.String(r.BackendID),
				"scope_keys":  scopeKeys,
			}),
		}
	}

	// Object — child of Collection.
	if r.Key != "" || r.ObjectID != uuid.Nil() {
		oUID := e.resourceUID(r, authSlug)
		// tags: Set<String> of KEYS (membership tests, back-compat).
		// tag_values: Record<String,String> of key→value, so policies can test
		// a value, e.g. `resource.tag_values has "classified" &&
		// resource.tag_values["classified"] == "true"`. Both are populated from
		// the same map; keeping `tags` avoids breaking existing key-membership
		// policies.
		tagsSet := make([]cedartypes.Value, 0, len(r.Tags))
		tagValues := make(cedartypes.RecordMap, len(r.Tags))
		for k, v := range r.Tags {
			tagsSet = append(tagsSet, cedartypes.String(k))
			tagValues[cedartypes.String(k)] = cedartypes.String(v)
		}
		var parents cedartypes.EntityUIDSet
		if okUID != (cedartypes.EntityUID{}) {
			parents = cedartypes.NewEntityUIDSet(okUID)
		}
		m[oUID] = cedartypes.Entity{
			UID:     oUID,
			Parents: parents,
			Attributes: cedartypes.NewRecord(cedartypes.RecordMap{
				"key":          cedartypes.String(r.Key),
				"state":        cedartypes.String(r.State),
				"size_bytes":   cedartypes.Long(r.SizeBytes),
				"content_type": cedartypes.String(r.ContentType),
				"tenant_id":    cedartypes.String(r.TenantID.String()),
				"collection":   cedartypes.String(r.Collection),
				"bucket_name":  cedartypes.String(r.BucketName),
				"backend_id":   cedartypes.String(r.BackendID),
				"tags":         cedartypes.NewSet(tagsSet...),
				"tag_values":   cedartypes.NewRecord(tagValues),
				"scope_keys":   scopeKeys,
			}),
		}
	}

	// User-as-resource — distinct UID family from the principal-User. Policies
	// can write rules about managing other users; principal != resource
	// because Subjects and (tenant_id/user_id) keys never collide.
	if r.TargetUserID != uuid.Nil() || r.TargetSubject != "" {
		uResUID := targetUserUID(r.TenantID, r.TargetUserID, r.TargetSubject)
		var parents cedartypes.EntityUIDSet
		if r.TenantID != uuid.Nil() {
			parents = cedartypes.NewEntityUIDSet(tUID)
		}
		m[uResUID] = cedartypes.Entity{
			UID:     uResUID,
			Parents: parents,
			Attributes: cedartypes.NewRecord(cedartypes.RecordMap{
				"user_id":    cedartypes.String(r.TargetUserID.String()),
				"subject":    cedartypes.String(r.TargetSubject),
				"tenant_id":  cedartypes.String(r.TenantID.String()),
				"scope_keys": scopeKeys,
				// Principal-side attributes, zero-valued here: the schema
				// declares one User shape for both families, so a policy
				// reading resource.roles gets an empty set, not an error.
				"tenant_slug": cedartypes.String(""),
				"kind":        cedartypes.String(""),
				"roles":       cedartypes.NewSet(),
				"scopes":      cedartypes.NewSet(),
			}),
		}
	}

	return m
}

// capabilityOp is the operation the request's capability caveats admitted
// (capop), "" without one — read from the request, never from the caller's
// RequestContext, so a handler cannot claim an operation nobody checked.
func buildContext(rc RequestContext, capabilityOp string) cedartypes.Record {
	now := rc.Now
	if now.IsZero() {
		now = time.Now()
	}
	scopes := make([]cedartypes.Value, 0, len(rc.OAuthScopes))
	for _, s := range rc.OAuthScopes {
		scopes = append(scopes, cedartypes.String(s))
	}
	return cedartypes.NewRecord(cedartypes.RecordMap{
		"size_bytes":      cedartypes.Long(rc.SizeBytes),
		"content_type":    cedartypes.String(rc.ContentType),
		"now":             cedartypes.Long(now.Unix()),
		"ip":              cedartypes.String(rc.IP),
		"oauth_client_id": cedartypes.String(rc.OAuthClientID),
		"oauth_scopes":    cedartypes.NewSet(scopes...),
		"capability_op":   cedartypes.String(capabilityOp),
		"ttl_seconds":     cedartypes.Long(rc.ShareTTLSeconds),
		"max_downloads":   cedartypes.Long(rc.ShareMaxDownloads),
		"unlimited":       cedartypes.Boolean(rc.ShareUnlimited),
	})
}

// metrics reserves counters the production wire-up should export via OTEL.
type metrics struct {
	authzAllowed atomic.Uint64
	authzDenied  atomic.Uint64
	compileErrs  atomic.Uint64
	// evalErrs counts authorize calls where ≥1 policy failed to evaluate (and
	// was skipped) — the request was denied fail-closed. Non-zero means a
	// policy is broken and some requests are being denied for the wrong reason.
	evalErrs    atomic.Uint64
	cacheHits   atomic.Uint64
	cacheMisses atomic.Uint64
	// watchResyncs counts full-cache flushes triggered by a Store reconnect
	// (ResyncAll). Non-zero means the LISTEN link dropped at least once and
	// the cache was conservatively cleared.
	watchResyncs atomic.Uint64
}

// Stats returns a snapshot of the internal metrics.
func (e *Engine) Stats() (allowed, denied, compileErrs, hits, misses uint64) {
	return e.m.authzAllowed.Load(), e.m.authzDenied.Load(), e.m.compileErrs.Load(), e.m.cacheHits.Load(), e.m.cacheMisses.Load()
}

// WatchResyncs returns how many times the invalidation loop flushed the whole
// compiled cache in response to a Store reconnect. Exposed separately from
// Stats so a health probe can alarm on a flapping LISTEN link.
func (e *Engine) WatchResyncs() uint64 { return e.m.watchResyncs.Load() }

// EvalErrs returns how many authorize calls hit a policy-evaluation error and
// were denied fail-closed. Exposed separately from Stats so a health probe can
// alarm on a broken policy. Non-zero = a policy is faulting at eval time.
func (e *Engine) EvalErrs() uint64 { return e.m.evalErrs.Load() }
