package app

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth/sessionkey"
	"github.com/oleg-tkachuk/paladin/backend/internal/config"
	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/observability"
	policy "github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/s3adapter"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/wire"
)

// SharedDeps is the heavy build product every plane and worker subcommand
// needs: repositories over the sqlc-generated queries, the s3 adapter for
// the configured default backend, a started cedar policy engine, the
// state machine, and the CEL evaluator. Each subcommand calls
// BuildSharedDeps once after migrations and bootstrap, then hands the
// returned bundle to per-plane / per-worker builders.
//
// SharedDeps does NOT own the lifetime of the underlying *postgres.DB.
// The caller (cmd/server) opens and closes the DB pool. Likewise the
// cedar engine's Start() is called here but Stop() — if/when added —
// must be invoked by the caller during graceful shutdown.
type SharedDeps struct {
	// SessionKeys is the session key set, loaded by the role that mints
	// (AssembleAPIMuxes) and nil in every other role, which verifies by the
	// JWKS instead (ADR-0047).
	SessionKeys *sessionkey.Set

	Cfg    config.Config
	Logger *zap.Logger
	DB     *postgres.DB
	Pool   *pgxpool.Pool
	// Metrics is the /metrics handler, non-nil only when
	// otel.metrics_exporter = "prometheus". Served by the metrics listener
	// alone (BuildMetricsListener, StartMetricsListener), on
	// otel.metrics_addr in every role, so a scraper has one port to find.
	Metrics observability.MetricsHandler
	// ReaperPool is an optional BYPASSRLS pool for the worker's cross-tenant
	// background DML jobs (least-privilege paladin_reaper in prod; paladin_migrate in
	// dev). Nil on every pod except the worker, which opens it in serve_worker;
	// nil → BuildBackgroundJobs degrades to Pool. The reapers MUST NOT use the
	// RLS-scoped Pool: with no per-request tenant GUC, RLS returns zero rows and
	// every reaper silently no-ops.
	ReaperPool *pgxpool.Pool
	// PartitionPool is the BYPASSRLS pool for the one background job that needs
	// DDL — PartitionMaintainer (CREATE/ATTACH/DROP PARTITION), which requires
	// the migrate role's table ownership that ReaperPool deliberately lacks.
	// Nil outside the worker; nil → BuildBackgroundJobs falls back to ReaperPool
	// then Pool. See the RLS baseline (002_roles_and_rls.sql) / serve_worker for the privilege split.
	PartitionPool *pgxpool.Pool
	Repos         wire.Repos
	Storage       wire.Storage

	// Engines built once, shared across handlers.
	PolEngine *policy.Engine
	PolStore  *policy.PostgresStore
	SM        *statemachine.Transitioner
	CELEval   *cel.Evaluator

	// Registry hands out one *s3adapter.Client per storage backend
	// (docs/backend-registry.md). The wire.Storage routers dispatch through
	// it, and any consumer that needs a backend-routed storage view builds
	// one via s3adapter.New*Router(deps.Registry).
	Registry *s3adapter.BackendRegistry

	// Capability is the agent-runtime authorisation primitive. Nil when
	// cfg.Capability.Enabled is false; callers must guard.
	Capability *CapabilityBundle

	// APIToken is the hashed-bearer M2M auth primitive. Nil when
	// cfg.APIToken.Enabled is false; callers must guard.
	APIToken *APITokenBundle

	// BackgroundJobs are the goroutines a listener process must run
	// alongside its HTTP handlers. Empty today — the audit writer is now
	// synchronous + crash-durable (ADR-0004), so there is no background
	// flusher to register. Kept on SharedDeps (not returned separately)
	// so future listener-scoped jobs share the same instance.
	BackgroundJobs []BackgroundJob

	// rateOnce builds rateLimits on the first call to RateLimits.
	rateOnce   sync.Once
	rateLimits RateLimits

	// watcherMu guards watcherStops.
	watcherMu sync.Mutex
	// watcherStops holds the cancel for every long-lived background watcher
	// that holds a pooled connection for the process lifetime — the Cedar
	// policy engine's LISTEN loop (registered here) and the admin plane's
	// audit-stream LISTEN hub (registered by AssembleAdminMux). They MUST all
	// be stopped before db.Close(): pgxpool.Close() blocks until every acquired
	// connection is released, so any still-running watcher would deadlock
	// shutdown until the pod is SIGKILLed. See RegisterWatcherStop/StopWatchers.
	watcherStops []func()
}

// RegisterWatcherStop records a cancel for a background watcher that holds a
// pooled connection, to be run by StopWatchers before the pool is closed.
// Nil-safe; call at construction time.
func (d *SharedDeps) RegisterWatcherStop(cancel func()) {
	if d == nil || cancel == nil {
		return
	}
	d.watcherMu.Lock()
	d.watcherStops = append(d.watcherStops, cancel)
	d.watcherMu.Unlock()
}

// StopWatchers cancels every registered background watcher (Cedar LISTEN loop,
// admin audit-stream hub, …) so their pooled connections are released.
// Idempotent and nil-safe. Every shutdown path MUST call this before closing
// the DB pool — see the watcherStops field.
func (d *SharedDeps) StopWatchers() {
	if d == nil {
		return
	}
	d.watcherMu.Lock()
	stops := d.watcherStops
	d.watcherStops = nil
	d.watcherMu.Unlock()
	for _, cancel := range stops {
		cancel()
	}
}

// BuildSharedDeps materialises SharedDeps, with the parts builds names
// (config.Role.Builds): a role builds, and reads the Secrets of, only what
// its code uses. Returns ErrNoSigningKey or a wrapped configuration error
// early so the caller can fail-fast before any listener binds. The cedar
// engine's first refresh is awaited inside Start(), so this call may take
// ~hundreds of ms on a cold cache.
func BuildSharedDeps(ctx context.Context, cfg config.Config, db *postgres.DB, l *zap.Logger, builds config.Builds) (*SharedDeps, error) {
	pool, ok := db.Pool.(*pgxpool.Pool)
	if !ok {
		return nil, errors.New("app: DB.Pool is not *pgxpool.Pool")
	}

	// One client per backend, keyed by backend id (docs/backend-registry.md).
	// Warmup eagerly builds every configured backend so a boot misconfiguration
	// fails loudly. Each storage interface below is a router that resolves the
	// target client from the registry per call, keyed on the object's backend
	// id — there is no default backend, so every write path names one explicitly.
	registry, err := storageRegistry(ctx, cfg.Storage, builds.Storage, l)
	if err != nil {
		return nil, err
	}

	// Listing, counting and searching objects read through db.Reads: the
	// replica when one is enabled and in sync, the primary otherwise.
	objectRepo := adapters.NewObjectRepo(db.Queries, pool)
	if db.Reads != nil {
		objectRepo.WithReads(db.Reads)
	}
	refreshRepo := adapters.NewRefreshTokenRepo(db.Queries)
	repos := wire.Repos{
		Object:         objectRepo,
		Collection:     adapters.NewCollectionRepo(db.Queries, pool),
		Tenant:         adapters.NewTenantRepo(db.Queries, pool),
		Presign:        adapters.NewPresignRepo(db.Queries, pool),
		Multipart:      adapters.NewMultipartRepo(db.Queries, pool),
		Operation:      adapters.NewOperationRepo(db.Queries, pool),
		BackendV2:      adapters.NewBackendRepoV2(db.Queries, pool),
		BucketV2:       adapters.NewBucketRepoV2(db.Queries, pool),
		BucketGrants:   adapters.NewBucketGrantRepoV2(db.Queries),
		BucketReplicas: adapters.NewBucketReplicaRepoV2(db.Queries),
		// pool wired so the audit interceptor's InsertWithOutbox can open a
		// tx that commits the audit row + its mirror event atomically.
		Audit:          adapters.NewAuditRepoV2(db.Queries, pool),
		PolicyVersions: adapters.NewPolicyVersionRepo(db.Queries),
		Quota:          adapters.NewQuotaRepoV2(db.Queries, pool),
		EventSub:       adapters.NewEventSubscriptionRepoV2(db.Queries),
		IAMUser:        adapters.NewUserRepo(db.Queries),
		IAMRefresh:     refreshRepo,
		IAMOAuthGrant:  refreshRepo,
		ObjectVersion:  adapters.NewObjectVersionRepo(db.Queries),
		ObjectLock:     adapters.NewObjectLockRepo(db.Queries),
		ObjectTaint:    adapters.NewObjectTaintRepo(db.Queries),
		Idempotency:    adapters.NewIdempotencyRepo(db.Queries),
	}
	storage := wire.Storage{
		Object:      s3adapter.NewObjectRouter(registry),
		Multipart:   s3adapter.NewMultipartRouter(registry),
		Provisioner: s3adapter.NewProvisionerRouter(registry),
	}

	polStore := policy.NewPostgresStore(pool)
	polEngine := policy.NewEngine(polStore, cfg.Cedar.PolicyCacheTTL,
		policy.WithCanonicalCollectionEUID(cfg.Cedar.CanonicalCollectionEUID),
		policy.WithLogger(l.Named("cedar")))
	// The engine's LISTEN watcher is a process-lifetime goroutine that holds a
	// pooled connection until its context is cancelled — so it runs on a
	// dedicated background context, NOT the construction `ctx` (which may carry
	// a timeout and, under fx, is context.Background() anyway). StopWatchers
	// cancels it at shutdown, before the pool is closed. Without this the
	// watcher's held connection deadlocks pgxpool.Close() until SIGKILL.
	watchCtx, cancelWatchers := context.WithCancel(context.Background())
	if err := polEngine.Start(watchCtx); err != nil {
		cancelWatchers()
		return nil, fmt.Errorf("app: policy engine start: %w", err)
	}
	// The replica's lag probe: switches reads between it and the primary.
	// Returns at once when no replica is enabled. On watchCtx for the same
	// reason as the Cedar watcher — StopWatchers ends it before the pools
	// close, so an in-flight probe never holds a connection past Close.
	go db.Reads.Run(watchCtx)

	deps := &SharedDeps{
		Cfg:       cfg,
		Logger:    l,
		DB:        db,
		Pool:      pool,
		Repos:     repos,
		Storage:   storage,
		PolEngine: polEngine,
		PolStore:  polStore,
		SM:        statemachine.New(pool),
		CELEval:   cel.NewEvaluator(),
		Registry:  registry,
	}
	deps.RegisterWatcherStop(cancelWatchers)

	// Capability subsystem — additive; absence is fine. Built after the
	// rest so the bundle can take a *SharedDeps for logging convenience.
	cap, err := BuildCapabilityBundle(cfg.Capability, deps, builds.TokenAuth)
	if err != nil {
		deps.StopWatchers() // don't leak the LISTEN goroutine on a failed boot
		return nil, fmt.Errorf("app: capability bundle: %w", err)
	}
	deps.Capability = cap

	// API-token subsystem — additive; same disabled-by-default rule.
	apiTok, err := BuildAPITokenBundle(cfg.APIToken, deps, builds.TokenAuth)
	if err != nil {
		deps.StopWatchers() // same reason as the capability branch above
		return nil, fmt.Errorf("app: api_token bundle: %w", err)
	}
	deps.APIToken = apiTok

	// Audit writes are synchronous + crash-durable (ADR-0004): the audit
	// interceptor calls repos.Audit.Insert directly on the response path,
	// so the row is committed before the RPC returns. No in-memory buffer,
	// no background flusher, no loss window on an abrupt process kill.

	return deps, nil
}

// storageRegistry is a client per configured storage backend, warmed so a
// boot misconfiguration fails loudly; or, in a role that builds no storage,
// a registry over no backend, which resolves none and reads no credentials.
func storageRegistry(ctx context.Context, cfg config.Storage, build bool, l *zap.Logger) (*s3adapter.BackendRegistry, error) {
	if !build {
		l.Info("storage: no backend client; this role reads and writes no object")
		return s3adapter.NewBackendRegistry(config.Storage{}), nil
	}
	registry := s3adapter.NewBackendRegistry(cfg)
	if err := registry.Warmup(ctx); err != nil {
		return nil, fmt.Errorf("app: s3 backend registry: %w", err)
	}
	return registry, nil
}

// errPlaneWithoutTokenAuth is a plane assembled over shared dependencies a
// role built without TokenAuth: it would verify no token and issue none.
var errPlaneWithoutTokenAuth = errors.New("app: a plane needs shared dependencies built with token auth (config.Builds.TokenAuth)")

// requireTokenAuth refuses shared dependencies that hold an enabled token
// subsystem's stores without what verifies and issues its tokens, which only
// a role that serves no plane builds.
func requireTokenAuth(deps *SharedDeps) error {
	if deps.Capability != nil && deps.Capability.Auth == nil || deps.APIToken != nil && deps.APIToken.Auth == nil {
		return errPlaneWithoutTokenAuth
	}
	return nil
}
