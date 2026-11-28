// Provider set for the single-stack Paladin server. Repositories, storage
// adapters, and the Connect routing shim are accepted as external
// dependencies (`Repos`, `Storage`) so tests can substitute fakes.
//
// Seams the caller is expected to supply:
//
//   - Storage: an S3 (or S3-compatible) adapter that satisfies every
//     handler-package Storage interface: object.Storage, multipart.Storage,
//     presign.Storage.
//   - Repos: Postgres-backed adapters over the sqlc-generated queries in
//     internal/store/postgres/sqlc that satisfy the per-handler Repository
//     interfaces.
//   - Connect adapter: thin shim (typically in cmd/server) that binds the
//     generated *Connect.*Handler interfaces to the business-logic methods
//     on the handlers here. It owns proto⇄struct decoding and the HTTP
//     mux; this package does not import connect-go.

package wire

import (
	"context"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/storage/s3adapter"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/audith"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/backendh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/bucketh"
	objectkey "github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/collectionh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/eventsubh"
	policyh "github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/policyh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/quotah"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/tenanth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/batchh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/multiparth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/presignh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/iam/v1/authh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/iam/v1/userh"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth/issuer"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth/sessionkey"
	authstore "github.com/oleg-tkachuk/paladin/backend/internal/auth/store"
	"github.com/oleg-tkachuk/paladin/backend/internal/config"
	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/middleware"
	policy "github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/presignttl"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// NOTE: this package holds the plain constructor functions (Provide*) + the
// shared Repos/Storage seam types that internal/app wires by hand. The former
// Google Wire ProviderSet (wire.NewSet + wire.Bind) was removed: Wire (archived
// upstream) was never actually code-generating here — no injector, no
// wire_gen.go — so it was dead. Dependency injection + lifecycle now run
// through Uber fx (internal/app/appfx.go). The batch.Submitter/policy.Store
// bindings the old wire.Bind expressed are satisfied structurally where the
// handlers are passed.

// Repos bundles all repository interfaces. The caller constructs this from
// its Postgres adapters (see cmd/server).
type Repos struct {
	// PolicyVersions reads policy history (ListPolicyVersions).
	PolicyVersions policyh.VersionStore
	Object         objecth.Repository
	Collection     objectkey.Repository
	Tenant         tenanth.Repository
	Presign        presignh.Repository
	Multipart      multiparth.Repository
	Operation      operationh.Repository

	// v2 admin/iam stores.
	BackendV2 admindomain.BackendRepository
	BucketV2  admindomain.BucketRepository
	// BucketGrants keeps the tenants other than its owner that may bind to a
	// bucket (ADR-0032).
	BucketGrants bucketh.GrantRepository
	// BucketReplicas reads and redrives a bucket's failed replicas
	// (ADR-0050).
	BucketReplicas admindomain.BucketReplicaRepository
	Audit          admindomain.AuditRepository
	Quota          admindomain.QuotaRepository
	EventSub       admindomain.EventSubscriptionRepository
	IAMUser        authstore.UserRepository
	IAMRefresh     authstore.RefreshTokenRepository
	IAMOAuthGrant  authstore.OAuthGrantStore
	ObjectVersion  objecth.VersionRepository
	// ObjectLock persists object_locks rows (ADR-0013). Optional: nil leaves
	// the lock RPCs Unimplemented and skips applying bucket default retention
	// at promote time.
	ObjectLock objecth.LockRepository
	// ObjectTaint persists objects.taint. Optional: nil leaves
	// SetObjectTaint Unimplemented and the capability taint gate off.
	ObjectTaint objecth.TaintRepository

	// Idempotency is the per-(tenant, method, key) response cache used
	// by the Create* enforcement gate (see internal/middleware/idempotency.go).
	// The gate itself only checks header presence today; per-handler
	// memoize will read/write via this repo when it lands.
	Idempotency middleware.IdempotencyStore
}

// Storage bundles the storage-side adapters. Every handler package declares
// its own narrow Storage interface; a single backend adapter typically
// implements all four.
type Storage struct {
	Object      objecth.Storage
	Multipart   multiparth.Storage
	Provisioner bucketh.Provisioner
}

func ProvideObjectHandler(
	repos Repos,
	storage Storage,
	pe *policy.Engine,
	fe *cel.Evaluator,
	sm *statemachine.Transitioner,
	cfg config.Config,
) *objecth.Handler {
	return objecth.NewHandler(repos.Object, storage.Object, pe, fe, sm, objecth.PresignConfig{
		TTL:    presignttl.MustFromConfig(cfg.Limits.Presign),
		Limits: cfg.Limits.UploadLimits(),
	})
}

func ProvideCollectionHandler(repos Repos, pe *policy.Engine, _ config.Config) *objectkey.Handler {
	return objectkey.NewHandler(repos.Collection, pe)
}

func ProvideTenantHandler(repos Repos, pe *policy.Engine, cfg config.Config) *tenanth.Handler {
	h := tenanth.NewHandler(repos.Tenant, pe)
	h.SetTrashRetention(cfg.Admin.Tenants.TrashRetention)
	h.SetSlugReuse(!cfg.Admin.Tenants.ReserveSlugs)
	h.SetSlugReservationPeriod(cfg.Admin.Tenants.SlugReservationPeriod)
	return h
}

func ProvideOperationHandler(repos Repos, pe *policy.Engine, cfg config.Config) *operationh.Handler {
	h := operationh.NewHandler(repos.Operation, pe)
	h.SetFinishedRetention(cfg.Worker.Jobs.Housekeeping.OperationsTTL)
	return h
}

func ProvideBatchHandler(repos Repos, opH *operationh.Handler, pe *policy.Engine) *batchh.Handler {
	// repos.Object satisfies batch.BucketResolver — the submit-time Cedar check
	// resolves each target collection's bucket so bucket:/collection: PAT
	// scopes enforce (the batch worker does not re-check Cedar per object).
	return batchh.NewHandler(opH, pe, repos.Object, repos.Object)
}

func ProvidePresignHandler(repos Repos, storage Storage, pe *policy.Engine, cfg config.Config) *presignh.Handler {
	return presignh.NewHandler(repos.Presign, storage.Object, pe, presignh.Config{
		TTL:    presignttl.MustFromConfig(cfg.Limits.Presign),
		Limits: cfg.Limits.UploadLimits(),
	})
}

func ProvideMultipartHandler(repos Repos, storage Storage, pe *policy.Engine, sm *statemachine.Transitioner, cfg config.Config) *multiparth.Handler {
	return multiparth.NewHandler(repos.Multipart, storage.Multipart, pe, sm, presignttl.MustFromConfig(cfg.Limits.Presign), cfg.Limits.UploadLimits())
}

// ─── v2 IAM/admin handlers ──────────────────────────────────────────────────

// ProvideIssuer builds the session issuer Login, RefreshToken and the OAuth
// AS mint with, signing by keys (ADR-0047).
func ProvideIssuer(cfg config.Config, keys *sessionkey.Set) (*issuer.Issuer, error) {
	return issuer.New(issuer.Config{
		Issuer:            cfg.Auth.Issuer,
		Keys:              keys,
		AccessTokenTTL:    cfg.Auth.AccessTokenTTL,
		RefreshTokenTTL:   cfg.Auth.RefreshTokenTTL,
		ScopedTokenMaxTTL: cfg.Auth.ScopedTokenMaxTTL,
	})
}

// ProvideRefreshDecoder produces the verifier used to validate refresh
// tokens presented to AuthService.RefreshToken. Audience is hard-pinned to
// AudienceIAM regardless of which mux delivered the token.
func ProvideRefreshDecoder(cfg config.Config, keys *sessionkey.Set) *auth.RefreshDecoder {
	return &auth.RefreshDecoder{
		Verifier: &auth.KeySetVerifier{
			Keys:             keys.Public(),
			ExpectedIssuer:   cfg.Auth.Issuer,
			ExpectedAudience: auth.AudienceIAM,
			Leeway:           cfg.Auth.Leeway,
		},
	}
}

func ProvideAuthHandler(repos Repos, iss *issuer.Issuer, dec *auth.RefreshDecoder, pe *policy.Engine) *authh.Handler {
	return authh.NewHandler(repos.IAMUser, repos.IAMRefresh, iss, dec, pe).
		WithTenantSlugLookup(tenantSlugLookup(repos.Tenant))
}

func ProvideUserHandler(repos Repos, pe *policy.Engine) *userh.Handler {
	return userh.NewHandler(repos.IAMUser, pe).WithOAuthGrants(repos.IAMOAuthGrant)
}

// tenantSlugLookup adapts the tenant.Repository to the Slug-resolver shape
// authh expects. A slug never changes; a single Get round-trip per token mint
// is cheap enough that nothing here caches it.
func tenantSlugLookup(tr tenanth.Repository) func(ctx context.Context, tenantID uuid.UUID) (string, error) {
	if tr == nil {
		return nil
	}
	return func(ctx context.Context, tenantID uuid.UUID) (string, error) {
		t, err := tr.Get(ctx, tenantID)
		if err != nil {
			return "", err
		}
		return t.Slug, nil
	}
}

func ProvideBackendV2Handler(repos Repos, pe *policy.Engine, cfg config.Config) *backendh.Handler {
	// The concrete *BackendRepoV2 satisfies backendh.Repository (domain
	// interface + ADR-0003 tx seam); Repos.BackendV2 is the pgx-free domain
	// type, so assert to the wider local interface here (same as bucketh).
	h := backendh.NewHandler(repos.BackendV2.(backendh.Repository), pe)
	h.SetDeclaredBackends(declaredBackendIDs(cfg))
	return h
}

// declaredBackendIDs lists the backends in storage.backends, the only ones the
// data plane and the worker build storage clients for.
func declaredBackendIDs(cfg config.Config) []string {
	ids := make([]string, 0, len(cfg.Storage.Backends))
	for id := range cfg.Storage.Backends {
		ids = append(ids, id)
	}
	return ids
}

func ProvideBucketV2Handler(repos Repos, storage Storage, pe *policy.Engine, cfg config.Config) *bucketh.Handler {
	// storage.Provisioner passes straight through, nil included: bucketh
	// answers a missing provisioner with Unavailable ("backend provisioning
	// not wired") on all three of its paths.
	// The concrete BucketRepoV2 satisfies bucketh.Repository (domain
	// interface + ADR-0003 tx seam); Repos.BucketV2 is the pgx-free domain
	// type, so assert to the wider local interface here.
	h := bucketh.NewHandler(repos.BucketV2.(bucketh.Repository), storage.Provisioner, pe)
	h.SetConfiguredBackends(declaredBackendIDs(cfg))
	// The feature probe's scratch buckets are Paladin's own; no request
	// registers them.
	h.SetReservedBuckets(bucketh.ReservedBuckets{Prefix: s3adapter.ProbeBucketPrefix})
	// A public bucket needs its backend's probed features (ADR-0027).
	h.SetBackends(repos.BackendV2)
	h.SetGrants(repos.BucketGrants)
	h.SetReplicas(repos.BucketReplicas)
	return h
}

func ProvideQuotaHandler(repos Repos, pe *policy.Engine) *quotah.Handler {
	// The concrete QuotaRepoV2 satisfies quotah.Repository (the domain
	// interface + the ADR-0003 tx seam). Repos.Quota is typed as the
	// pgx-free domain interface, so assert to the wider local one here.
	return quotah.NewHandler(repos.Quota.(quotah.Repository), pe)
}
func ProvideAuditHandler(repos Repos, pe *policy.Engine) *audith.Handler {
	return audith.NewHandler(repos.Audit, pe)
}
func ProvideEventSubHandler(repos Repos, pe *policy.Engine, sinks config.DispatcherSinks) *eventsubh.Handler {
	h := eventsubh.NewHandler(repos.EventSub, pe)
	h.SetSinkKinds(sinks)
	return h
}

func ProvidePolicyHandler(repos Repos, engine *policy.Engine, store policy.Store) *policyh.Handler {
	h := policyh.NewHandler(engine, store)
	if repos.PolicyVersions != nil {
		h.SetVersionStore(repos.PolicyVersions)
	}
	return h
}

func ProvideVersionHandler(repos Repos, pe policy.Authorizer) *objecth.VersionHandler {
	if repos.ObjectVersion == nil {
		return nil
	}
	h := objecth.NewVersionHandler(repos.Object, repos.ObjectVersion)
	h.SetAuthorizer(pe)
	// The lock port rides on the version handler because bucket default
	// retention is applied at promote time, which is where versions are
	// written. Nil is fine — a deployment without object lock promotes
	// exactly as before.
	h.SetLockRepository(repos.ObjectLock)
	return h
}

// ProvideLockHandler builds the object-lock RPC handler. Requires both
// version and lock repositories: a lock has to attach to a version, so
// object lock without versioning is not a configuration this can serve.
// ProvideTaintHandler returns nil when the taint repository is not wired.
func ProvideTaintHandler(repos Repos, pe policy.Authorizer) *objecth.TaintHandler {
	if repos.ObjectTaint == nil {
		return nil
	}
	return objecth.NewTaintHandler(repos.Object, repos.ObjectTaint, pe)
}

func ProvideLockHandler(repos Repos, pe policy.Authorizer) *objecth.LockHandler {
	if repos.ObjectVersion == nil || repos.ObjectLock == nil {
		return nil
	}
	return objecth.NewLockHandler(repos.Object, repos.ObjectVersion, repos.ObjectLock, pe)
}
