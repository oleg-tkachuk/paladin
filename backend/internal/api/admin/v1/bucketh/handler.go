// Package bucketh implements the admin BucketService — physical bucket
// CRUD + per-bucket policy / lifecycle / lock / versioning / replication.
package bucketh

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	celpkg "github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/publicread"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
)

// EventProducer mirrors the seam used by tenanth — narrow interface
// so handler tests can stub the dispatcher without spinning up the
// outbox + Postgres. *worker.EventRecorder implements it.
type EventProducer interface {
	// RecordTx records the event on the caller's tx so it commits
	// atomically with the bucket mutation (ADR-0003).
	RecordTx(ctx context.Context, tx pgx.Tx, tenantID string, evt worker.Event) error
}

// Repository is the admindomain BucketRepository plus the ADR-0003 tx seam
// (RunInTx + *Tx mutations + GetTx for the in-tx owner read). Kept local so
// admindomain stays pgx-free; the concrete adapter satisfies both.
type Repository interface {
	admindomain.BucketRepository
	RunInTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error
	CreateTx(ctx context.Context, tx pgx.Tx, b admindomain.Bucket) error
	UpdateBasicTx(ctx context.Context, tx pgx.Tx, b admindomain.Bucket, expectedVersion int64, mask []string) error
	GetTx(ctx context.Context, tx pgx.Tx, backendID, bucketName string) (admindomain.Bucket, error)
	DeleteTx(ctx context.Context, tx pgx.Tx, backendID, bucketName string, expectedVersion int64) error
	MarkDeletingTx(ctx context.Context, tx pgx.Tx, backendID, bucketName string, expectedVersion int64) error
}

// Provisioner provisions/de-provisions the underlying S3 bucket. nil-safe:
// when not wired, CreateBucket(provision_on_backend=true) returns Unavailable.
type Provisioner interface {
	CreateBucket(ctx context.Context, backendID, bucketName, region string) error
	DeleteBucket(ctx context.Context, backendID, bucketName string) error
	// BucketExists reports whether the backend holds the bucket, whoever owns it.
	BucketExists(ctx context.Context, backendID, bucketName string) (bool, error)
}

type Handler struct {
	repo        Repository
	provisioner Provisioner
	// backends reads a backend's probed features (ADR-0026); see SetBackends.
	backends BackendReader
	policy   cedar.Authorizer
	// cel compiles and caches List filters (program cache only).
	cel *celpkg.Evaluator

	events EventProducer
	log    *zap.Logger
	// configured holds the backend ids declared in storage.backends. The
	// data plane and the worker build storage clients from that list only, so
	// a bucket on any other backend could be neither provisioned nor reached.
	// nil (unset) refuses nothing; wiring always sets it.
	configured map[string]bool
	// reserved are the buckets Paladin uses itself; see SetReservedBuckets.
	reserved ReservedBuckets
	// grants keeps the tenants other than its owner that may bind to a bucket
	// (ADR-0032); see SetGrants. nil refuses every tenant but the owner.
	grants GrantRepository
	// replicas reads and redrives the bucket's failed replicas (ADR-0050);
	// see SetReplicas. nil answers Unavailable.
	replicas admindomain.BucketReplicaRepository
}

// GrantRepository is the bucket grants the handler reads and writes, with the
// transactional write an owner move needs.
type GrantRepository interface {
	admindomain.BucketGrantRepository
	GrantTx(ctx context.Context, tx pgx.Tx, backendID, bucketName string, tenantID uuid.UUID, grantedBy string) (admindomain.BucketGrant, error)
}

// SetGrants attaches the bucket grant repository.
func (h *Handler) SetGrants(g GrantRepository) { h.grants = g }

// MaskOwnerTenantID is the UpdateBucket mask path that moves a bucket to
// another owner.
const MaskOwnerTenantID = "owner_tenant_id"

func NewHandler(r Repository, p Provisioner, policyEngine cedar.Authorizer) *Handler {
	if policyEngine == nil {
		panic("bucketh: policy authorizer is required")
	}
	return &Handler{repo: r, provisioner: p, policy: policyEngine, cel: celpkg.NewEvaluator(), log: zap.NewNop()}
}

// SetConfiguredBackends records the backend ids declared in storage.backends.
func (h *Handler) SetConfiguredBackends(ids []string) {
	h.configured = make(map[string]bool, len(ids))
	for _, id := range ids {
		h.configured[id] = true
	}
}

// SetEventProducer attaches the optional outbox producer. nil is
// silent — same contract as tenanth.SetEventProducer. Handlers
// that don't pump events into the bus (unit tests, deployments
// where ingest/dispatcher is intentionally off) leave it unset.
func (h *Handler) SetEventProducer(p EventProducer) { h.events = p }

// SetLogger attaches a non-nop logger so fan-out failures surface
// in structured form. dispatchEvent is best-effort: a failure to
// queue an outbox row must not flip the RPC reply, so the only
// place these errors can land is the log.
func (h *Handler) SetLogger(l *zap.Logger) {
	if l != nil {
		h.log = l
	}
}

// dispatchEventTx records the event on the caller's tx so it commits
// atomically with the bucket mutation (ADR-0003). Returns the error
// so the caller rolls back; nil-safe.
func (h *Handler) dispatchEventTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, eventType, resourceName string, payload map[string]any) error {
	if h.events == nil {
		return nil
	}
	actor := ""
	if p, err := auth.PrincipalFromContext(ctx); err == nil {
		actor = p.Subject
	}
	err := h.events.RecordTx(ctx, tx, tenantID.String(), worker.Event{
		Type:         eventType,
		At:           time.Now().UTC(),
		TenantID:     tenantID.String(),
		ResourceName: resourceName,
		ActorSubject: actor,
		Payload:      payload,
	})
	return err
}

// bucketResourceName is the canonical resource string subscribers
// route on. Mirrors the path `tenants/{tenant_id}/buckets/{backend}/{name}`
// the admin RPCs use elsewhere.
func bucketResourceName(tenantID uuid.UUID, backendID, bucketName string) string {
	return fmt.Sprintf("tenants/%s/buckets/%s/%s", tenantID, backendID, bucketName)
}

// authorize evaluates Cedar against the Bucket resource. The Bucket entity
// is anchored under StorageBackend, so the engine sees both the backend
// and the bucket attributes.
func (h *Handler) authorize(ctx context.Context, action cedar.Action, backendID, bucketName string, ownerTenantID uuid.UUID) error {
	_, err := apiutil.Authorize(ctx, h.policy, action, &cedar.Resource{
		BackendID:     backendID,
		BucketName:    bucketName,
		OwnerTenantID: ownerTenantID,
	})
	return err
}

// authorizeStored authorizes action on the bucket as it is stored: with its
// owner, which a policy may decide on. Every bucket has one (ADR-0032), so
// none of these asks Cedar about a bucket with no owner any more. It returns
// the stored bucket, which op then decides on.
func (h *Handler) authorizeStored(ctx context.Context, op string, action cedar.Action, backendID, bucketName string) (admindomain.Bucket, error) {
	b, err := h.repo.Get(ctx, backendID, bucketName)
	if err != nil {
		return admindomain.Bucket{}, h.answer(op, backendID, bucketName, err)
	}
	return b, h.authorize(ctx, action, backendID, bucketName, b.OwnerTenantID)
}

// answer maps err for the caller of op on the bucket and logs it by what it
// is: a server fault at error, a refusal the caller can act on at warn.
func (h *Handler) answer(op, backendID, bucketName string, err error) error {
	mapped := apiutil.MapError(err)
	code := connect.CodeOf(mapped)
	fields := []zap.Field{
		zap.String("op", op), zap.String("backend_id", backendID), zap.String("bucket_name", bucketName),
		zap.String("code", code.String()), zap.Error(err),
	}
	if apiutil.ServerFault(code) {
		h.log.Error("bucket operation failed", fields...)
	} else {
		h.log.Warn("bucket operation refused", fields...)
	}
	return mapped
}

// readBack is the bucket as op's write left it, which it logs as changed.
func (h *Handler) readBack(ctx context.Context, op, backendID, bucketName string) (*admindomain.Bucket, error) {
	got, err := h.repo.Get(ctx, backendID, bucketName)
	if err != nil {
		return nil, h.answer(op, backendID, bucketName, fmt.Errorf("read back: %w", err))
	}
	h.changed(ctx, op, got)
	return &got, nil
}

// changed logs that op changed bucket b: under which owner, at which
// version, and who changed it.
func (h *Handler) changed(ctx context.Context, op string, b admindomain.Bucket, extra ...zap.Field) {
	h.log.Info("bucket changed", append([]zap.Field{
		zap.String("op", op),
		zap.String("tenant_id", b.OwnerTenantID.String()),
		zap.String("backend_id", b.BackendID),
		zap.String("bucket_name", b.BucketName),
		zap.Int64("resource_version", b.ResourceVersion),
		zap.String("actor", grantedBy(ctx)),
	}, extra...)...)
}

// ─── Create ─────────────────────────────────────────────────────────────────

type CreateBucketInput struct {
	Bucket             admindomain.Bucket
	ProvisionOnBackend bool
}

func (h *Handler) CreateBucket(ctx context.Context, in CreateBucketInput) (*admindomain.Bucket, error) {
	// platform.tenant-provisioner too (ADR-0011): a consumer's tenant is
	// unusable until its bucket exists, and provisioning has to run without a
	// human. Creating a bucket only adds a destination — the role carries no
	// authority to reconfigure or remove one (see Update/Delete/Configure*
	// below, which stay bucket-admin), and none at all over its contents.
	if err := apiutil.RequireAnyRole(ctx,
		apiutil.RolePlatformAdmin, apiutil.RoleBucketAdmin, apiutil.RoleTenantProvisioner); err != nil {
		return nil, err
	}
	b := in.Bucket
	if err := validateNew(b); err != nil {
		return nil, h.answer(opCreate, b.BackendID, b.BucketName, err)
	}
	if err := h.authorize(ctx, cedar.ActionManageBucket, b.BackendID, b.BucketName, b.OwnerTenantID); err != nil {
		return nil, err
	}
	if err := h.admitCreate(ctx, in); err != nil {
		return nil, h.answer(opCreate, b.BackendID, b.BucketName, err)
	}
	got, err := h.createRow(ctx, provisioned(b, in.ProvisionOnBackend))
	if err != nil {
		// The repo types what it can: a duplicate is ErrAlreadyExists, an
		// unregistered backend or a live reference is ErrConflict. The central
		// registry (ADR-0002) turns those into AlreadyExists and
		// FailedPrecondition respectively.
		return nil, h.answer(opCreate, b.BackendID, b.BucketName, err)
	}
	h.changed(ctx, opCreate, got, zap.String("provision_state", got.ProvisionState))
	return &got, nil
}

// validateNew refuses a new bucket with no backend, name or owner, or with
// constraints no upload could satisfy.
func validateNew(b admindomain.Bucket) error {
	if b.BackendID == "" || b.BucketName == "" {
		return connect.NewError(connect.CodeInvalidArgument, "backend_id and bucket_name required")
	}
	// Every bucket has an owner (ADR-0032); a pool for many tenants is the
	// platform tenant's, and they reach it through grants.
	if b.OwnerTenantID == uuid.Nil() {
		return admindomain.ErrBucketOwnerRequired
	}
	// The data plane enforces these on every upload; constraints no upload
	// could satisfy are refused here rather than discovered there.
	if err := b.Constraints.Validate(); err != nil {
		return rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("constraints: %w", err))
	}
	return nil
}

// admitCreate refuses a bucket CreateBucket may not write: public settings
// the backend cannot serve, a backend that is unusable or undeclared, or a
// bucket Paladin should not take.
func (h *Handler) admitCreate(ctx context.Context, in CreateBucketInput) error {
	if err := h.checkPublicBucket(ctx, in); err != nil {
		return err
	}
	if err := h.usableBackend(ctx, in.Bucket.BackendID); err != nil {
		return err
	}
	if h.configured != nil && !h.configured[in.Bucket.BackendID] {
		return rpcerr.WithReason(rpcerr.New(connect.CodeFailedPrecondition, fmt.Errorf(
			"backend %q is not declared in storage.backends; the data plane and the worker "+
				"build their storage clients from the configuration only, so a bucket on it "+
				"could not be provisioned or reached — declare the backend there first", in.Bucket.BackendID)), commonv1.ErrorReason_ERROR_REASON_BACKEND_NOT_CONFIGURED)
	}
	return h.checkOwnership(ctx, in.Bucket.BackendID, in.Bucket.BucketName, in.ProvisionOnBackend)
}

// usableBackend refuses binding a bucket to an unknown or disabled backend
// (feature 002). The object-path resolver gate covers reads/writes; creating
// a bucket is the one admin-plane op that does not go through that resolver,
// so it gets its own check before the row is persisted.
func (h *Handler) usableBackend(ctx context.Context, backendID string) error {
	switch enabled, err := h.repo.BackendEnabled(ctx, backendID); {
	case errors.Is(err, admindomain.ErrNotFound):
		return rpcerr.WithReason(connect.Errorf(connect.CodeFailedPrecondition, "backend %q does not exist", backendID), commonv1.ErrorReason_ERROR_REASON_BACKEND_NOT_FOUND)
	case err != nil:
		return connect.NewError(connect.CodeInternal, err.Error()).WithCause(err)
	case !enabled:
		return rpcerr.WithReason(connect.Errorf(connect.CodeFailedPrecondition, "backend %q is disabled", backendID), commonv1.ErrorReason_ERROR_REASON_BACKEND_DISABLED)
	}
	return nil
}

// provisioned is b as it is written. Outbox model: the DB row is the source
// of truth. When the caller asked us to create the physical bucket too, the
// row is 'pending' and the reconciler worker drives the backend CreateBucket
// — that way a DB-write failure can never leave an orphan in S3, and a
// backend-side failure is observable on the row instead of being lost to a
// 5xx that never made it to the client. A bucket the operator adopts (binding
// a pre-existing one) is immediately authoritative: 'ready'.
//
// Paladin creates a bucket it provisions — checkOwnership saw the backend
// without it — so that bucket is Paladin's to delete there. checkOwnership
// also refused before here when no provisioner is wired.
func provisioned(b admindomain.Bucket, provision bool) admindomain.Bucket {
	b.CreatedOnBackend = provision
	b.ProvisionState = admindomain.BucketProvisionStateReady
	if provision {
		b.ProvisionState = admindomain.BucketProvisionStatePending
	}
	return b
}

// createRow writes b and paladin.bucket.created in one tx (ADR-0003). The
// event needs the stored row (owner tenant_id, provision_state), so GetTx
// reads it back on the same tx; that row is the answer.
func (h *Handler) createRow(ctx context.Context, b admindomain.Bucket) (admindomain.Bucket, error) {
	var got admindomain.Bucket
	err := h.repo.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if e := h.repo.CreateTx(ctx, tx, b); e != nil {
			return e
		}
		var e error
		got, e = h.repo.GetTx(ctx, tx, b.BackendID, b.BucketName)
		if e != nil {
			return e
		}
		return h.dispatchEventTx(ctx, tx, got.OwnerTenantID, EventBucketCreated,
			bucketResourceName(got.OwnerTenantID, got.BackendID, got.BucketName),
			map[string]any{
				"tenant_id":       got.OwnerTenantID.String(),
				"backend_id":      got.BackendID,
				"bucket_name":     got.BucketName,
				"region":          got.Region,
				"provision_state": string(got.ProvisionState),
			})
	})
	return got, err
}

// EnsureBucket idempotently ensures a bucket row exists for a caller that a
// higher layer has ALREADY authorized. Unlike CreateBucket there is NO role
// gate and NO Cedar check here — the DATA-plane StorageBootstrapService gates
// on the EnsureTenantStorage Cedar action before calling this, and that action
// IS the authorization. Do NOT mount this behind a surface that has not
// already authorized the caller.
//
// It reuses CreateBucket's exact repo + provision-state + outbox/event path,
// so a bucket self-provisioned this way is indistinguishable from one an admin
// created. in.Bucket.OwnerTenantID is the caller's tenant: a missing bucket is
// created owned by it, and an existing one is taken only when that tenant owns
// it or holds a grant on it — ErrBucketNotGranted otherwise (ADR-0032).
// Returns created=false when the bucket already existed (a no-op),
// created=true when a new row was written.
func (h *Handler) EnsureBucket(ctx context.Context, in CreateBucketInput) (*admindomain.Bucket, bool, error) {
	if _, err := auth.PrincipalFromContext(ctx); err != nil {
		return nil, false, connect.NewError(connect.CodeUnauthenticated, err.Error()).WithCause(err)
	}
	b := in.Bucket
	if err := validateEnsure(b); err != nil {
		return nil, false, h.answer(opEnsure, b.BackendID, b.BucketName, err)
	}
	// Fast idempotent path: an existing row the tenant may bind to is a success
	// no-op. This also keeps the common "already provisioned" startup call off
	// the write path. One it may not bind to is refused here, by name, rather
	// than by the binding trigger on the collection that follows.
	existing, err := h.repo.Get(ctx, b.BackendID, b.BucketName)
	if !errors.Is(err, admindomain.ErrNotFound) {
		return h.ensured(ctx, b, existing, err)
	}
	// Refuse binding to an unknown/disabled backend — same guard CreateBucket
	// uses (feature 002); a tenant must not create backends. A tenant creates
	// its shared bucket; it never takes one that exists — that would hand it a
	// bucket it does not own — nor Paladin's own.
	if err := h.admitEnsure(ctx, in); err != nil {
		return nil, false, h.answer(opEnsure, b.BackendID, b.BucketName, err)
	}
	got, err := h.createRow(ctx, provisioned(b, in.ProvisionOnBackend))
	if err == nil {
		h.changed(ctx, opEnsure, got, zap.String("provision_state", got.ProvisionState))
		return &got, true, nil
	}
	// Lost a race to a concurrent create (unique violation →
	// ErrAlreadyExists): the bucket now exists, so honour idempotency and
	// report it existing.
	//
	// This sentinel moved when the duplicate stopped being ErrConflict.
	// Matching the old one here would have kept compiling and quietly
	// broken the race path — the branch that exists precisely because it
	// is hard to reach on purpose.
	if errors.Is(err, admindomain.ErrAlreadyExists) {
		if existing, gerr := h.repo.Get(ctx, b.BackendID, b.BucketName); gerr == nil {
			return h.ensured(ctx, b, existing, nil)
		}
	}
	return nil, false, h.answer(opEnsure, b.BackendID, b.BucketName, err)
}

// validateEnsure is validateNew for a self-provisioned bucket, which is never
// public: self-service carries no ConfigurePublicRead check (ADR-0027).
func validateEnsure(b admindomain.Bucket) error {
	if err := validateNew(b); err != nil {
		return err
	}
	if b.PublicRead || b.PublicBaseURL != "" {
		return publicread.Rulef("a public bucket is created through CreateBucket only")
	}
	return nil
}

// admitEnsure refuses a bucket EnsureBucket may not write: one on an
// unusable backend, or one Paladin should not take.
func (h *Handler) admitEnsure(ctx context.Context, in CreateBucketInput) error {
	if err := h.usableBackend(ctx, in.Bucket.BackendID); err != nil {
		return err
	}
	return h.checkOwnership(ctx, in.Bucket.BackendID, in.Bucket.BucketName, in.ProvisionOnBackend)
}

// ensured answers EnsureBucket for want with the bucket that exists —
// readErr is how reading it went — when want's owner may bind to it.
func (h *Handler) ensured(ctx context.Context, want, existing admindomain.Bucket, readErr error) (*admindomain.Bucket, bool, error) {
	if readErr == nil {
		readErr = h.mayBind(ctx, existing, want.OwnerTenantID)
	}
	if readErr != nil {
		return nil, false, h.answer(opEnsure, want.BackendID, want.BucketName, readErr)
	}
	return &existing, false, nil
}

// mayBind refuses a tenant that neither owns the bucket nor holds a grant.
func (h *Handler) mayBind(ctx context.Context, b admindomain.Bucket, tenant uuid.UUID) error {
	if b.OwnerTenantID == tenant {
		return nil
	}
	if h.grants == nil {
		return admindomain.ErrBucketNotGranted
	}
	ok, err := h.grants.MayBind(ctx, b.BackendID, b.BucketName, tenant)
	if err != nil {
		return err
	}
	if !ok {
		return admindomain.ErrBucketNotGranted
	}
	return nil
}

// ─── Read ───────────────────────────────────────────────────────────────────

func (h *Handler) GetBucket(ctx context.Context, backendID, bucketName string) (*admindomain.Bucket, error) {
	// A provisioner reads before it creates — that read is what makes adopting
	// an existing bucket a no-op instead of a conflict. It falls into the
	// redacted branch below with tenant admins, so it never sees policy text.
	if err := apiutil.RequireAnyRole(ctx,
		apiutil.RolePlatformAdmin, apiutil.RoleBucketAdmin, apiutil.RoleTenantAdmin,
		apiutil.RoleTenantProvisioner); err != nil {
		return nil, err
	}
	b, err := h.repo.Get(ctx, backendID, bucketName)
	if err != nil {
		return nil, h.answer(opGet, backendID, bucketName, err)
	}
	// Cedar runs after the read so the engine sees authoritative ownership.
	if err := h.authorize(ctx, cedar.ActionReadBucket, b.BackendID, b.BucketName, b.OwnerTenantID); err != nil {
		return nil, err
	}
	if !apiutil.HasRole(ctx, apiutil.RolePlatformAdmin) && !apiutil.HasRole(ctx, apiutil.RoleBucketAdmin) {
		// Non-bucket-admins (i.e. tenant admins) get a redacted view: no
		// cedar_policy text, no replication target details. Avoids leaking
		// other tenants' policy graph.
		b.CedarPolicy = ""
		b.Replication.DestinationBucket = ""
	}
	return &b, nil
}

func (h *Handler) ListBuckets(ctx context.Context, args admindomain.ListBucketsArgs) ([]admindomain.Bucket, string, error) {
	if err := apiutil.RequireAnyRole(ctx,
		apiutil.RolePlatformAdmin, apiutil.RoleBucketAdmin, apiutil.RoleTenantAdmin); err != nil {
		return nil, "", err
	}
	if err := h.authorize(ctx, cedar.ActionReadBucket, args.BackendID, "", uuid.Nil()); err != nil {
		return nil, "", err
	}
	if args.UsedByTenantID != nil {
		// What makes a shared bucket a tenant's — its default binding and its
		// collections — is row-level scoped to that tenant. Read as it, or the
		// filter sees only the caller's own rows and quietly lists owned
		// buckets alone. Acting for another tenant is a platform admin's.
		caller, _, err := apiutil.CallerContext(ctx)
		if err != nil {
			return nil, "", err
		}
		if *args.UsedByTenantID != caller && !apiutil.HasRole(ctx, apiutil.RolePlatformAdmin) {
			return nil, "", connect.NewError(connect.CodePermissionDenied,
				"cannot list the buckets another tenant uses")
		}
		ctx = auth.WithActingTenant(ctx, *args.UsedByTenantID)
	}
	page, next, err := celpkg.FillPage(h.cel, celpkg.PhysicalBucketSchema, args.Filter, args.PageSize, admindomain.BucketCursor(args.AfterBackend, args.AfterName),
		func(size int32, after string) ([]admindomain.Bucket, string, error) {
			args.PageSize = size
			args.AfterBackend, args.AfterName = admindomain.SplitBucketCursor(after)
			return h.repo.List(ctx, args)
		}, bucketRow)
	if err != nil {
		return nil, "", h.answer(opList, args.BackendID, "", err)
	}
	return page, next, nil
}

// bucketRow projects a Bucket onto the variables PhysicalBucketSchema declares.
func bucketRow(b admindomain.Bucket) map[string]any {
	owner := ""
	if b.OwnerTenantID != uuid.Nil() {
		owner = b.OwnerTenantID.String()
	}
	return map[string]any{
		"bucket_id":           b.BucketName,
		"backend_id":          b.BackendID,
		"display_name":        b.DisplayName,
		"versioning_enabled":  b.Versioning.Enabled,
		"object_lock_enabled": b.ObjectLock.Enabled,
		"replication_enabled": b.Replication.Enabled,
		"owner_tenant_id":     owner,
		"created_at":          b.CreatedAt,
		// Must stay identical to the SQL in ListBucketsV2's `search_like`
		// clause. They are two spellings of one definition, and the pushdown
		// contract — narrow only, never drop a row CEL accepts — holds only
		// while they agree. TestSearchFieldMatchesSQLDefinition pins them.
		// Includes the backend id: the command palette matches on it, and a
		// bucket is as often identified by where it lives as by its own name.
		"search": celpkg.SearchText(b.BucketName, b.DisplayName, b.BackendID),
	}
}

func (h *Handler) ListAccessibleBuckets(ctx context.Context, tenantID uuid.UUID, pageSize int32, afterBackend, afterName string) ([]admindomain.Bucket, string, error) {
	caller, _, err := apiutil.CallerContext(ctx)
	if err != nil {
		return nil, "", err
	}
	if !apiutil.HasRole(ctx, apiutil.RolePlatformAdmin) && tenantID != caller {
		return nil, "", connect.NewError(connect.CodePermissionDenied,
			"cannot enumerate accessible buckets for another tenant")
	}
	if err := h.authorize(ctx, cedar.ActionReadBucket, "", "", tenantID); err != nil {
		return nil, "", err
	}
	page, next, err := h.repo.ListAccessible(ctx, tenantID, pageSize, afterBackend, afterName)
	if err != nil {
		return nil, "", h.answer(opListAccessible, "", "", err)
	}
	return page, next, nil
}

// ─── Update ─────────────────────────────────────────────────────────────────

type UpdateBucketInput struct {
	Bucket          admindomain.Bucket
	ExpectedVersion int64
	UpdateMask      []string
}

func (h *Handler) UpdateBucket(ctx context.Context, in UpdateBucketInput) (*admindomain.Bucket, error) {
	if err := apiutil.RequireAnyRole(ctx, apiutil.RolePlatformAdmin, apiutil.RoleBucketAdmin); err != nil {
		return nil, err
	}
	// Authorized against the bucket as stored, and — when the owner moves —
	// against the new owner too: a policy on either tenant has a say.
	stored, err := h.authorizeStored(ctx, opUpdate, cedar.ActionManageBucket, in.Bucket.BackendID, in.Bucket.BucketName)
	if err != nil {
		return nil, err
	}
	ownerMoves, err := h.ownerMoves(ctx, in, stored)
	if err != nil {
		return nil, h.answer(opUpdate, in.Bucket.BackendID, in.Bucket.BucketName, err)
	}
	got, err := h.updateRow(ctx, in, stored, ownerMoves)
	if err != nil {
		return nil, h.answer(opUpdate, in.Bucket.BackendID, in.Bucket.BucketName, err)
	}
	h.changed(ctx, opUpdate, got, zap.Strings("update_mask", in.UpdateMask),
		zap.String("previous_tenant_id", stored.OwnerTenantID.String()))
	return &got, nil
}

// ownerMoves reports whether in moves the stored bucket to another owner,
// refusing a move to no owner, one the new owner's policy denies, and one the
// handler cannot record a grant for.
func (h *Handler) ownerMoves(ctx context.Context, in UpdateBucketInput, stored admindomain.Bucket) (bool, error) {
	if !slices.Contains(in.UpdateMask, MaskOwnerTenantID) {
		return false, nil
	}
	if in.Bucket.OwnerTenantID == uuid.Nil() {
		return false, admindomain.ErrBucketOwnerRequired
	}
	if err := h.authorize(ctx, cedar.ActionManageBucket, in.Bucket.BackendID, in.Bucket.BucketName, in.Bucket.OwnerTenantID); err != nil {
		return false, err
	}
	moves := in.Bucket.OwnerTenantID != stored.OwnerTenantID
	if moves && h.grants == nil {
		return false, connect.NewError(connect.CodeUnavailable, "bucket grants not wired")
	}
	return moves, nil
}

// updateRow writes in and paladin.bucket.updated in one tx (ADR-0003). GetTx
// reads the post-update row back on the same tx (resource_version, owner);
// that row is the answer.
func (h *Handler) updateRow(ctx context.Context, in UpdateBucketInput, stored admindomain.Bucket, ownerMoves bool) (admindomain.Bucket, error) {
	var got admindomain.Bucket
	err := h.repo.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if e := h.repo.UpdateBasicTx(ctx, tx, in.Bucket, in.ExpectedVersion, in.UpdateMask); e != nil {
			return e
		}
		// The previous owner keeps what it had: its collections stay bound,
		// through a grant the new owner may revoke once they are gone.
		if ownerMoves {
			if _, e := h.grants.GrantTx(ctx, tx, in.Bucket.BackendID, in.Bucket.BucketName,
				stored.OwnerTenantID, grantedBy(ctx)); e != nil {
				return e
			}
		}
		var e error
		got, e = h.repo.GetTx(ctx, tx, in.Bucket.BackendID, in.Bucket.BucketName)
		if e != nil {
			return e
		}
		return h.dispatchEventTx(ctx, tx, got.OwnerTenantID, EventBucketUpdated,
			bucketResourceName(got.OwnerTenantID, got.BackendID, got.BucketName),
			map[string]any{
				"tenant_id":        got.OwnerTenantID.String(),
				"backend_id":       got.BackendID,
				"bucket_name":      got.BucketName,
				"resource_version": got.ResourceVersion,
				// We don't ship UpdateMask: the field-mask is a connect-shim
				// concern and downstream consumers can diff against their
				// cached snapshot if they care which scalar moved.
			})
	})
	return got, err
}

// ─── Single-purpose setters ─────────────────────────────────────────────────

func (h *Handler) SetPolicy(ctx context.Context, backendID, bucketName, policy string, expectedVersion int64) (*admindomain.Bucket, error) {
	if err := apiutil.RequireAnyRole(ctx, apiutil.RolePlatformAdmin, apiutil.RoleBucketAdmin); err != nil {
		return nil, err
	}
	if _, err := h.authorizeStored(ctx, opSetPolicy, cedar.ActionConfigureBucketPolicy, backendID, bucketName); err != nil {
		return nil, err
	}
	if err := h.repo.SetPolicy(ctx, backendID, bucketName, policy, expectedVersion); err != nil {
		return nil, h.answer(opSetPolicy, backendID, bucketName, err)
	}
	return h.readBack(ctx, opSetPolicy, backendID, bucketName)
}

// ErrLifecycleTransition refuses a lifecycle rule that transitions objects
// to another storage class: no backend Paladin supports has storage classes
// to move them to, so the rule would be stored and never applied.
var ErrLifecycleTransition = errors.New("lifecycle transitions are not supported: no storage backend offers storage classes to transition to; use an expiration")

func (h *Handler) SetLifecycleRules(ctx context.Context, backendID, bucketName string, rules []admindomain.LifecycleRule, expectedVersion int64) (*admindomain.Bucket, error) {
	if err := apiutil.RequireAnyRole(ctx, apiutil.RolePlatformAdmin, apiutil.RoleBucketAdmin); err != nil {
		return nil, err
	}
	stored, err := h.authorizeStored(ctx, opSetLifecycle, cedar.ActionConfigureLifecycle, backendID, bucketName)
	if err != nil {
		return nil, err
	}
	if err := validateLifecycle(stored, rules); err != nil {
		return nil, h.answer(opSetLifecycle, backendID, bucketName, err)
	}
	if err := h.repo.SetLifecycle(ctx, backendID, bucketName, rules, expectedVersion); err != nil {
		return nil, h.answer(opSetLifecycle, backendID, bucketName, err)
	}
	return h.readBack(ctx, opSetLifecycle, backendID, bucketName)
}

// validateLifecycle refuses rules the lifecycle worker could not apply to
// the stored bucket. Every rule's CEL match is validated upfront so a typo is
// rejected at write time, not silently swallowed by the lifecycle worker hours
// later. Empty match = "always match" (worker contract).
func validateLifecycle(stored admindomain.Bucket, rules []admindomain.LifecycleRule) error {
	for i, r := range rules {
		if err := celpkg.Validate(celpkg.ObjectSchema, r.Match); err != nil {
			return rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("rule[%d] (id=%q): %w", i, r.ID, err))
		}
		if r.Transition != nil {
			return rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("rule[%d] (id=%q): %w", i, r.ID, ErrLifecycleTransition))
		}
		if err := validateNoncurrentExpiration(r.NoncurrentExpiration); err != nil {
			return rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("rule[%d] (id=%q): %w", i, r.ID, err))
		}
	}
	return refuseLifecycleOnPublic(stored, rules)
}

// ErrNoncurrentAfter and ErrNoncurrentKeepNewest refuse a noncurrent
// expiration the worker could not apply as written.
var (
	ErrNoncurrentAfter      = errors.New("noncurrent_expiration.after must be positive")
	ErrNoncurrentKeepNewest = fmt.Errorf("noncurrent_expiration.keep_newest must be at most %d", admindomain.MaxNoncurrentKeepNewest)
)

// validateNoncurrentExpiration refuses a rule with no age to count, or one
// keeping more versions than the bound. Versioning need not be on: versions
// written while it was keep their bytes after it is turned off, and the rule
// expires them.
func validateNoncurrentExpiration(n *admindomain.LifecycleNoncurrentExpiration) error {
	switch {
	case n == nil:
		return nil
	case n.After <= 0:
		return ErrNoncurrentAfter
	case n.KeepNewest > admindomain.MaxNoncurrentKeepNewest:
		return ErrNoncurrentKeepNewest
	}
	return nil
}

func (h *Handler) SetObjectLock(ctx context.Context, backendID, bucketName string, lock admindomain.ObjectLockConfig, expectedVersion int64) (*admindomain.Bucket, error) {
	if err := apiutil.RequireAnyRole(ctx, apiutil.RolePlatformAdmin, apiutil.RoleBucketAdmin); err != nil {
		return nil, err
	}
	stored, err := h.authorizeStored(ctx, opSetObjectLock, cedar.ActionConfigureLock, backendID, bucketName)
	if err != nil {
		return nil, err
	}
	// Object lock attaches retention to a VERSION, so a bucket without
	// versioning has nothing to attach it to: every SetObjectRetention would
	// fail on "no current version" while the bucket reported object lock as
	// enabled. S3 has the same precondition, for the same reason.
	if lock.Enabled && !stored.Versioning.Enabled {
		return nil, h.answer(opSetObjectLock, backendID, bucketName, rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition,
			"object lock requires versioning; enable versioning on the bucket first"), commonv1.ErrorReason_ERROR_REASON_OBJECT_LOCK_NEEDS_VERSIONING))
	}
	if err := h.repo.SetObjectLock(ctx, backendID, bucketName, lock, expectedVersion); err != nil {
		return nil, h.answer(opSetObjectLock, backendID, bucketName, err)
	}
	return h.readBack(ctx, opSetObjectLock, backendID, bucketName)
}

func (h *Handler) SetVersioning(ctx context.Context, backendID, bucketName string, v admindomain.BucketVersioning, expectedVersion int64) (*admindomain.Bucket, error) {
	if err := apiutil.RequireAnyRole(ctx, apiutil.RolePlatformAdmin, apiutil.RoleBucketAdmin); err != nil {
		return nil, err
	}
	stored, err := h.authorizeStored(ctx, opSetVersioning, cedar.ActionConfigureVersioning, backendID, bucketName)
	if err != nil {
		return nil, err
	}
	// The other half of the same precondition. Turning versioning off under a
	// lock-enabled bucket would strand every existing retention: the rows
	// stay, the trigger keeps enforcing them, and nothing can create the
	// version a future lock would need. Refusing here means the operator has
	// to disable object lock first, which is the decision they are actually
	// making.
	if !v.Enabled && stored.ObjectLock.Enabled {
		return nil, h.answer(opSetVersioning, backendID, bucketName, rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition,
			"cannot disable versioning while object lock is enabled; disable object lock first"), commonv1.ErrorReason_ERROR_REASON_OBJECT_LOCK_NEEDS_VERSIONING))
	}
	if err := h.repo.SetVersioning(ctx, backendID, bucketName, v, expectedVersion); err != nil {
		return nil, h.answer(opSetVersioning, backendID, bucketName, err)
	}
	return h.readBack(ctx, opSetVersioning, backendID, bucketName)
}

func (h *Handler) SetReplication(ctx context.Context, backendID, bucketName string, r admindomain.BucketReplication, expectedVersion int64) (*admindomain.Bucket, error) {
	if err := apiutil.RequireAnyRole(ctx, apiutil.RolePlatformAdmin, apiutil.RoleBucketAdmin); err != nil {
		return nil, err
	}
	if _, err := h.authorizeStored(ctx, opSetReplication, cedar.ActionConfigureReplication, backendID, bucketName); err != nil {
		return nil, err
	}
	// The worker refuses to replicate a bucket whose filter does not compile;
	// refusing it here says so to the caller instead of in a worker's log.
	if err := celpkg.Validate(celpkg.ObjectSchema, r.Filter); err != nil {
		return nil, h.answer(opSetReplication, backendID, bucketName,
			rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("replication filter: %w", err)))
	}
	// Into itself, the worker copies each object onto its own key, and a copy
	// that does not match is deleted: the source's bytes with it.
	if r.DestinationBucket == fmt.Sprintf(bucketNameFormat, backendID, bucketName) {
		return nil, h.answer(opSetReplication, backendID, bucketName,
			rpcerr.New(connect.CodeInvalidArgument, errReplicationIntoItself))
	}
	if err := h.repo.SetReplication(ctx, backendID, bucketName, r, expectedVersion); err != nil {
		return nil, h.answer(opSetReplication, backendID, bucketName, err)
	}
	return h.readBack(ctx, opSetReplication, backendID, bucketName)
}

// ─── Delete ─────────────────────────────────────────────────────────────────

type DeleteBucketInput struct {
	BackendID       string
	BucketName      string
	ExpectedVersion int64
	DeleteOnBackend bool
}

// heldBy renders the non-empty reference counts as "2 collections, 1
// tenant_default_bindings", or "" when nothing holds the bucket. Relation
// names are the table names on purpose: they are what the constraint error
// would have said, what the operator can query, and what stays true when the
// API's vocabulary and the schema's drift apart. Storage migrations are left
// to migrationHold, which says what to do about them.
func heldBy(refs []admindomain.BucketReference) string {
	var parts []string
	for _, r := range refs {
		if r.Count > 0 && r.Relation != admindomain.RelationTenantStorageMigration {
			parts = append(parts, fmt.Sprintf("%d %s", r.Count, admindomain.RelationNoun(r.Relation)))
		}
	}
	return strings.Join(parts, ", ")
}

// migrationHold is the refusal of a delete of bucket while storage migrations
// the worker still drives hold it — their states, the way out, and whatever
// else holds it — or nil when none does.
func migrationHold(bucket string, refs []admindomain.BucketReference) error {
	for _, r := range refs {
		if r.Relation == admindomain.RelationTenantStorageMigration && r.Count > 0 {
			return &admindomain.StorageMigrationHoldError{Bucket: bucket, States: r.States, Others: heldBy(refs)}
		}
	}
	return nil
}

func (h *Handler) DeleteBucket(ctx context.Context, in DeleteBucketInput) error {
	if err := apiutil.RequireAnyRole(ctx, apiutil.RolePlatformAdmin, apiutil.RoleBucketAdmin); err != nil {
		return err
	}
	stored, err := h.authorizeStored(ctx, opDelete, cedar.ActionManageBucket, in.BackendID, in.BucketName)
	if err != nil {
		return err
	}
	if err := h.deletable(ctx, in, stored); err != nil {
		return h.answer(opDelete, in.BackendID, in.BucketName, err)
	}
	// Outbox model for deletes (mirrors CreateBucket): the row stays in
	// place flipped to 'deleting', and the bucket-reconciler worker
	// drives the physical s3.DeleteBucket then the actual row removal.
	// That avoids the same orphan window the create path used to have.
	//
	// When the operator opts out of backend deletion — S3 cleanup is their
	// problem — the row is deleted right away instead. Faster, and it avoids
	// parking dev/test rows in a 'deleting' loop the worker can never resolve
	// (no S3 → always transient).
	//
	// Outbox mode fires a `.deleting` (not `.deleted`) event because the
	// bucket isn't actually gone yet — the reconciler worker drives the
	// physical S3 DeleteBucket and only THEN does the row disappear.
	// Subscribers that want the terminal state can listen for `.deleted`
	// once the worker emits it (BACKLOG — reconciler doesn't yet emit
	// per-row events on completion). The write and its event commit in one
	// tx (ADR-0003); the event's owner is the one the bucket was authorized
	// with.
	write, eventType, mode := h.repo.DeleteTx, EventBucketDeleted, deleteModeImmediate
	if in.DeleteOnBackend {
		write, eventType, mode = h.repo.MarkDeletingTx, EventBucketDeleting, deleteModeOutbox
	}
	if err := h.repo.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if e := write(ctx, tx, in.BackendID, in.BucketName, in.ExpectedVersion); e != nil {
			return e
		}
		return h.dispatchEventTx(ctx, tx, stored.OwnerTenantID, eventType,
			bucketResourceName(stored.OwnerTenantID, stored.BackendID, stored.BucketName),
			map[string]any{
				"tenant_id":   stored.OwnerTenantID.String(),
				"backend_id":  stored.BackendID,
				"bucket_name": stored.BucketName,
				"mode":        mode,
			})
	}); err != nil {
		return h.answer(opDelete, in.BackendID, in.BucketName, err)
	}
	h.changed(ctx, opDelete, stored, zap.String("mode", mode))
	return nil
}

// The mode a delete event names: the row removed at once, or marked for the
// reconciler to remove after the backend's bucket.
const (
	deleteModeImmediate = "immediate"
	deleteModeOutbox    = "outbox"
)

// deletable refuses a delete of the stored bucket while anything holds it, or
// a delete on the backend of one Paladin did not create there.
func (h *Handler) deletable(ctx context.Context, in DeleteBucketInput, stored admindomain.Bucket) error {
	// Refuse while anything still holds this bucket under ON DELETE RESTRICT.
	// Without the check the only thing standing in the way is the foreign key
	// itself, and a foreign key is not an API contract: the caller got
	// CodeInternal with a raw "violates foreign key constraint ... (SQLSTATE
	// 23503)" string. The outbox path got further still — MarkDeleting is an
	// UPDATE, so no constraint objects, and the state commits; the reconciler
	// then retries a row delete that can never land.
	//
	// All six relations, not just collections. The first version of this
	// guard counted collections alone, which is the most obvious holder and
	// far from the only one: a bucket with no collections but a tenant
	// default binding sailed past it and produced the very error the guard
	// was added to remove. The list lives in the query and is checked against
	// pg_constraint by an integration test, so adding a seventh relation
	// fails that test instead of quietly reopening this.
	//
	// The count runs cross-tenant deliberately. Buckets are platform-level
	// and nearly every relation holding them is tenant-scoped, so under the
	// RLS pool a tenant-scoped session counts zero and reports a bucket full
	// of another tenant's data as free. Measured, not assumed: as paladin_app
	// with no session tenant the same count returns 0 where the owner sees 1,
	// while the FK check — an internal trigger that does not consult RLS —
	// sees the row either way. The platform.admin / bucket.admin gate in
	// DeleteBucket is what licenses the wider read.
	refs, err := h.repo.CountBucketReferences(
		auth.WithCrossTenantRead(ctx), in.BackendID, in.BucketName, !in.DeleteOnBackend)
	if err != nil {
		return rpcerr.New(connect.CodeInternal, fmt.Errorf("count references to bucket: %w", err))
	}
	if hold := migrationHold(in.BucketName, refs); hold != nil {
		// A migration cannot be removed: the refusal says its state and the
		// way out, as the database's guard does in a race past this count.
		return hold
	}
	if held := heldBy(refs); held != "" {
		return rpcerr.WithReason(connect.Errorf(connect.CodeFailedPrecondition,
			"bucket %q is still referenced by %s; remove those first",
			in.BucketName, held), commonv1.ErrorReason_ERROR_REASON_BUCKET_IN_USE)
	}
	if !in.DeleteOnBackend {
		return nil
	}
	if h.provisioner == nil {
		return connect.NewError(connect.CodeUnavailable, "backend provisioning not wired")
	}
	if !stored.CreatedOnBackend {
		return fmt.Errorf(
			"%w: %q holds data Paladin did not write; delete the row only, and the bucket out of band",
			ErrBucketNotCreatedByPaladin, in.BucketName)
	}
	return nil
}

// ─── helpers ────────────────────────────────────────────────────────────────

// The op each log line of the bucket RPCs names.
const (
	opCreate         = "create"
	opEnsure         = "ensure"
	opGet            = "get"
	opList           = "list"
	opListAccessible = "list accessible"
	opUpdate         = "update"
	opDelete         = "delete"
	opSetPolicy      = "set policy"
	opSetLifecycle   = "set lifecycle"
	opSetObjectLock  = "set object lock"
	opSetVersioning  = "set versioning"
	opSetReplication = "set replication"
	opGrant          = "grant"
	opRevokeGrant    = "revoke grant"
	opListGrants     = "list grants"

	opListFailedReplicas = "list failed replicas"
	opRedriveReplica     = "redrive replica"
	opRedriveReplicas    = "redrive failed replicas"
)

// bucketNameFormat is a Bucket's resource name from its backend and bucket,
// the form replication.destination_bucket names one in.
const bucketNameFormat = "storageBackends/%s/buckets/%s"

// errReplicationIntoItself refuses a bucket as its own replication destination.
var errReplicationIntoItself = errors.New(
	"replication destination is the bucket itself; name another bucket")

// The lifecycle events the bucket RPCs record.
const (
	EventBucketCreated  = "paladin.bucket.created"
	EventBucketUpdated  = "paladin.bucket.updated"
	EventBucketDeleted  = "paladin.bucket.deleted"
	EventBucketDeleting = "paladin.bucket.deleting"
)
