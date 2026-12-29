package app

import (
	"context"
	"fmt"
	"net/http"

	"github.com/oleg-tkachuk/paladin/backend/internal/httppaths"
	"github.com/oleg-tkachuk/paladin/backend/internal/netguard"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/pgerr"

	"google.golang.org/protobuf/reflect/protoregistry"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/otelconnect"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/limes/meter"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/apitokenh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/billingh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/capabilityh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/celh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/mcpinspecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/oauthclienth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/systemh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/admin"
	"github.com/oleg-tkachuk/paladin/backend/internal/auditstream"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth/oauth"
	"github.com/oleg-tkachuk/paladin/backend/internal/health"
	"github.com/oleg-tkachuk/paladin/backend/internal/middleware"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/decisionlog"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/replay"
	"github.com/oleg-tkachuk/paladin/backend/internal/ratecount"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/wire"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1/paladinadminv1connect"
)

// AssembleAdminMux builds the admin Connect mux plus its *health.Handler.
// Pure mux assembly — no http.Server, no port binding. Both
// `serve admin` (TCP listener) and `serve mcp --embedded` (inline
// transport) consume this.
func AssembleAdminMux(ctx context.Context, deps *SharedDeps, meta BuildMeta) (*http.ServeMux, *health.Handler, error) {
	if err := requireTokenAuth(deps); err != nil {
		return nil, nil, err
	}
	cfg := deps.Cfg
	l := deps.Logger
	repos := deps.Repos
	storage := deps.Storage
	polEngine := deps.PolEngine

	// ─── Admin handlers ──────────────────────────────────────────────────
	tenantH := wire.ProvideTenantHandler(repos, polEngine, cfg)
	collectionH := wire.ProvideCollectionHandler(repos, polEngine, cfg)
	opH := wire.ProvideOperationHandler(repos, polEngine, cfg)
	opH.SetLogger(l.Named("operations"))
	policyH := wire.ProvidePolicyHandler(repos, polEngine, deps.PolStore)
	if cfg.Features.AuthzDecisionLog {
		policyH.SetReplayer(replay.NewRunner(polEngine, deps.PolStore, decisionlog.NewStore(deps.Pool), replay.Options{
			MaxInputs:     cfg.Limits.PolicyReplay.MaxInputs,
			MaxConcurrent: cfg.Limits.PolicyReplay.MaxConcurrent,
		}, l.Named("policy-replay")))
	}
	backendH := wire.ProvideBackendV2Handler(repos, polEngine, cfg)
	// TestBackend connectivity probe over the runtime-configured S3 clients.
	backendProber, err := BuildBackendProber(ctx, cfg.Storage, cfg.RuntimeSecrets.Namespace, l)
	if err != nil {
		return nil, nil, fmt.Errorf("build backend prober: %w", err)
	}
	backendH.SetProber(backendProber)
	bucketV2H := wire.ProvideBucketV2Handler(repos, storage, polEngine, cfg)
	quotaH := wire.ProvideQuotaHandler(repos, polEngine)
	auditH := wire.ProvideAuditHandler(repos, polEngine)
	auditH.SetLogger(l.Named("audit-log"))
	eventSubH := wire.ProvideEventSubHandler(repos, polEngine, cfg.Dispatcher.Sinks)
	// The admin plane's Dispatcher serves only the synchronous
	// TestSubscription RPC (DeliverOne), which bypasses the outbox: the
	// operator clicked "Test delivery" and wants the result now.
	//
	// Every broker pool is wired here too — TestSubscription runs
	// through THIS Dispatcher (not the dispatcher pod's), so without an
	// attached pool the matching deliver* rejects the row with
	// "dispatcher has no <kind> pool" and the operator's Test button is
	// dead for that sink kind. Every pool is lazy: the constructor
	// allocates no sockets and the per-target `get` only dials on first
	// use, so an admin pod that never runs a Test for a given kind pays
	// nothing. (The dispatcher pod closes these on shutdown; the admin
	// pod relies on process exit — same as the NATS pool always has.)
	sinkGuard, err := netguard.New(cfg.Dispatcher.Sinks.AllowedNetworks)
	if err != nil {
		return nil, nil, fmt.Errorf("dispatcher.sinks.allowed_networks: %w", err)
	}
	dispatcher := &worker.Dispatcher{
		HTTPClient:  sinkGuard.HTTPClient(worker.HTTPSinkTimeout),
		Store:       worker.NewRepoSubscriptionStore(repos.EventSub),
		NATS:        worker.NewNatsConnPool(l.Named("nats-pool")).WithGuard(sinkGuard),
		SQS:         worker.NewSQSClientPool(l.Named("sqs-pool")),
		RabbitMQ:    worker.NewRabbitMQConnPool(l.Named("rabbitmq-pool")).WithGuard(sinkGuard),
		Kafka:       worker.NewKafkaWriterPool(l.Named("kafka-pool")).WithGuard(sinkGuard),
		Sinks:       cfg.Dispatcher.Sinks,
		Secrets:     NewSinkSecretResolver(l.Named("sink-secrets"), cfg.RuntimeSecrets.Namespace),
		Logger:      l.Named("event-dispatcher"),
		MaxAttempts: 3,
	}
	eventSubH.SetDispatcher(dispatcher)

	// Producer wiring — each handler records its lifecycle events on its
	// own transaction (ADR-0003); the dispatcher pod (`serve dispatcher`)
	// fans them out to subscriptions and delivers them (ADR-0044).
	events := worker.NewEventRecorder(l.Named("event-recorder"))
	tenantH.SetEventProducer(events)
	tenantH.SetLogger(l.Named("tenant-events"))
	policyH.SetLogger(l.Named("policies"))
	eventSubH.SetLogger(l.Named("event-subscriptions"))
	bucketV2H.SetEventProducer(events)
	bucketV2H.SetLogger(l.Named("buckets"))
	collectionH.SetEventProducer(events)
	collectionH.SetLogger(l.Named("collections"))
	quotaH.SetEventProducer(events)
	quotaH.SetLogger(l.Named("quotas"))
	backendH.SetEventProducer(events)
	backendH.SetLogger(l.Named("backends"))

	// ─── Interceptor stack ───────────────────────────────────────────────
	validateInterceptor, err := middleware.ProtoValidate()
	if err != nil {
		return nil, nil, fmt.Errorf("init protovalidate: %w", err)
	}
	verifierAdmin, err := BuildVerifier(ctx, cfg.Auth, deps.SessionKeys, auth.AudienceAdmin, l)
	if err != nil {
		return nil, nil, err
	}
	// Capability + API-token interceptors — additive, run after JWT
	// verify so a missing token falls through to JWT auth and an
	// invalid token fails loud. Most admin RPCs gate on roles
	// (platform.admin); the agent / service paths read the typed
	// principal via auth.CapabilityFromContext / APITokenFromContext.
	var capAdmin, apiTokAdmin connect.ServerInterceptor
	if deps.Capability != nil {
		// Charge-event fan-out is opt-in — high-cardinality (every
		// chargeable RPC fires), default off in cfg. When enabled
		// the wiring builds an emitter wrapping the admin pod's
		// dispatcher; otherwise nil is safe (interceptor stamps
		// nil on ctx, ChargeCapability skips the dispatch).
		var chargeEm auth.ChargeEventEmitter
		if cfg.Dispatcher.ChargeEventsEnabled {
			chargeEm = NewChargeEmitter(events, l.Named("charge-events"))
		}
		capAdmin = auth.CapabilityInterceptorWithEvents(
			deps.Capability.Auth.Verifier,
			auth.TokenPlaneAdmin,
			deps.Capability.Usage,
			cfg.Capability.ChargePerRequestAmount,
			chargeEm,
			// Additive for a capability of its own, which names no role; a
			// capability the MCP server exchanged acts for its user (ADR-0041).
			delegationOption(deps.Capability, repos.IAMUser),
			// Managing capabilities — delegating, leasing, settling — spends
			// no request of the capability presented to do it.
			auth.WithUncountedServices(paladinadminv1connect.CapabilityServiceName),
		)
	} else {
		capAdmin = auth.CapabilityInterceptor(nil, "", nil, 0)
	}
	if deps.APIToken != nil {
		// Admin plane: a token carrying ROLES establishes the principal, so a
		// consumer holding platform.capability-issuer can mint capabilities for
		// the tenants it serves without a human session. A roleless service
		// token still falls through to JWT, as before — it would gain nothing
		// here and would newly reach any RPC gated on tenant alone.
		apiTokAdmin = auth.APITokenRoleAuthInterceptor(deps.APIToken.Auth.Verifier, deps.RateLimits().Tokens, auth.TokenPlaneAdmin)
	} else {
		apiTokAdmin = auth.APITokenInterceptor(nil, "")
	}

	// No options, and deliberately: server peer attributes are what we do NOT
	// want, and since otelconnect v0.10.0 leaving them off is the default.
	// v0.9.0 tagged every server-side span and metric with net.peer.name and
	// net.peer.port — the CLIENT'S EPHEMERAL PORT — and took
	// WithoutServerPeerAttributes() to turn that off; v0.10.0 renamed the
	// attributes to network.peer.* and inverted the switch to
	// WithServerPeerAttributes().
	//
	// So do not add that option here. On traces the peer port is merely noisy;
	// on metrics it makes one time series per TCP connection, so
	// rpc_server_duration grows without bound and the cost lands on whoever
	// stores it.
	otelInt, err := otelconnect.NewServerInterceptor()
	if err != nil {
		l.Fatal("otelconnect interceptor", zap.Error(err))
	}
	tenantGate, tenantFreeze, err := buildTenantGate(deps)
	if err != nil {
		return nil, nil, err
	}

	// Per-tenant request rate limit — same block, same semantics as the data
	// plane (middleware.rate_limit). The admin plane needs it too: the console
	// and any provisioning integration drive it, and its handlers are the
	// expensive ones. Disabled yields a pass-through.
	tenantRLCfg := middleware.TenantRateLimitConfig{
		Store: ratecount.NewTenantStore(deps.RateLimits().Counter),
	}
	if cfg.Middleware.RateLimit.Enabled {
		tenantRLCfg.RPS = cfg.Middleware.RateLimit.RequestsPerSecond
	}
	tenantRL := middleware.NewTenantRateLimitInterceptor(tenantRLCfg)

	// The plane's interceptors; the codec, size limits and compression it
	// shares with the others are rpcMountOptions.
	// The readers the audit log takes each change's before and after with,
	// filled once the servers they read through exist (adminStateServers).
	stateReaders := middleware.StateReaders{}
	adminServer := connect.NewServer(
		// Outermost of all: a panic anywhere below is answered as an
		// internal error and logged with its stack.
		middleware.Recover(l),
		// Outermost of all: tracing and the failure log inside it see an
		// internal error as it happened; the caller sees its code and a
		// request id, not a driver's message.
		middleware.ScrubInternal(l),
		otelInt,
		// Outermost after tracing, and BEFORE auth on purpose: connect
		// applies the first-listed interceptor outermost, so anything
		// installed after auth cannot see auth's own rejections — and a
		// wave of failed authentications leaving no log line was the
		// widest part of this gap. Failures only; successes are otel's job.
		middleware.LogOutcome(l),
		// Inside the failure log: a call the caller cancelled, or that found
		// the database unreachable, is logged and answered as that, not as
		// the server's own fault.
		middleware.ClassifyTransient(pgerr.IsUnavailable),
		// Ahead of every interceptor that reads a credential: a second
		// Authorization header or DPoP proof is refused, not left to
		// whichever reader takes the first.
		auth.SingleCredentials(),
		// Skip the JWT gate for `paladin_pat_…` bearers so the role-bearing
		// API-token interceptor below can authenticate them. Without this the
		// JWT verifier rejects the bearer first as a "malformed bearer token" and
		// a token carrying platform.capability-issuer never reaches the RPC it
		// exists to call. Every other case is unchanged — a JWT is verified and
		// a missing or invalid non-PAT bearer is still rejected, so auth stays
		// mandatory; a roleless PAT gets no principal here and is denied
		// downstream exactly as before.
		// Steps aside for a capability that is the call's only credential: one
		// the MCP server exchanged is the whole credential of the user it acts
		// for (ADR-0041), and capAdmin below authenticates it. Any other
		// capability alone establishes nothing, so RequireAudience still
		// refuses it; one beside a bearer JWT stays additive to its principal.
		auth.InterceptorSkipTokensAndCapabilities(verifierAdmin),
		// apiTokAdmin BEFORE RequireAudience, as on the data plane: the audience
		// check reads the principal, so with the API-token interceptor after it
		// a PAT bearer was refused as "no authenticated principal" before it
		// could be authenticated at all. Both paths — JWT and role-bearing PAT —
		// must land a principal first.
		apiTokAdmin,
		// Before RequireAudience, as apiTokAdmin: a delegated capability
		// establishes the principal the audience check reads.
		capAdmin,
		auth.RequireAudience(auth.AudienceAdmin),
		// After the principal, which carries the OAuth grant (ADR-0035).
		auth.RequireOAuthWriteScope(),
		// Refuses request text holding a control character, of which Postgres
		// cannot store NUL and a terminal would run the others; as
		// soon as the principal is known, ahead of every layer that reads the
		// request — the tenant freeze looks its names up.
		middleware.RefuseControlText(),
		// After auth so the tenant is known, and ahead of the audit and
		// idempotency writers so a throttled call costs no database work.
		tenantRL.Intercept,
		// See the data plane: after otel (span) and after auth (principal).
		middleware.LogContext(l),
		// Refuses a trashed or purged tenant's credentials; after every
		// interceptor that establishes a principal, before validation and
		// idempotency, so a refused call is never answered from memo.
		tenantGate,
		// Refuses a change to a tenant in the trash, whoever asks.
		tenantFreeze,
		validateInterceptor,
		// Idempotency-Key gate. RequireKey=true means every admin-plane
		// RPC whose repeat would do its work twice (Create*, Issue,
		// Delegate, Lease, RotateCredentials) must carry an
		// `Idempotency-Key` header — the admin UI (frontend BFF) auto-injects a UUIDv7
		// per submit, so a double-click or auto-retry collapses on
		// the same key. The interceptor BOTH enforces the header AND
		// memoizes the response (replay on a repeat key); the memoize
		// store is scoped per (tenant, method, principal, key).
		middleware.NewIdempotencyInterceptor(repos.Idempotency, middleware.IdempotencyConfig{
			RequireKey: true,
		}),
		// Audit writer: synchronous + crash-durable (ADR-0004). The
		// interceptor inserts the row directly via repos.Audit before the
		// RPC returns, so a process kill can no longer drop a queued entry
		// (the compliance trail must survive a crash). Cost is one indexed
		// append on the response path of each mutating admin RPC.
		// Each action that changes one resource also records it before and
		// after, read through stateReaders, which the servers fill below.
		middleware.AuditWithState(repos.Audit, auth.AudienceAdmin, false,
			optionalAuditMirror(cfg.Dispatcher.AuditMirrorEnabled, events, l.Named("audit-mirror")), stateReaders),
	)

	healthH := NewHealthHandler(deps.DB, cfg.Runtime, l).WithRole("admin")
	// Mirror the api builder's subsystem rows so the admin probe surfaces
	// the same capability + api_token components — operators viewing the
	// admin pod alone (e.g. via /system/health.json) shouldn't have to
	// cross-reference the api pod to learn that capability is disabled.
	AddComponent(healthH, capabilityComponent(deps))
	AddComponent(healthH, capabilityRevocationsComponent(deps))
	AddComponent(healthH, apiTokenComponent(deps))
	AddComponent(healthH, valkeyComponent(cfg.Datastores.Valkey.Addr, deps.RateLimits().Shared))

	mux := http.NewServeMux()
	// See AssembleAPIMuxes.
	mux.Handle(middleware.UnknownProcedurePattern, middleware.UnknownProcedure())
	healthH.Register(mux)
	adminServices := servicesIn(protoregistry.GlobalFiles, adminPackage)
	mountGRPCStandards(mux, healthH.GRPCChecker(adminServices...), adminServices)
	state := adminStateServers{
		backend:    admin.NewBackendServer(backendH),
		bucket:     admin.NewBucketServer(bucketV2H, tenantH),
		tenant:     admin.NewTenantServer(tenantH, cfg.Admin.Tenants.TrashRetention),
		collection: admin.NewCollectionServer(collectionH, repos.Tenant, tenantH),
		quota:      admin.NewQuotaServer(quotaH),
	}
	paladinadminv1connect.RegisterBackendServiceHandler(adminServer, state.backend)
	paladinadminv1connect.RegisterBucketServiceHandler(adminServer, state.bucket)
	paladinadminv1connect.RegisterTenantServiceHandler(adminServer, state.tenant)
	paladinadminv1connect.RegisterCollectionServiceHandler(adminServer, state.collection)
	paladinadminv1connect.RegisterPolicyServiceHandler(adminServer, admin.NewPolicyServer(policyH))
	// CELService — stateless validator for CEL filter / match expressions
	// the admin UI surfaces inline (lifecycle.match, eventsub.filter,
	// list-RPC query strings). Same trust posture as PolicyService.Validate:
	// admin-audience JWT only, no DB, no audit, no Cedar gate.
	paladinadminv1connect.RegisterCELServiceHandler(adminServer, celh.NewHandler())
	paladinadminv1connect.RegisterPlatformOperationServiceHandler(adminServer, admin.NewOperationServer(opH))
	paladinadminv1connect.RegisterQuotaServiceHandler(adminServer, state.quota)

	{
		var usageStore meter.UsageStore
		// The budgets with their holds, taken from the usage store when the
		// capability subsystem was built.
		var budgets admin.TenantBudgetStore
		if deps.Capability != nil {
			usageStore = deps.Capability.Usage
			budgets = deps.Capability.Budgets
		}
		state.budget = admin.NewTenantBudgetServer(budgets, adapters.NewTenantRepo(deps.DB.Queries, deps.Pool), polEngine)
		paladinadminv1connect.RegisterTenantBudgetServiceHandler(adminServer, state.budget)

		// BillingService — read-only aggregation over the charges
		// ledger. Only mounted with a real handler when the capability
		// subsystem is wired.
		var billingHandler *billingh.Handler
		if deps.Capability != nil {
			billingHandler = billingh.NewHandler(deps.Capability.Ledger, usageStore, polEngine).
				WithCurrency(deps.Cfg.Capability.Currency)
			billingHandler.SetLogger(l.Named("billing"))
		}
		paladinadminv1connect.RegisterBillingServiceHandler(adminServer, admin.NewBillingServer(billingHandler, adapters.NewTenantRepo(deps.DB.Queries, deps.Pool)))
	}
	paladinadminv1connect.RegisterAuditLogServiceHandler(adminServer, admin.NewAuditServer(auditH))
	state.subscription = admin.NewEventSubscriptionServer(eventSubH, tenantH)
	paladinadminv1connect.RegisterEventSubscriptionServiceHandler(adminServer, state.subscription)
	state.fill(stateReaders)
	// MCPInspectService — read-only operator visibility into the MCP
	// bridge configuration (profiles, deny-list, tool catalog,
	// upstreams, transport state). Always mounted; the admin's Cedar
	// gate keeps it platform-admin only.
	oauthClients := oauth.NewPgxStore(deps.Pool)
	mcpInspectH := mcpinspecth.NewHandler(cfg.MCP, polEngine).
		WithOAuth(cfg.Auth.OAuth).
		WithOAuthClients(oauthClients)
	mcpInspectH.SetLogger(l.Named("mcp-inspect"))
	paladinadminv1connect.RegisterMCPInspectServiceHandler(adminServer, mcpInspectH)
	// OAuthClientService — deleting an OAuth client, its codes and grants.
	// The admin pool is enough: oauth_clients has no row-level security, and
	// the cascade to refresh_tokens is the foreign key's, which RLS does not
	// filter.
	oauthClientH := oauthclienth.NewHandler(oauthClients, cfg.Auth.OAuth, polEngine)
	oauthClientH.SetLogger(l.Named("oauth-clients"))
	if deps.Capability != nil {
		oauthClientH.WithCapabilityRevocation(deps.Capability.Auth.BulkRevocation)
	}
	paladinadminv1connect.RegisterOAuthClientServiceHandler(adminServer, oauthClientH)

	systemHandler := systemh.New(cfg, meta.ConfigPath).WithInventory(adapters.NewSystemInventory(deps.Pool)).WithLogger(l)
	if caPath := cfg.Admin.Health.CAPath; caPath != "" {
		client, err := caTrustingClient(caPath, cfg.Admin.Health.Timeout)
		if err != nil {
			return nil, nil, fmt.Errorf("admin.health.ca_path: %w", err)
		}
		systemHandler.WithHealthClient(client)
	}
	paladinadminv1connect.RegisterSystemServiceHandler(adminServer, admin.NewSystemServer(systemHandler))

	// Live audit feed — raw-HTTP SSE endpoint (EventSource can't speak
	// Connect). Auth: the same admin-audience bearer the console's RPCs
	// use, verified inline by the handler; the stream is scoped to the
	// JWT's tenant claim like ListAuditLog. One LISTEN connection per pod
	// (audit_log's trigger NOTIFYs on every insert — migrations/013). The hub
	// runs on a dedicated context registered with deps.StopWatchers — NOT the
	// passed `ctx` (context.Background() under fx) — so the held LISTEN
	// connection is released at shutdown before db.Close(); otherwise
	// pgxpool.Close() deadlocks the admin/embedded teardown until SIGKILL.
	hubCtx, hubCancel := context.WithCancel(context.Background())
	deps.RegisterWatcherStop(hubCancel)
	auditHub := auditstream.NewHub(l.Named("audit-stream"))
	go auditHub.Run(hubCtx, deps.Pool)
	mux.Handle(httppaths.AuditStream, auditHub.SSEHandler(verifierAdmin))

	// JWKS endpoint — public, unauthenticated. Verifiers in other pods
	// fetch and cache the issuer's public key set so capability checks
	// stay local. Mounted only when the capability subsystem is on; a
	// disabled deploy returns 404 from the default mux instead of an
	// empty {"keys": []} that leaks "we have a JWKS endpoint but no
	// keys yet" to scanners.
	if deps.Capability != nil {
		mux.Handle("/.well-known/jwks.json", JWKSHandler(deps.Capability.Auth.PublicKeys))

		// CapabilityService — Issue / Delegate / Revoke / List. The
		// admin interceptor stack already enforces audience + JWT
		// authentication; the handler does its own Cedar gate per RPC.
		capH := capabilityh.NewHandler(deps.Capability.Auth.Issuer, deps.Capability.Auth.Verifier, deps.Capability.Store,
			deps.Capability.Usage, polEngine).
			WithRevoker(deps.Capability.Auth.Revoker).
			WithBiscuitCopies(deps.Capability.Auth.Verifier, deps.Capability.Auth.Revoker).
			WithCopyUsage(deps.Capability.CopyUsage).
			WithRecords(deps.Capability.Records).
			WithHoldRelease(deps.Capability.Auth.BulkRevocation).
			WithRunRevocation(deps.Capability.Auth.BulkRevocation).
			WithLeases(deps.Capability.Leases).
			WithLineage(deps.Capability.Lineage).
			WithCurrency(deps.Cfg.Capability.Currency).
			WithLogger(l.Named("capabilities"))
		paladinadminv1connect.RegisterCapabilityServiceHandler(adminServer, capH)
	} else {
		// Subsystem disabled — mount the disabled-subsystem stub so
		// callers receive Connect CodeUnimplemented (HTTP 501) plus
		// X-Paladin-Reason: subsystem_disabled / X-Paladin-Subsystem: capability
		// headers and a message naming the config flag to flip. Beats
		// the default-mux 404 ("path not found") and the bare
		// Unimplemented from the generated stub ("not implemented")
		// which can't distinguish "binary lacks this RPC" from "the
		// operator turned this subsystem off". See disabled_subsystem.go
		// for the full contract.
		paladinadminv1connect.RegisterCapabilityServiceHandler(adminServer, disabledCapabilityServiceHandler{})
	}

	// APITokenService — Create / Revoke / List / GetSelfAPIToken. GetSelfAPIToken is
	// gated only by the interceptor (caller must hold a valid token);
	// the rest are platform-admin via Cedar. Mounted unconditionally —
	// when the api_token subsystem is off we mount the Unimplemented
	// stub so methods return 501 (see CapabilityService rationale).
	if deps.APIToken != nil {
		apiTokH := apitokenh.NewHandler(deps.APIToken.Auth.Issuer, deps.APIToken.Store, deps.RateLimits().Tokens, polEngine)
		apiTokH.SetLogger(l.Named("api-tokens"))
		paladinadminv1connect.RegisterAPITokenServiceHandler(adminServer, apiTokH)
	} else {
		// See disabledCapabilityServiceHandler rationale.
		paladinadminv1connect.RegisterAPITokenServiceHandler(adminServer, disabledAPITokenServiceHandler{})
	}

	connecthttp.Mount(mux, adminServer, rpcMountOptions()...)

	return mux, healthH, nil
}

// BuildAdminListener wraps AssembleAdminMux in an h2c http.Server bound to
// cfg.Admin.Server. Sized for low replica counts (1–2) and a separate
// ingress with mTLS / tighter NetworkPolicy than data/iam.
func BuildAdminListener(ctx context.Context, deps *SharedDeps, meta BuildMeta) (HTTPListener, *health.Handler, error) {
	mux, healthH, err := AssembleAdminMux(ctx, deps, meta)
	if err != nil {
		return HTTPListener{}, nil, err
	}
	cfg := deps.Cfg
	// See BuildAPIListeners: every response names the release.
	srv, err := BuildHTTPServer(cfg.Admin.Server, middleware.SecurityHeaders(middleware.ServerVersion(meta.Version, mux)), deps.Logger)
	if err != nil {
		return HTTPListener{}, nil, err
	}
	listener := HTTPListener{
		Plane:  "admin",
		Server: srv,
		TLS:    cfg.Admin.Server.TLS,
	}
	return listener, healthH, nil
}
