// Package tenant implements the TenantService business logic.
//
// Tenant creation is an admin-only operation. The AdminBucket action (with an
// empty collection) is reused as the "administrative" guard for tenant writes —
// production deployments can swap this for a dedicated platform-admin role
// check if Cedar gets a separate Tenant action.
package tenanth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"

	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	celpkg "github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// EventProducer is the narrow seam the handler uses to fan out tenant
// lifecycle events to subscribers. Defined here (not imported as
// `worker.Dispatcher`) so tests can stub it without spinning up the
// real outbox + Postgres. nil-safe: when the wiring layer omits the
// producer (e.g. in unit tests, or before the dispatcher is enabled
// in a fresh deployment) the handler logs a debug breadcrumb and
// continues — fan-out is best-effort, never blocks the RPC reply.
//
// Why a method named `Dispatch` and not `Publish` / `Fire`: this is
// the same vocabulary `worker.Dispatcher.Dispatch` uses; matching
// names lets the production wiring pass `*worker.EventRecorder`
// directly with no adapter.
type EventProducer interface {
	// RecordTx records the event on the caller's tx so it commits
	// atomically with the tenant mutation (ADR-0003).
	RecordTx(ctx context.Context, tx pgx.Tx, tenantID string, evt worker.Event) error
}

// Use apiutil.RolePlatformAdmin as the canonical role string ("platform.admin").
// A previous local copy here used the hyphen form which silently failed every
// Cedar permit because the JWT issuer mints dot-form roles.

type Tenant struct {
	TenantID             uuid.UUID
	Slug                 string
	DisplayName          string
	Labels               []byte // JSONB
	InheritedCedarPolicy string
	InheritedPolicyHash  []byte
	ResourceVersion      int64
	CreatedAt            time.Time
	UpdatedAt            time.Time
	// DeletedAt is zero (== time.Time{}) for active tenants. Migration
	// 036 added the underlying column; the soft-delete RPCs populate
	// it; restore clears it back to zero.
	DeletedAt time.Time
	// DefaultBucket is the resource name of the tenant's default (backend,
	// bucket) binding — "storageBackends/{backend_id}/buckets/{bucket_name}"
	// — sourced from tenant_default_bindings on read. Empty when unbound.
	// Populated only by the read paths (Get / GetBySlug / List).
	DefaultBucket string
	// StorageLayout — "shared" or "dedicated" (ADR-0015). Populated on read.
	StorageLayout string
}

type CreateTenantArgs struct {
	TenantID uuid.UUID
	// Slug — human-readable, required, validated by apiutil.ValidateTenantSlug.
	Slug                 string
	DisplayName          string
	Labels               []byte
	InheritedCedarPolicy string
	// DefaultBackendID + DefaultBucketName — required for tenants
	// landing under the canonical-resource-names model. Together they
	// pin the (backend, bucket) where this tenant's objects will live;
	// the repository inserts a corresponding row into
	// `tenant_default_bindings` in the same tx as the tenant insert.
	// Empty strings = no binding (legacy / scripted-bootstrap path).
	DefaultBackendID  string
	DefaultBucketName string
	// StorageLayout — "shared" (default) or "dedicated" (ADR-0015). Settable
	// only at create; empty defaults to "shared".
	StorageLayout string
	// AllowSlugReuse is set by the handler from admin.tenants.reserve_slugs:
	// true lets a slug a trashed or purged tenant held go to a new tenant.
	// The zero value reserves them.
	AllowSlugReuse bool
	// DedicatedBackend is set by the handler (not the client) for a dedicated
	// tenant: the backend its own bucket is provisioned on. The repo derives
	// the bucket name and inserts a pending row + default binding in the
	// create tx; the bucket reconciler provisions it physically.
	DedicatedBackend string
}

type UpdateTenantArgs struct {
	TenantID             uuid.UUID
	ExpectedVersion      int64
	DisplayName          *string
	Labels               []byte
	InheritedCedarPolicy *string
}

// DefaultBinding is a tenant's default (backend, bucket) route for the bare
// collection name shape (ADR-0014 Phase 3 / the schema baseline (001_initial_schema.sql)).
type DefaultBinding struct {
	TenantID uuid.UUID
	// BucketID is the stored reference; BackendName and BucketName are carried
	// alongside it because the resource name the API returns is built from
	// names, and a name made of uuids resolves to nothing a client can use.
	BucketID    uuid.UUID
	BackendName string
	BucketName  string
	SetAt       time.Time
	SetBy       string
}

type Repository interface {
	Create(ctx context.Context, args CreateTenantArgs) (Tenant, error)
	// GetDefaultBinding returns the tenant's default (backend, bucket) route.
	// ErrNotFound when none is set.
	GetDefaultBinding(ctx context.Context, tenantID uuid.UUID) (DefaultBinding, error)
	// SetDefaultBinding upserts the tenant's default route and returns it.
	// ErrDefaultBindingBucketMissing when (backend, bucket) is not a real
	// bucket (the FK rejects it).
	SetDefaultBinding(ctx context.Context, tenantID uuid.UUID, bucket, setBy string) (DefaultBinding, error)
	// ClearDefaultBinding removes the tenant's default route. Idempotent —
	// clearing an absent binding is a no-op success.
	ClearDefaultBinding(ctx context.Context, tenantID uuid.UUID) error
	Get(ctx context.Context, tenantID uuid.UUID) (Tenant, error)
	// GetBySlug looks up a tenant by its kebab-case slug. ErrNotFound
	// when no row matches. Used by handlers accepting the slug-form
	// resource name (`tenants/{tenant_id_or_slug}`) — see
	// apiutil.ParseTenantNameRef.
	GetBySlug(ctx context.Context, slug string) (Tenant, error)
	Update(ctx context.Context, args UpdateTenantArgs) (Tenant, error)
	// SoftDelete sets deleted_at = now() on an active row. Returns
	// ErrAlreadyDeleted when the row is already trashed.
	SoftDelete(ctx context.Context, tenantID uuid.UUID, expectedVersion int64) error
	// Restore clears deleted_at on a trashed row. Returns
	// ErrNotTrashed when the row is currently active.
	Restore(ctx context.Context, tenantID uuid.UUID) (Tenant, error)
	List(ctx context.Context, args ListTenantsArgs) ([]Tenant, string, error)

	// RunInTx + the *Tx mutation variants are the ADR-0003 seam: the
	// handler runs a mutation and its event record on one tx so a crash
	// can't leave a committed change without its event. RunInTx supplies
	// the tx; the *Tx methods run the mutation on it.
	RunInTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error
	CreateTx(ctx context.Context, tx pgx.Tx, args CreateTenantArgs) error
	UpdateTx(ctx context.Context, tx pgx.Tx, args UpdateTenantArgs) (Tenant, error)
	SoftDeleteTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, expectedVersion int64) error
	RestoreTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) (Tenant, error)
	// Purge removes a trashed tenant for good, in one transaction: its
	// capabilities are revoked and its meter, charges and budget erased with
	// the tenant row and everything that cascades from it. A refusal by a
	// locked object is ErrTenantHoldsLockedObjects.
	Purge(ctx context.Context, args PurgeTenantArgs) error
	// PreviewPurge reads, in one snapshot and changing nothing, what Purge
	// would remove with the tenant — up to names of its API tokens and event
	// subscriptions by name, every one of them counted, and its capabilities
	// counted — and what would refuse it.
	PreviewPurge(ctx context.Context, tenantID uuid.UUID, names int) (PurgePreview, error)
	// ListRetiredSlugs is a page of the slugs purges recorded, by slug, after
	// afterSlug; the next token is the page's last slug when the page is full.
	ListRetiredSlugs(ctx context.Context, afterSlug string, pageSize int32) ([]RetiredSlug, string, error)
	// ReleaseSlug forgets a retired slug and returns the tenant that held it.
	// ErrSlugNotRetired when it was not retired.
	ReleaseSlug(ctx context.Context, slug string) (formerTenantID uuid.UUID, err error)

	// StartStorageMigration provisions the tenant's dedicated bucket
	// (provision_state='pending', owned by the tenant) and inserts the
	// tenant_storage_migrations row (state='provisioning') in one transaction
	// (ADR-0015 Phase 3). A tenant whose migration is 'failed' has that row
	// reset to 'provisioning' instead — a retry. ErrStorageMigrationExists
	// when the tenant's migration is in any other state, ErrTenantNotShared
	// when it is no longer shared, ErrTargetBucketUnusable when the dedicated
	// bucket's name is taken by a bucket it may not use. Returns the started
	// migration.
	StartStorageMigration(ctx context.Context, args StartStorageMigrationArgs) (StorageMigration, error)
	// GetStorageMigration returns the tenant's migration status.
	// ErrStorageMigrationNotFound when none was ever started.
	GetStorageMigration(ctx context.Context, tenantID uuid.UUID) (StorageMigration, error)
	// CancelStorageMigration cancels the tenant's migration at
	// expectedVersion, recording reason as its error: under the migration
	// row's lock it moves it to the state migstate.CancelTo names, counting
	// a failure, so a worker step read before it applies nothing. Returns the
	// cancelled migration. ErrStorageMigrationNotFound when none was ever
	// started, ErrVersionMismatch when it is no longer at expectedVersion,
	// ErrStorageMigrationNotCancellable when its state takes no cancel.
	CancelStorageMigration(ctx context.Context, tenantID uuid.UUID, expectedVersion int64, reason string) (StorageMigration, error)
	// TenantSourceBucket returns the (backend, bucket) the tenant's objects
	// physically live in today — the DISTINCT binding across its collections.
	// A shared tenant's keys normally share one bucket; ErrSourceBucketAmbiguous
	// when they span more than one (unsupported in slice 1),
	// ErrNoCollectionsToMigrate when the tenant has none. Public collections
	// are not counted: the migration leaves them in their bucket (ADR-0027).
	TenantSourceBucket(ctx context.Context, tenantID uuid.UUID) (backendID, bucketName string, err error)
}

// StartStorageMigrationArgs is the input for Repository.StartStorageMigration.
type StartStorageMigrationArgs struct {
	TenantID          uuid.UUID
	SourceBackendName string
	SourceBucketName  string
	TargetBackendName string
	TargetBucketName  string
	// CleanupRetentionSeconds is how long the old (shared) copies are kept
	// after the migration completes before the cleanup phase deletes them.
	CleanupRetentionSeconds int64
}

// StorageMigration is a tenant's shared->dedicated copy-job status
// (tenant_storage_migrations row).
type StorageMigration struct {
	TenantID          uuid.UUID
	SourceBackendName string
	SourceBucketName  string
	TargetBackendName string
	TargetBucketName  string
	State             string
	ObjectsTotal      int64
	ObjectsCopied     int64
	Error             string
	// ResourceVersion moves with every change of state, never with a pass's
	// progress: the compare-and-set CancelStorageMigration takes.
	ResourceVersion int64
	// RepointedCollections are the collections a cancel pointed back at the
	// source; set by CancelStorageMigration only, for its log.
	RepointedCollections []string
	// RefusedCollection is the collection the schema last refused to rebind,
	// holding a switch of the tenant's uploads back (a rollback, the
	// worker's or a cancel's); "" when none is refused.
	RefusedCollection string
}

// ErrTenantMigrating is returned by Repository.Purge while the tenant's
// storage migration is one the worker still drives (migstate.HoldsBuckets):
// it holds the tenant's dedicated bucket. In the trash the migration is
// frozen, so the way out is to restore the tenant, cancel the migration (or
// let it finish), and trash the tenant again.
var ErrTenantMigrating = errors.New(
	"tenant has a storage migration in flight; restore the tenant, cancel the migration or let it finish, then trash and purge it")

// ErrStorageMigrationNotCancellable is returned by CancelStorageMigration for
// a migration whose state takes no cancel (migstate.CancelTo): rolling back
// already, failed, or cleaned.
var ErrStorageMigrationNotCancellable = errors.New("storage migration cannot be cancelled in its state")

// ErrStorageMigrationBusy is returned by CancelStorageMigration when the
// migration row stayed held past the lock timeout: a worker's object move,
// or a cleanup's delete, holds it shared for the length of one copy. Nothing
// changed, and the cancel applies once that ends: the handler answers it
// Unavailable, which a client retries. A refusal, not a server fault.
var ErrStorageMigrationBusy error = &busyRefusal{
	msg: "the storage migration is held by an object move or a cleanup delete in flight; retry the cancel",
}

// ErrStorageMigrationRollbackRefused is returned by CancelStorageMigration,
// as a *RollbackRefusedError, when the schema refuses to bind a collection
// back to the source: nothing moved, and the migration records the
// collection (StorageMigration.RefusedCollection).
var ErrStorageMigrationRollbackRefused = errors.New("storage migration cannot roll back")

// rollbackRefusedText is what a refused rollback tells the caller: the
// collection, and the way out.
const rollbackRefusedText = "%v: collection %q cannot be bound to the source bucket again; " +
	"change what refuses it, then cancel again"

// RollbackRefusedError is ErrStorageMigrationRollbackRefused for one
// collection. Its text names the collection alone; the schema's refusal is
// its cause, for the log.
type RollbackRefusedError struct {
	Collection string
	// Cause is the schema's refusal: the log's, never the caller's.
	Cause error
}

// RollbackRefused is the schema refusing, for cause, to bind collection back
// to the source.
func RollbackRefused(collection string, cause error) error {
	return &RollbackRefusedError{Collection: collection, Cause: cause}
}

func (e *RollbackRefusedError) Error() string {
	return fmt.Sprintf(rollbackRefusedText, ErrStorageMigrationRollbackRefused, e.Collection)
}

func (e *RollbackRefusedError) Unwrap() []error {
	return []error{ErrStorageMigrationRollbackRefused, e.Cause}
}

// busyRefusal is a verdict on the migration's state answered Unavailable, so
// the failure log logs it as a refusal (rpcerr.Refusal).
type busyRefusal struct{ msg string }

func (e *busyRefusal) Error() string { return e.msg }

// Refuses marks the refusal; it does nothing.
func (*busyRefusal) Refuses() {}

// ErrStorageMigrationExists is returned by StartStorageMigration when the
// tenant already has a migration that is not 'failed' — in flight, completed
// or cleaned — or when a concurrent retry of a failed one got there first.
var ErrStorageMigrationExists = errors.New("storage migration already exists for tenant")

// ErrTenantNotShared is returned by StartStorageMigration when, under its
// lock, the tenant is no longer 'shared': a migration rebound it in the
// meantime, or it was trashed.
var ErrTenantNotShared = errors.New("tenant is not on the shared layout")

// ErrTargetBucketUnusable is returned by StartStorageMigration when a bucket
// with the dedicated bucket's name already exists and is not one the
// migration may take: owned by another tenant or by none, public, reached by
// another tenant's collection or default binding, or being deleted. Adopting
// such a bucket would hand this tenant's data to — or another tenant's
// storage to — someone it does not belong to.
var ErrTargetBucketUnusable = errors.New("the dedicated bucket's name is taken by a bucket this tenant may not use")

// StorageMigrationFailed is the tenant_storage_migrations state of a
// migration the worker gave up on — the one state MigrateTenantStorageLayout
// retries from. Mirrors worker.MigStateFailed, which writes it.
const StorageMigrationFailed = "failed"

// ErrSourceBucketAmbiguous is returned by TenantSourceBucket when the tenant's
// collections span more than one (backend, bucket) — slice 1 migrates from a
// single source bucket.
var ErrSourceBucketAmbiguous = errors.New("tenant collections span multiple buckets; single-source migration only")

// ErrNoCollectionsToMigrate is returned by TenantSourceBucket when the tenant
// has no private collection: none at all, or only public ones, which stay in
// their bucket (ADR-0027) and leave the migration nothing to move.
var ErrNoCollectionsToMigrate = errors.New("tenant has no private collections to migrate; public collections stay in their bucket")

// ListTenantsArgs replaces the previous List(pageSize, afterID) so
// callers can opt into seeing soft-deleted rows. Default behaviour
// (both flags false) returns the active set only.
type ListTenantsArgs struct {
	PageSize       int32
	AfterID        uuid.UUID
	IncludeTrashed bool
	OnlyTrashed    bool
	// Filter is a CEL expression over TenantSchema. The repo pushes its
	// SQL-expressible conjuncts into the query and the handler evaluates the
	// whole expression over the page it gets back; the repo cursor is
	// returned unchanged so paging continues past a page whose rows all
	// failed the predicate.
	Filter string
	// TrashRetention and AsOf decide the derived purge_eligible field: the
	// handler sets both, once per request, and projects each row with the
	// same pair, so the repo's pushdown and the CEL pass agree.
	TrashRetention time.Duration
	AsOf           time.Time
}

// Tenant gains a single bit of derived state for callers that need
// to render Active/Trashed differently. Internal callers read
// DeletedAt directly.
type TenantState string

const (
	TenantStateActive  TenantState = "active"
	TenantStateTrashed TenantState = "trashed"
)

// RetentionLapsesAt is when a trashed tenant's retention lapses: DeletedAt +
// retention. From that moment on the tenant is surfaced for purge — and only
// surfaced: nothing purges it, PurgeTenant stays an operator call. Zero for
// an active tenant, and for a non-positive retention (config validation
// refuses one; zero here keeps a misconfigured caller from marking every
// trashed tenant as due).
func (t Tenant) RetentionLapsesAt(retention time.Duration) time.Time {
	if t.DeletedAt.IsZero() || retention <= 0 {
		return time.Time{}
	}
	return t.DeletedAt.Add(retention)
}

type Handler struct {
	repo   Repository
	policy cedar.Authorizer
	// cel compiles and caches List filters. Owned here rather than injected:
	// it holds only a program cache, and every handler that filters needs one.
	cel *celpkg.Evaluator

	// events is optional — when nil, lifecycle Dispatch calls are
	// silent no-ops. Set via SetEventProducer once the dispatcher is
	// wired in build_listeners_admin (after repos + policy are
	// constructed but before the listener starts serving).
	events EventProducer
	log    *zap.Logger // best-effort sink for fan-out failures

	// allowSlugReuse is admin.tenants.reserve_slugs negated, so the zero
	// value of a Handler reserves slugs: a test or a caller that never sets
	// it gets the safe behaviour.
	allowSlugReuse bool
	// trashRetention is admin.tenants.trash_retention, which the derived
	// purge_eligible filter field reads; zero leaves every tenant ineligible.
	trashRetention time.Duration
	// slugReservationPeriod is admin.tenants.slug_reservation_period; nil
	// keeps retired slugs until released.
	slugReservationPeriod *time.Duration
	// now is the clock purge_eligible is judged by. Nil: time.Now.
	now func() time.Time
}

// SetSlugReuse sets whether a slug a trashed or purged tenant held may go to
// a new tenant (admin.tenants.reserve_slugs false). Off by default.
func (h *Handler) SetSlugReuse(allowed bool) { h.allowSlugReuse = allowed }

// SetSlugReservationPeriod is admin.tenants.slug_reservation_period, from
// which a retired slug's release time is derived; nil keeps it unset.
func (h *Handler) SetSlugReservationPeriod(p *time.Duration) { h.slugReservationPeriod = p }

// SetTrashRetention sets how long a trashed tenant waits before
// purge_eligible holds for it.
func (h *Handler) SetTrashRetention(d time.Duration) { h.trashRetention = d }

func (h *Handler) clock() time.Time {
	if h.now == nil {
		return time.Now()
	}
	return h.now()
}

// NewHandler builds a tenant handler. policyEngine is required — production
// wiring passes the live Cedar engine; tests inject a fake Authorizer.
func NewHandler(repo Repository, policyEngine cedar.Authorizer) *Handler {
	if policyEngine == nil {
		panic("tenant: policy authorizer is required")
	}
	return &Handler{repo: repo, policy: policyEngine, cel: celpkg.NewEvaluator(), log: zap.NewNop()}
}

// SetEventProducer attaches the optional outbox producer. nil clears
// the wiring (useful in tests). Production wiring lives in
// build_listeners_admin.go alongside SetDispatcher on the eventsubh
// handler.
func (h *Handler) SetEventProducer(p EventProducer) { h.events = p }

// SetLogger attaches a non-nop logger so fan-out failures surface in
// the admin pod's structured log. Without this, dispatch errors
// silently disappear — the handler still returns success because the
// underlying lifecycle write committed.
func (h *Handler) SetLogger(l *zap.Logger) {
	if l != nil {
		h.log = l
	}
}

// dispatchEventTx records the event on the caller's tx so it commits
// atomically with the tenant mutation (ADR-0003). Unlike
// dispatchEvent, an error here is RETURNED so the caller rolls the mutation
// back — the client's at-least-once retry re-runs both. nil-safe.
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

// GetDefaultBinding returns the tenant's default (backend, bucket) route.
// Gated on read access to the tenant.
func (h *Handler) GetDefaultBinding(ctx context.Context, tenantID uuid.UUID) (*DefaultBinding, error) {
	if err := h.authorize(ctx, cedar.ActionReadTenant, tenantID); err != nil {
		return nil, err
	}
	// Read the same way it is written: the admin plane asks about ANOTHER
	// tenant's binding while its own session is scoped elsewhere, so without
	// this the policy filters the row away and the caller sees "no binding"
	// rather than an error. Authorization happened above, against the target.
	b, err := h.repo.GetDefaultBinding(auth.WithActingTenant(ctx, tenantID), tenantID)
	if err != nil {
		// MapError, not a raw return: ErrNotFound is registered to
		// CodeNotFound, but nothing here was calling the mapper, so an absent
		// binding left as connect's default — Unknown. The console reads
		// exactly this code to decide between "no default route set" and a
		// real failure, so every tenant without a binding was greeted by an
		// error toast instead of the empty state the page has always had.
		//
		// The wrap keeps errors.Is intact for the two in-process callers that
		// branch on the sentinel (CreateCollection's bare-name rejection and
		// the collection-route lister's bare aliases) while saying what is
		// actually missing: the tenant exists, its binding does not.
		return nil, apiutil.MapError(fmt.Errorf("tenant has no default binding: %w", err))
	}
	return &b, nil
}

// SetDefaultBinding upserts the tenant's default route. Gated on manage access;
// set_by is the calling principal's subject.
func (h *Handler) SetDefaultBinding(ctx context.Context, tenantID uuid.UUID, bucket string) (*DefaultBinding, error) {
	if err := h.authorize(ctx, cedar.ActionManageTenant, tenantID); err != nil {
		return nil, err
	}
	// authorize() above already resolved the principal, so a failure here is
	// an internal inconsistency, not a caller error. Recording "" would hide
	// it and leave a binding nobody can be held to.
	p, err := auth.PrincipalFromContext(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal,
			"set default binding: authorized request carries no principal")
	}
	// The admin plane writes this row for ANOTHER tenant, and WITH CHECK pins
	// a write to the session tenant — so the session becomes that tenant for
	// the duration. Authorization already happened above, against the target.
	b, err := h.repo.SetDefaultBinding(
		auth.WithActingTenant(ctx, tenantID), tenantID, bucket, p.Subject)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// ClearDefaultBinding removes the tenant's default route. Gated on manage
// access; idempotent.
func (h *Handler) ClearDefaultBinding(ctx context.Context, tenantID uuid.UUID) error {
	if err := h.authorize(ctx, cedar.ActionManageTenant, tenantID); err != nil {
		return err
	}
	// Same as SetDefaultBinding: a DELETE is checked against USING, which
	// admits only the session tenant.
	return h.repo.ClearDefaultBinding(auth.WithActingTenant(ctx, tenantID), tenantID)
}

// authorize evaluates Cedar against the Tenant resource.
func (h *Handler) authorize(ctx context.Context, action cedar.Action, tenantID uuid.UUID) error {
	_, err := apiutil.Authorize(ctx, h.policy, action, &cedar.Resource{TenantID: tenantID})
	return err
}

// StorageLayoutShared and StorageLayoutDedicated are a tenant's storage
// layouts (ADR-0015), as the tenant_storage_layout enum spells them.
const (
	StorageLayoutShared    = "shared"
	StorageLayoutDedicated = "dedicated"
)

// normalizeCreateArgs checks a create request and fills what it leaves to
// the server: the tenant id, the display name, the storage layout and, for a
// dedicated tenant, the backend to provision on. It reads nothing, so every
// refusal here is the caller's to fix.
func normalizeCreateArgs(args CreateTenantArgs) (CreateTenantArgs, error) {
	// tenant_id: client-supplied or server-generated. Zero UUID is
	// reserved as the in-memory sentinel meaning "no value" — reject
	// it explicitly so a caller passing all-zeros doesn't silently get
	// a server-generated row.
	if args.TenantID == uuid.Nil() {
		args.TenantID = uuid.NewV7()
	}
	// Slug is required. `001_initial_schema.sql` makes the column NOT NULL
	// and UNIQUE among live tenants, and the API contract follows: no auto-derivation from tenant_id.
	// Operators who don't have a slug yet must pick one before they
	// can land a tenant — matches the user-facing identity model where
	// tenant_id is a UUID and slug is the human handle.
	if args.Slug == "" {
		return CreateTenantArgs{}, connect.NewError(connect.CodeInvalidArgument,
			"slug is required")
	}
	if err := apiutil.ValidateTenantSlug(args.Slug); err != nil {
		return CreateTenantArgs{}, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("slug: %w", err))
	}
	// display_name defaults to slug when omitted. Trim before checking
	// so " " also triggers the default.
	args.DisplayName = strings.TrimSpace(args.DisplayName)
	if args.DisplayName == "" {
		args.DisplayName = args.Slug
	}
	if err := admitDisplayName(args.DisplayName); err != nil {
		return CreateTenantArgs{}, err
	}
	return normalizeCreateStorage(args)
}

// normalizeCreateStorage checks the storage a create asks for and settles
// it: the layout, defaulting to shared, and either a shared tenant's default
// binding or the backend a dedicated tenant's bucket is provisioned on.
func normalizeCreateStorage(args CreateTenantArgs) (CreateTenantArgs, error) {
	// Default binding (SHARED layout): (backend_id, bucket_name) must be both
	// empty or both set. Prevents half-formed bindings where the operator
	// picked a backend but forgot the bucket (or vice-versa) and ended up with
	// a tenant whose objects had no destination. The DEDICATED layout is exempt
	// — it legitimately carries backend-only (bucket derived) and has its own
	// validation in the switch arm below.
	args.DefaultBackendID = strings.TrimSpace(args.DefaultBackendID)
	args.DefaultBucketName = strings.TrimSpace(args.DefaultBucketName)
	if args.StorageLayout != StorageLayoutDedicated &&
		(args.DefaultBackendID == "") != (args.DefaultBucketName == "") {
		return CreateTenantArgs{}, connect.NewError(connect.CodeInvalidArgument,
			"default_binding requires both backend and bucket")
	}
	// storage_layout defaults to "shared"; "dedicated" (ADR-0015) is accepted
	// and persisted here. The dedicated-bucket provisioning is wired in a
	// follow-up; until then a dedicated tenant behaves like a shared one.
	switch args.StorageLayout {
	case "", StorageLayoutShared:
		args.StorageLayout = StorageLayoutShared
	case StorageLayoutDedicated:
		// A dedicated tenant gets its own bucket, and the caller MUST name the
		// backend to provision it on — there is no default. The backend is
		// carried in default_binding.backend_id; the bucket name is derived
		// (paladin-<tenant_uuid>), so a bucket name must NOT be supplied.
		if args.DefaultBackendID == "" {
			return CreateTenantArgs{}, connect.NewError(connect.CodeInvalidArgument,
				"storage_layout 'dedicated' requires default_binding.backend_id naming the backend to provision on (there is no default backend)")
		}
		if args.DefaultBucketName != "" {
			return CreateTenantArgs{}, connect.NewError(connect.CodeInvalidArgument,
				"default_binding.bucket_name cannot be combined with storage_layout 'dedicated' (the bucket name is derived)")
		}
		// Consume the caller's backend as the dedicated backend and clear the
		// shared-binding fields so the dedicated provisioning path owns it.
		args.DedicatedBackend = args.DefaultBackendID
		args.DefaultBackendID = ""
	default:
		return CreateTenantArgs{}, connect.Errorf(connect.CodeInvalidArgument,
			"storage_layout: must be 'shared' or 'dedicated', got %q", args.StorageLayout)
	}
	return args, nil
}

// createInTx inserts the tenant and records paladin.tenant.created on one
// transaction, and maps a refusal for the caller.
func (h *Handler) createInTx(ctx context.Context, args CreateTenantArgs) error {
	// Create + paladin.tenant.created in one tx (ADR-0003). The event payload
	// is built from args (== the inserted row), so the row can be enqueued
	// without a read-back inside the tx; the full row is fetched post-commit
	// for the response.
	err := h.repo.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if e := h.repo.CreateTx(ctx, tx, args); e != nil {
			return e
		}
		return h.dispatchEventTx(ctx, tx, args.TenantID, eventtype.TenantCreated,
			fmt.Sprintf("tenants/%s", args.TenantID),
			map[string]any{
				"tenant_id":    args.TenantID.String(),
				"slug":         args.Slug,
				"display_name": args.DisplayName,
			})
	})
	if err == nil {
		return nil
	}
	mapped := apiutil.MapError(fmt.Errorf("create tenant: %w", err))
	switch {
	case errors.Is(err, ErrSlugHeldInTrash) || errors.Is(err, ErrSlugRetired):
		h.log.Warn("tenant create refused: the slug is reserved",
			zap.String("slug", args.Slug), zap.Error(err))
	case connect.CodeOf(mapped) == connect.CodeInternal:
		h.log.Error("tenant create failed",
			zap.String("tenant_id", args.TenantID.String()), zap.String("slug", args.Slug), zap.Error(err))
	}
	return mapped
}

func (h *Handler) CreateTenant(ctx context.Context, args CreateTenantArgs) (*Tenant, error) {
	// Creating a tenant is provisioning, not tenant lifecycle: it brings a
	// consumer's account into existence and takes nothing away. Delete, purge,
	// restore and rename stay platform.admin-only below, so the provisioner
	// role can add tenants and never remove one.
	if err := requireProvisioningAuthority(ctx); err != nil {
		return nil, err
	}
	args, err := normalizeCreateArgs(args)
	if err != nil {
		return nil, err
	}
	if err := h.authorize(ctx, cedar.ActionManageTenant, args.TenantID); err != nil {
		return nil, err
	}
	// A tenant with no inherited policy would be deny-all at the Cedar layer
	// (empty policy set → no permit rule matches). Seed a sensible default so
	// newly-created tenants can immediately read/write their own objects.
	// The default policy keys on the slug, which never changes.
	if args.InheritedCedarPolicy == "" {
		args.InheritedCedarPolicy = renderDefaultPolicy(args.TenantID, args.Slug)
	}
	// Act as the tenant being created, not as the caller. Everything this tx
	// writes belongs to the NEW tenant, and two of those tables are RLS'd
	// with `WITH CHECK (tenant_id = paladin_session_tenant_id())` — a check
	// that never admits the cross-tenant flag, by design. Without the swap
	// the pool stamps the GUC with the platform admin's own tenant and
	// Postgres refuses the row: the exact failure rls.go's comment
	// describes, on the one create path that never got the swap.
	//
	// It bit `tenant_default_bindings`, so `CreateTenant` with a default
	// binding — either spelling, `default_binding` on a shared tenant or the
	// derived bucket of a dedicated one — could not succeed at all since
	// migration 016 turned RLS on for that table. `tenants` and `buckets`
	// carry no RLS, which is why the far more common no-binding create kept
	// working and hid it. The event fan-out below is the second table
	// (`event_deliveries`), and it was passing only vacuously: a
	// just-created tenant has no subscriptions, so the insert wrote zero
	// rows and had nothing for the policy to reject.
	//
	// Safe for the rest of the tx: the caller's identity is unchanged (the
	// `set_by` actor still reads from the principal), authorization already
	// happened above, and every row written here is keyed to args.TenantID.
	ctx = auth.WithActingTenant(ctx, args.TenantID)
	args.AllowSlugReuse = h.allowSlugReuse
	if err := h.createInTx(ctx, args); err != nil {
		return nil, err
	}
	// The request carries the id (or none), not a name; the audit row needs
	// the name to file the creation in the new tenant's trail.
	apiutil.StashResource(ctx, apiutil.TenantNamePrefix+args.TenantID.String())
	t, err := h.repo.Get(ctx, args.TenantID)
	if err != nil {
		h.log.Error("tenant created but not read back",
			zap.String("tenant_id", args.TenantID.String()), zap.Error(err))
		return nil, rpcerr.New(connect.CodeInternal, fmt.Errorf("create tenant: read back: %w", err))
	}
	return &t, nil
}

func (h *Handler) GetTenant(ctx context.Context, tenantID uuid.UUID) (*Tenant, error) {
	callerTenant, err := auth.TenantFromContext(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, err.Error()).WithCause(err)
	}
	// Non-admins may only view their own tenant. A provisioner reads the
	// tenant it is about to provision — to learn whether it exists at all, and
	// to carry its resource_version into the policy write — so it is admitted
	// here for the same reason it may create one.
	if callerTenant != tenantID {
		if err := requireProvisioningAuthority(ctx); err != nil {
			return nil, err
		}
	}
	if err := h.authorize(ctx, cedar.ActionReadTenant, tenantID); err != nil {
		return nil, err
	}
	// Acting as the tenant read: its default binding sits under RLS, and the
	// join would drop it for any caller but the tenant itself.
	t, err := h.repo.Get(auth.WithActingTenant(ctx, tenantID), tenantID)
	if err != nil {
		return nil, apiutil.MapError(err)
	}
	return &t, nil
}

// GetTenantBySlug resolves a slug to a tenant row and applies the
// same authorization gating as GetTenant. The tenant resource name
// format `tenants/{tenant_id_or_slug}` requires this — handlers
// receiving a non-UUID body have no other way to materialise the
// UUID needed for the standard auth path.
//
// Resolution is split (slug → row, row → authz) so the unauthorised
// caller still gets NotFound instead of "you aren't allowed to know
// this tenant exists" — keeps slug enumeration off the table.
//
// The authz block mirrors GetTenant verbatim — duplicated rather
// than delegated so the connectshim coverage test can statically
// see the gate markers (h.authorize / requirePlatformAdmin) in this
// method's body.
func (h *Handler) GetTenantBySlug(ctx context.Context, slug string) (*Tenant, error) {
	// Resolve slug → row first, then run auth. To prevent slug
	// enumeration via timing (existing-slug-but-denied vs.
	// missing-slug round-trip times), we always run the same
	// principal-extraction + authorize sequence and collapse all
	// non-success outcomes to CodeNotFound. The trade-off: a real
	// authz denial loses its specific reason, but slug enumeration
	// gains nothing.
	t, lookupErr := h.repo.GetBySlug(ctx, slug)
	// Always do the auth dance, even on lookup-miss, so the response
	// time is dominated by Cedar evaluation rather than the DB
	// round-trip. We resolve auth against `t` when present and
	// against the caller's own tenant when not (a no-op Cedar query
	// that still costs the engine ~the same).
	target := t.TenantID
	if lookupErr != nil {
		if ct, err := auth.TenantFromContext(ctx); err == nil {
			target = ct
		}
	}
	if _, err := auth.PrincipalFromContext(ctx); err != nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, err.Error()).WithCause(err)
	}
	callerTenant, _ := auth.TenantFromContext(ctx)
	if lookupErr == nil && callerTenant != t.TenantID {
		if err := requirePlatformAdmin(ctx); err != nil {
			// Constant-time: same outcome shape as a missing row.
			return nil, connect.NewError(connect.CodeNotFound, ErrNotFound.Error()).WithCause(ErrNotFound)
		}
	}
	if err := h.authorize(ctx, cedar.ActionReadTenant, target); err != nil {
		// Same — opaque NotFound rather than PermissionDenied keeps
		// existing-vs-missing slug indistinguishable.
		return nil, connect.NewError(connect.CodeNotFound, ErrNotFound.Error()).WithCause(ErrNotFound)
	}
	if lookupErr != nil {
		return nil, connect.NewError(connect.CodeNotFound, lookupErr.Error()).WithCause(lookupErr)
	}
	return h.readAsTenant(ctx, t, callerTenant)
}

// readAsTenant is t as its own tenant reads it. The slug lookup ran in the
// caller's scope, which hides another tenant's default binding, so a caller
// from elsewhere — authorized by now — gets the row read again as t's tenant.
func (h *Handler) readAsTenant(ctx context.Context, t Tenant, callerTenant uuid.UUID) (*Tenant, error) {
	if callerTenant == t.TenantID {
		return &t, nil
	}
	scoped, err := h.repo.Get(auth.WithActingTenant(ctx, t.TenantID), t.TenantID)
	if err != nil {
		return nil, apiutil.MapError(err)
	}
	return &scoped, nil
}

// MigrateTenantStorageLayout starts a shared->dedicated migration (ADR-0015,
// ADR-0051): it validates the tenant is currently shared, provisions the
// tenant's dedicated bucket, and records the migration. The async
// StorageMigrationWorker moves the objects. Returns the initial migration
// status.
//
// Calling it again on a tenant whose migration FAILED retries it: the same
// row starts over from 'provisioning' with its progress and cursor cleared,
// into the same target bucket. That is the whole of the retry design, and why:
//
//   - Only 'failed' is retryable. An in-flight migration is the worker's,
//     and a completed or cleaned one has nothing left to do.
//   - A failed migration has left the tenant shared: its provisioning
//     failed before anything moved, or its rollback moved every object back
//     and pointed the tenant's uploads at the source again before failing.
//   - Starting over rather than resuming: a move is a same-key copy, so
//     moving an object the failed attempt already copied overwrites it with
//     the same bytes, and the passes move whatever is in the source.
//   - The same target: a retry defaults to the failed attempt's backend and
//     refuses a different one, so the bucket the failed attempt provisioned
//     and partly filled is the one finished, not left behind. Once that
//     bucket is deleted there is nothing to finish: the retry takes the
//     backend asked for, or the source's.
//   - Exactly one retry wins: the repository takes a lock on the tenant and
//     resets the row only while it is still 'failed'.
func (h *Handler) MigrateTenantStorageLayout(ctx context.Context, tenantID uuid.UUID, targetBackendID string, cleanupRetentionSeconds int64) (*StorageMigration, error) {
	if err := requirePlatformAdmin(ctx); err != nil {
		return nil, err
	}
	if err := h.authorize(ctx, cedar.ActionManageTenant, tenantID); err != nil {
		return nil, err
	}
	// The tenant's collections, migration row and default binding are
	// tenant-scoped (RLS), and a platform admin is bound to its own tenant:
	// act as the tenant authorised above, as SetTenantDefaultBinding does.
	ctx = auth.WithActingTenant(ctx, tenantID)

	if err := h.requireShared(ctx, tenantID); err != nil {
		return nil, err
	}

	// Answered here for a clear message; the repository checks again under
	// its lock, which is what decides a race.
	prev, err := h.repo.GetStorageMigration(ctx, tenantID)
	targetBackend, err := retryTarget(prev, err, targetBackendID)
	if err != nil {
		if connect.CodeOf(err) == connect.CodeInternal {
			h.log.Error("storage migration: read the previous migration failed",
				zap.String("tenant_id", tenantID.String()), zap.Error(err))
		}
		return nil, err
	}

	// Source is where the tenant's objects physically live today — the
	// (backend, bucket) its collections bind to. (Not the default binding,
	// which is only for the bare-name shape and is often unset on shared
	// tenants whose keys carry explicit bindings.) Public collections do not
	// count: they live in a public bucket and the migration leaves them there
	// (worker.StorageMigrationWorker says why), so a tenant with only public
	// collections has nothing to migrate.
	srcBackend, srcBucket, err := h.sourceBucket(ctx, tenantID)
	if err != nil {
		return nil, err
	}

	if targetBackend == "" {
		targetBackend = srcBackend
	}
	return h.startStorageMigration(ctx, StartStorageMigrationArgs{
		TenantID:                tenantID,
		SourceBackendName:       srcBackend,
		SourceBucketName:        srcBucket,
		TargetBackendName:       targetBackend,
		TargetBucketName:        DedicatedBucketName(tenantID),
		CleanupRetentionSeconds: cleanupRetentionOrDefault(cleanupRetentionSeconds),
	})
}

// sourceBucket is the (backend, bucket) the tenant's private collections bind
// to. No such bucket, or more than one, is a precondition the caller must
// meet; a store that failed is the server's fault, answered without its error.
func (h *Handler) sourceBucket(ctx context.Context, tenantID uuid.UUID) (string, string, error) {
	backend, bucket, err := h.repo.TenantSourceBucket(ctx, tenantID)
	switch {
	case errors.Is(err, ErrNoCollectionsToMigrate) || errors.Is(err, ErrSourceBucketAmbiguous):
		return "", "", rpcerr.WithReason(rpcerr.New(connect.CodeFailedPrecondition, fmt.Errorf("cannot determine source bucket to migrate from: %w", err)), commonv1.ErrorReason_ERROR_REASON_STORAGE_MIGRATION_STATE)
	case err != nil:
		return "", "", apiutil.MapError(fmt.Errorf("read source bucket: %w", err))
	}
	return backend, bucket, nil
}

// requireShared refuses a migration request for a tenant that is not shared.
func (h *Handler) requireShared(ctx context.Context, tenantID uuid.UUID) error {
	t, err := h.repo.Get(ctx, tenantID)
	if err != nil {
		return apiutil.MapError(err)
	}
	if t.StorageLayout == StorageLayoutShared {
		return nil
	}
	return rpcerr.WithReason(connect.Errorf(connect.CodeFailedPrecondition,
		"tenant is %q, not 'shared'; only shared tenants can migrate to dedicated", t.StorageLayout), commonv1.ErrorReason_ERROR_REASON_STORAGE_MIGRATION_STATE)
}

// DefaultMigrationCleanupRetention is how long a storage migration keeps the
// source copies before deleting them, when the caller names no retention.
const DefaultMigrationCleanupRetention = 24 * time.Hour

// cleanupRetentionOrDefault is the retention a migration runs with, in
// seconds: the caller's when positive, DefaultMigrationCleanupRetention
// otherwise.
func cleanupRetentionOrDefault(seconds int64) int64 {
	if seconds > 0 {
		return seconds
	}
	return int64(DefaultMigrationCleanupRetention / time.Second)
}

// dedicatedBucketPrefix starts the name of a dedicated tenant's bucket.
const dedicatedBucketPrefix = "paladin-"

// DedicatedBucketName is the bucket a dedicated tenant's objects live in:
// created dedicated, or migrated to dedicated.
func DedicatedBucketName(tenantID uuid.UUID) string {
	return dedicatedBucketPrefix + tenantID.String()
}

// retryTarget is the backend a migration goes to, given the tenant's latest
// migration (prev, or prevErr ErrStorageMigrationNotFound when it has none)
// and the backend the caller asked for, "" for none. Only a failed migration may be retried,
// and only on the backend it targeted while its dedicated bucket is there; once
// that bucket is deleted the status names no target, and a retry takes the
// backend asked for — "" for none, which the caller resolves to the source's.
func retryTarget(prev StorageMigration, prevErr error, requested string) (string, error) {
	switch {
	case errors.Is(prevErr, ErrStorageMigrationNotFound):
		return requested, nil
	case prevErr != nil:
		return "", connect.NewError(connect.CodeInternal, prevErr.Error()).WithCause(prevErr)
	case prev.State != StorageMigrationFailed:
		return "", rpcerr.WithReason(rpcerr.New(connect.CodeFailedPrecondition, fmt.Errorf(
			"%w (state %q); only a failed migration can be retried", ErrStorageMigrationExists, prev.State)), commonv1.ErrorReason_ERROR_REASON_STORAGE_MIGRATION_STATE)
	case requested == "":
		return prev.TargetBackendName, nil
	case prev.TargetBackendName == "":
		// Its dedicated bucket was deleted after it failed (migration 135):
		// nothing is left on any backend to finish, so the retry goes where
		// it is asked.
		return requested, nil
	case requested != prev.TargetBackendName:
		return "", rpcerr.WithReason(connect.Errorf(connect.CodeFailedPrecondition,
			"the failed migration targeted backend %q; a retry finishes it there, not on %q",
			prev.TargetBackendName, requested), commonv1.ErrorReason_ERROR_REASON_STORAGE_MIGRATION_STATE)
	}
	return requested, nil
}

// startStorageMigration starts the migration args describe, and maps a
// refusal to a precondition the operator can act on.
func (h *Handler) startStorageMigration(ctx context.Context, args StartStorageMigrationArgs) (*StorageMigration, error) {
	m, err := h.repo.StartStorageMigration(ctx, args)
	switch {
	case err == nil:
		h.log.Info("storage migration started",
			zap.String("tenant_id", args.TenantID.String()),
			zap.String("target_backend", args.TargetBackendName),
			zap.String("target_bucket", args.TargetBucketName))
		return &m, nil
	case errors.Is(err, ErrStorageMigrationExists) || errors.Is(err, ErrTenantNotShared) ||
		errors.Is(err, ErrTargetBucketUnusable):
		h.log.Warn("storage migration refused",
			zap.String("tenant_id", args.TenantID.String()), zap.Error(err))
		return nil, rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, err.Error()), commonv1.ErrorReason_ERROR_REASON_STORAGE_MIGRATION_STATE).WithCause(err)
	default:
		h.log.Error("storage migration failed to start",
			zap.String("tenant_id", args.TenantID.String()), zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, err.Error()).WithCause(err)
	}
}

// GetTenantStorageMigration returns a tenant's migration status.
func (h *Handler) GetTenantStorageMigration(ctx context.Context, tenantID uuid.UUID) (*StorageMigration, error) {
	if err := requirePlatformAdmin(ctx); err != nil {
		return nil, err
	}
	if err := h.authorize(ctx, cedar.ActionReadTenant, tenantID); err != nil {
		return nil, err
	}
	// The migration row is tenant-scoped (RLS): act as the tenant authorised
	// above, or a platform admin reads its own tenant's (none).
	m, err := h.repo.GetStorageMigration(auth.WithActingTenant(ctx, tenantID), tenantID)
	if err != nil {
		return nil, apiutil.MapError(err)
	}
	return &m, nil
}

// reasonCancelledBy is the error a cancelled migration records, naming the
// subject that asked; GetTenantStorageMigration returns it.
const reasonCancelledBy = "cancelled by %s"

// CancelTenantStorageMigration cancels a tenant's storage migration
// (ADR-0051): a provisioning one fails at once, a moving or completed one
// rolls back — the worker moves every object back into the source and points
// the tenant's uploads there — and any other is refused. Authorised as
// MigrateTenantStorageLayout is: changing where a tenant's objects live is
// managing the tenant. expectedVersion is the status's resource_version.
func (h *Handler) CancelTenantStorageMigration(ctx context.Context, tenantID uuid.UUID, expectedVersion int64) (*StorageMigration, error) {
	if err := requirePlatformAdmin(ctx); err != nil {
		return nil, err
	}
	if err := h.authorize(ctx, cedar.ActionManageTenant, tenantID); err != nil {
		return nil, err
	}
	if expectedVersion <= 0 {
		return nil, connect.Errorf(connect.CodeInvalidArgument,
			"resource_version is required: read the migration first and cancel the version read")
	}
	p, err := auth.PrincipalFromContext(ctx)
	if err != nil {
		return nil, rpcerr.New(connect.CodeUnauthenticated, err)
	}
	log := h.log.With(zap.String("tenant_id", tenantID.String()), zap.String("subject", p.Subject),
		zap.Int64("expected_version", expectedVersion))
	// The migration row is tenant-scoped (RLS): act as the tenant authorised
	// above.
	m, err := h.repo.CancelStorageMigration(auth.WithActingTenant(ctx, tenantID), tenantID, expectedVersion,
		fmt.Sprintf(reasonCancelledBy, p.Subject))
	switch {
	case err == nil:
		log.Info("storage migration cancelled; the tenant's uploads go to the source",
			zap.String("state", m.State), zap.String("source_bucket", m.SourceBucketName),
			zap.String("target_bucket", m.TargetBucketName), zap.Strings("collections_repointed", m.RepointedCollections))
		return &m, nil
	case errors.Is(err, ErrStorageMigrationNotCancellable):
		log.Warn("storage migration cancel refused", zap.Error(err))
		return nil, rpcerr.WithReason(rpcerr.New(connect.CodeFailedPrecondition, err), commonv1.ErrorReason_ERROR_REASON_STORAGE_MIGRATION_STATE)
	case errors.Is(err, ErrStorageMigrationRollbackRefused):
		fields := []zap.Field{zap.Error(err)}
		if rr, ok := errors.AsType[*RollbackRefusedError](err); ok {
			fields = append(fields, zap.String("collection", rr.Collection), zap.NamedError("cause", rr.Cause))
		}
		log.Warn("storage migration cancel refused: the schema refuses to bind a collection back to the source; recorded on the migration",
			fields...)
		return nil, rpcerr.WithReason(rpcerr.New(connect.CodeFailedPrecondition, err), commonv1.ErrorReason_ERROR_REASON_STORAGE_MIGRATION_STATE)
	case errors.Is(err, ErrStorageMigrationBusy):
		// Its text is the sentinel's alone (the adapter withholds the
		// driver's), and the log line keeps the driver's error.
		log.Warn("storage migration cancel refused: the migration is held by a move in flight; the caller retries",
			zap.Error(err))
		return nil, rpcerr.New(connect.CodeUnavailable, err)
	case errors.Is(err, ErrVersionMismatch) || errors.Is(err, ErrStorageMigrationNotFound):
		log.Warn("storage migration cancel refused", zap.Error(err))
		return nil, apiutil.MapError(err)
	default:
		log.Error("storage migration cancel failed", zap.Error(err))
		return nil, apiutil.MapError(fmt.Errorf("cancel storage migration: %w", err))
	}
}

// requireUpdateAuthority admits a platform admin to any update, and a tenant
// provisioner to one that sets the inherited policy and nothing else. The
// refusal is the platform-admin one either way.
func requireUpdateAuthority(ctx context.Context, args UpdateTenantArgs) error {
	adminErr := requirePlatformAdmin(ctx)
	if adminErr == nil {
		return nil
	}
	policyOnly := args.InheritedCedarPolicy != nil && args.DisplayName == nil && args.Labels == nil
	if !policyOnly || apiutil.RequireRole(ctx, apiutil.RoleTenantProvisioner) != nil {
		return adminErr
	}
	return nil
}

// trimmedDisplayName is an edited display name trimmed, or nil when the
// update leaves it alone. An edit to nothing is refused: the column CHECK
// would refuse it, less clearly.
func trimmedDisplayName(name *string) (*string, error) {
	if name == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*name)
	if trimmed == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "display_name must not be empty")
	}
	if err := admitDisplayName(trimmed); err != nil {
		return nil, err
	}
	return &trimmed, nil
}

// MaxDisplayNameChars is the longest display name a tenant takes, in
// characters: the tenants_display_name_format CHECK of the schema baseline
// spelled in Go. Past it the insert failed the CHECK, which reached the
// caller as Internal.
const MaxDisplayNameChars = 255

// admitDisplayName refuses a display name the column cannot hold.
func admitDisplayName(name string) error {
	if n := utf8.RuneCountInString(name); n > MaxDisplayNameChars {
		return connect.NewError(connect.CodeInvalidArgument,
			fmt.Sprintf("display_name: %d characters is over the limit of %d", n, MaxDisplayNameChars))
	}
	return nil
}

func (h *Handler) UpdateTenant(ctx context.Context, args UpdateTenantArgs) (*Tenant, error) {
	// SetInheritedPolicy lands here, and it is the one edit a provisioner must
	// make: a freshly created tenant is unusable until its policy admits the
	// consumer. Everything else UpdateTenant can change — display name, labels
	// — stays platform.admin, so the gate is on the SHAPE of the update rather
	// than on the RPC that produced it. A provisioner that tried to rename a
	// tenant while setting its policy is refused outright rather than having
	// the extra field quietly dropped.
	if err := requireUpdateAuthority(ctx, args); err != nil {
		return nil, err
	}
	if err := h.authorize(ctx, cedar.ActionManageTenant, args.TenantID); err != nil {
		return nil, err
	}
	// display_name validation: trim and reject empty edits — an empty
	// string would clear the column (UpdateTenant uses COALESCE on
	// nullable args, but the API path passes a *string so empty means
	// "set to empty"). The DB CHECK would reject it; surface a clearer
	// error before the round-trip.
	displayName, err := trimmedDisplayName(args.DisplayName)
	if err != nil {
		return nil, err
	}
	args.DisplayName = displayName
	// Update + paladin.tenant.updated in one tx (ADR-0003). The event needs the
	// post-update row (resource_version), so UpdateTx reads it back on the
	// same tx. Snapshot semantics: subscribers diff against their cached
	// state; we don't ship a `fields_changed` list (the FieldMask lives
	// upstream of the handler).
	var t Tenant
	if err := h.repo.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var e error
		t, e = h.repo.UpdateTx(ctx, tx, args)
		if e != nil {
			return e
		}
		return h.dispatchEventTx(ctx, tx, t.TenantID, eventtype.TenantUpdated,
			fmt.Sprintf("tenants/%s", t.TenantID),
			map[string]any{
				"tenant_id":        t.TenantID.String(),
				"slug":             t.Slug,
				"display_name":     t.DisplayName,
				"resource_version": t.ResourceVersion,
			})
	}); err != nil {
		return nil, apiutil.MapError(err)
	}
	return &t, nil
}

// DeleteTenant moves the tenant to the trash. It is the only thing this call
// does now: the `force` flag that used to make it hard-delete instead is gone,
// because landing the tenant in a different state is a different transition,
// and that transition already has a name — PurgeTenant. A caller that wants
// the tenant gone makes two calls, the destructive one saying so.
func (h *Handler) DeleteTenant(ctx context.Context, tenantID uuid.UUID, expectedVersion int64) error {
	if err := requirePlatformAdmin(ctx); err != nil {
		return err
	}
	if err := h.authorize(ctx, cedar.ActionManageTenant, tenantID); err != nil {
		return err
	}
	// Soft delete + lifecycle event in one tx (ADR-0003).
	if err := h.repo.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if e := h.repo.SoftDeleteTx(ctx, tx, tenantID, expectedVersion); e != nil {
			return e
		}
		return h.dispatchEventTx(ctx, tx, tenantID, eventtype.TenantTrashed,
			fmt.Sprintf("tenants/%s", tenantID),
			map[string]any{
				"tenant_id":        tenantID.String(),
				"resource_version": expectedVersion,
			})
	}); err != nil {
		// ErrVersionMismatch→Aborted, ErrNotFound→NotFound,
		// ErrAlreadyDeleted/ErrTenantHasChildren→FailedPrecondition — all
		// via the central registry (ADR-0002).
		return apiutil.MapError(err)
	}
	return nil
}

// RestoreTenant returns a soft-deleted tenant to the active set.
// Slug + display_name UNIQUE constraints span both sets, so a slug
// claimed by a fresh tenant since soft-delete will trip the unique
// constraint at the DB level and surface as ALREADY_EXISTS.
func (h *Handler) RestoreTenant(ctx context.Context, tenantID uuid.UUID) (*Tenant, error) {
	if err := requirePlatformAdmin(ctx); err != nil {
		return nil, err
	}
	if err := h.authorize(ctx, cedar.ActionManageTenant, tenantID); err != nil {
		return nil, err
	}
	// Restore + paladin.tenant.restored in one tx (ADR-0003).
	var t Tenant
	if err := h.repo.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var e error
		t, e = h.repo.RestoreTx(ctx, tx, tenantID)
		if e != nil {
			return e
		}
		return h.dispatchEventTx(ctx, tx, tenantID, eventtype.TenantRestored,
			fmt.Sprintf("tenants/%s", tenantID),
			map[string]any{
				"tenant_id":    tenantID.String(),
				"slug":         t.Slug,
				"display_name": t.DisplayName,
			})
	}); err != nil {
		return nil, apiutil.MapError(err)
	}
	return &t, nil
}

// errPurgeActiveTenant names the call that has to come first. It used to point
// at DeleteTenant(force=true), a flag that no longer exists.
var errPurgeActiveTenant = errors.New("tenant is active; move it to the trash with DeleteTenant first")

// PurgeTenant hard-deletes a soft-deleted row. Requires the row to be
// trashed first; on an active tenant returns FailedPrecondition. There is
// no path past the trash: DeleteTenant first, then this.
func (h *Handler) PurgeTenant(ctx context.Context, tenantID uuid.UUID) error {
	if err := requirePlatformAdmin(ctx); err != nil {
		return err
	}
	if err := h.authorize(ctx, cedar.ActionManageTenant, tenantID); err != nil {
		return err
	}
	// Pre-read so we can reject purging an active tenant before any
	// destructive call lands.
	t, err := h.repo.Get(ctx, tenantID)
	if err != nil {
		return apiutil.MapError(err)
	}
	if t.DeletedAt.IsZero() {
		return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition,
			errPurgeActiveTenant.Error()), commonv1.ErrorReason_ERROR_REASON_TENANT_NOT_TRASHED).WithCause(errPurgeActiveTenant)
	}
	// No expected version — the row is already trashed and OCC was
	// enforced at SoftDelete time. Purge is monotonically destructive.
	//
	// No paladin.tenant.purged fan-out, and not by omission. The outbox pattern
	// (ADR-0003) cannot express this event, because everything it would need
	// is destroyed by the same statement:
	//
	//   event_deliveries.tenant_id     → tenants(id)             ON DELETE CASCADE
	//   event_deliveries.subscription_id → event_subscriptions(id) ON DELETE CASCADE
	//   event_subscriptions.tenant_id  → tenants(id)             ON DELETE CASCADE
	//
	// The fan-out resolves the tenant's own subscriptions, and those rows go
	// with the tenant. A delivery written before the delete is cascaded away;
	// one written after violates the foreign key. There is no ordering that
	// leaves a deliverable row, and no subscriber left to deliver it to — a
	// tenant cannot be told about its own removal through a per-tenant table.
	//
	// It used to be attempted anyway, inside this transaction. The insert
	// failed the foreign key, which in Postgres poisons the transaction, so
	// COMMIT came back as ROLLBACK and the tenant stayed in the trash — a
	// purge that reported failure and left the row. Only tenants with a
	// subscription were affected, which made it look intermittent. Sixteen
	// occurrences in one day of e2e runs, and the trashed tenants that had
	// piled up in the dev cluster.
	//
	// If a terminal tenant event is wanted, it belongs on a platform-level
	// path that outlives the tenant. BACKLOG carries that as its own item.
	caller, err := auth.PrincipalFromContext(ctx)
	if err != nil {
		return connect.NewError(connect.CodeUnauthenticated, err.Error()).WithCause(err)
	}
	if err := h.repo.Purge(ctx, PurgeTenantArgs{TenantID: tenantID, Actor: caller.Subject}); err != nil {
		return apiutil.MapError(err)
	}
	return nil
}

// PurgeTenantArgs names the tenant Repository.Purge removes, and who asked:
// each of its capabilities is revoked in that name.
type PurgeTenantArgs struct {
	TenantID uuid.UUID
	Actor    string
}

func (h *Handler) ListTenants(ctx context.Context, args ListTenantsArgs, pageToken string) ([]Tenant, string, error) {
	if err := requirePlatformAdmin(ctx); err != nil {
		return nil, "", err
	}
	if err := h.authorize(ctx, cedar.ActionReadTenant, uuid.Nil()); err != nil {
		return nil, "", err
	}
	if pageToken != "" {
		id, err := uuid.Parse(pageToken)
		if err != nil {
			return nil, "", rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("invalid page_token: %w", err))
		}
		args.AfterID = id
	}
	args.TrashRetention, args.AsOf = h.trashRetention, h.clock()
	// Across tenants: the list spans them, and each row's default binding sits
	// under RLS — in the caller's own scope every other tenant's came back empty.
	page, next, err := h.repo.List(auth.WithCrossTenantRead(ctx), args)
	if err != nil {
		return nil, "", err
	}
	row := func(t Tenant) map[string]any { return tenantRow(t, args.TrashRetention, args.AsOf) }
	page, err = celpkg.FilterPage(h.cel, celpkg.TenantSchema, args.Filter, page, row)
	if err != nil {
		return nil, "", rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("filter: %w", err))
	}
	return page, next, nil
}

// tenantRow projects a Tenant onto the variables TenantSchema declares, with
// purge_eligible judged by trashRetention as of asOf.
func tenantRow(t Tenant, trashRetention time.Duration, asOf time.Time) map[string]any {
	labels := map[string]string{}
	_ = json.Unmarshal(t.Labels, &labels)
	return map[string]any{
		"tenant_id":      t.TenantID.String(),
		"slug":           t.Slug,
		"display_name":   t.DisplayName,
		"storage_layout": t.StorageLayout,
		"labels":         labels,
		"created_at":     t.CreatedAt,
		"updated_at":     t.UpdatedAt,
		// Identical to ListTenants' `search_like` clause; the pushdown
		// contract holds only while the two spellings agree.
		// The id is in here because the command palette matches it: an operator
		// pastes a tenant UUID out of a log line to find the tenant. A derived
		// field that covered slug and display name only would have moved that
		// search to the server while dropping the case people actually use it
		// for.
		"search": celpkg.SearchText(t.TenantID.String(), t.Slug, t.DisplayName),
		// Identical to ListTenants' `purge_eligible` clause: trashed, and the
		// retention lapsed at or before asOf.
		"purge_eligible": PurgeEligible(t, trashRetention, asOf),
	}
}

// PurgeEligible reports whether t is trashed and its trash retention lapsed
// at or before asOf — the console's "Past retention".
func PurgeEligible(t Tenant, trashRetention time.Duration, asOf time.Time) bool {
	lapses := t.RetentionLapsesAt(trashRetention)
	return !lapses.IsZero() && !asOf.Before(lapses)
}

// requireProvisioningAuthority admits platform.admin or the narrow
// platform.tenant-provisioner role.
//
// Split from requirePlatformAdmin so the provisioning RPCs are the ONLY ones
// that widen: every other call site keeps the admin-only gate, and adding a
// role to this helper cannot accidentally grant tenant deletion.
func requireProvisioningAuthority(ctx context.Context) error {
	if err := apiutil.RequireAnyRole(ctx,
		apiutil.RolePlatformAdmin, apiutil.RoleTenantProvisioner); err != nil {
		return err
	}

	return nil
}

func requirePlatformAdmin(ctx context.Context) error {
	p, err := auth.PrincipalFromContext(ctx)
	if err != nil {
		return connect.NewError(connect.CodeUnauthenticated, err.Error()).WithCause(err)
	}
	if !p.HasRole(apiutil.RolePlatformAdmin) {
		return connect.NewError(connect.CodePermissionDenied,
			"platform.admin role required")
	}
	return nil
}

// ErrVersionMismatch — OCC failure surfaced by Repository.
var ErrVersionMismatch = errors.New("resource_version mismatch")

// ErrNotFound — Repository returns this when the target row does not exist
// and the operation did not use an OCC guard (so a 0-rows result is an
// unambiguous "missing", not a version conflict).
var ErrNotFound = errors.New("tenant not found")

// msgNoStorageMigration is what a caller reading a tenant's storage migration
// is told when none was ever started.
const msgNoStorageMigration = "no storage migration for this tenant"

// ErrStorageMigrationNotFound — Repository.GetStorageMigration returns this
// when the tenant has no migration: the migration is missing, which "tenant
// not found" misreported.
var ErrStorageMigrationNotFound = errors.New(msgNoStorageMigration)

// SlugHolder is what holds a tenant slug a create was refused, as the
// SLUG_TAKEN ErrorInfo names it under SlugHolderMetadataKey. The values are
// the reason's contract (common/v1/error_reason.proto) and what the
// TenantSlugHolder query returns.
type SlugHolder string

const (
	// SlugHolderLive is a tenant using the slug.
	SlugHolderLive SlugHolder = "live"
	// SlugHolderTrashed is a tenant in the trash.
	SlugHolderTrashed SlugHolder = "trashed"
	// SlugHolderRetired is a purged tenant, recorded in retired_tenant_slugs.
	SlugHolderRetired SlugHolder = "retired"
)

// SlugHolderMetadataKey is the SLUG_TAKEN ErrorInfo metadata key naming the
// holder.
const SlugHolderMetadataKey = "holder"

// slugTakenError is a refused slug and what holds it. Comparable, so each
// value below is a sentinel errors.Is matches and the registry keys on.
type slugTakenError struct {
	holder SlugHolder
	msg    string
}

func (e slugTakenError) Error() string { return e.msg }

// ErrorMetadata names the holder, for a client to say where the slug is.
func (e slugTakenError) ErrorMetadata() map[string]string {
	return map[string]string{SlugHolderMetadataKey: string(e.holder)}
}

// RetiredSlug is the slug of a purged tenant, kept so that it cannot come to
// name another.
type RetiredSlug struct {
	Slug           string
	FormerTenantID uuid.UUID
	RetiredAt      time.Time
	// ReleaseAt is when the worker releases it: RetiredAt plus
	// admin.tenants.slug_reservation_period. nil while that period is unset,
	// which keeps the slug until an operator releases it.
	ReleaseAt *time.Time
}

// withReleaseAt is r with ReleaseAt set from period; a nil period leaves it
// unset.
func (r RetiredSlug) withReleaseAt(period *time.Duration) RetiredSlug {
	if period == nil {
		r.ReleaseAt = nil
		return r
	}
	at := r.RetiredAt.Add(*period)
	r.ReleaseAt = &at
	return r
}

// ErrSlugNotRetired — Repository.ReleaseSlug returns this for a slug no purge
// recorded, or one already released.
var ErrSlugNotRetired = errors.New("tenant slug is not retired")

// ErrSlugConflict — Repository.Create returns this when the
// requested slug is already in use by another tenant.
var ErrSlugConflict error = slugTakenError{SlugHolderLive, "tenant slug already in use"}

// ErrSlugHeldInTrash — Repository.Create returns this, while slugs are
// reserved, for a slug a trashed tenant still holds: it may be restored, and
// until it is purged its slug names it in every policy and token.
var ErrSlugHeldInTrash error = slugTakenError{SlugHolderTrashed, "tenant slug is held by a tenant in the trash"}

// ErrSlugRetired — Repository.Create returns this, while slugs are reserved,
// for a slug a purged tenant held: policies, tokens and clients may still
// name it, and would name the new tenant instead. ReleaseTenantSlug frees it.
var ErrSlugRetired error = slugTakenError{SlugHolderRetired, "tenant slug belonged to a purged tenant and is reserved"}

// ErrTenantIDConflict — Repository.Create returns this when the
// caller-supplied tenant_id (UUID) collides with an existing row.
var ErrTenantIDConflict = errors.New("tenant_id already in use")

// ErrDisplayNameConflict — Repository.Create or Update returns this
// when the requested display_name collides with another tenant's.
// display_name is UNIQUE since the schema baseline (001_initial_schema.sql).
var ErrDisplayNameConflict = errors.New("display_name already in use")

// ErrAlreadyDeleted — Repository.SoftDelete returns this when the
// row is already trashed. Surfaced as FAILED_PRECONDITION so UI can
// distinguish a re-delete from a successful one.
var ErrAlreadyDeleted = errors.New("tenant already in trash")

// ErrNotTrashed — Repository.Restore returns this when the row is
// currently active. Surfaced as FAILED_PRECONDITION.
var ErrNotTrashed = errors.New("tenant is not in trash")

// ErrDefaultBindingBucketMissing — Repository.Create returns this
// when the (backend_id, bucket_name) supplied as default binding
// doesn't reference an existing buckets row. The FK check on
// tenant_default_bindings raises 23503; the adapter maps it here.
var ErrDefaultBindingBucketMissing = errors.New(
	"default binding bucket does not exist on the chosen backend")

// ErrTenantHasChildren — Repository.HardDelete returns this when the
// tenant still owns collections / objects (the FK is ON DELETE RESTRICT).
// Surfaced as FAILED_PRECONDITION with actionable text rather than a raw
// Postgres FK-violation string mapped to Internal.
var ErrTenantHasChildren = errors.New(
	"tenant still owns resources; remove them before purging it")

// ErrTenantHoldsLockedObjects — Repository.HardDelete returns this when an
// object the tenant owns is under a legal hold or an unexpired retention
// window. The database refuses it (061's tenants_purge_lock_guard), before
// any foreign key is consulted, so the refusal names the lock rather than
// whichever child table happened to be checked first. Surfaced as
// FAILED_PRECONDITION: the hold has to be lifted, or the window has to end.
var ErrTenantHoldsLockedObjects = errors.New(
	"tenant holds objects under legal hold or retention; it cannot be purged until they are released")

// Register this package's sentinels with the central error→Connect-code
// mapper (ADR-0002). Each maps consistently to one code across every RPC,
// so the per-handler if/else ladders collapse to apiutil.MapError(err).
func init() {
	apiutil.RegisterError(ErrVersionMismatch, connect.CodeAborted, commonv1.ErrorReason_ERROR_REASON_VERSION_CONFLICT)
	apiutil.RegisterError(ErrNotFound, connect.CodeNotFound, commonv1.ErrorReason_ERROR_REASON_NOT_FOUND)
	apiutil.RegisterError(ErrStorageMigrationNotFound, connect.CodeNotFound, commonv1.ErrorReason_ERROR_REASON_NOT_FOUND)
	apiutil.RegisterError(ErrTenantMigrating, connect.CodeFailedPrecondition, commonv1.ErrorReason_ERROR_REASON_TENANT_HAS_CHILDREN)
	apiutil.RegisterError(ErrStorageMigrationNotCancellable, connect.CodeFailedPrecondition, commonv1.ErrorReason_ERROR_REASON_FAILED_PRECONDITION)
	apiutil.RegisterError(ErrSlugConflict, connect.CodeAlreadyExists, commonv1.ErrorReason_ERROR_REASON_SLUG_TAKEN)
	apiutil.RegisterError(ErrSlugHeldInTrash, connect.CodeAlreadyExists, commonv1.ErrorReason_ERROR_REASON_SLUG_TAKEN)
	apiutil.RegisterError(ErrSlugRetired, connect.CodeAlreadyExists, commonv1.ErrorReason_ERROR_REASON_SLUG_TAKEN)
	apiutil.RegisterError(ErrTenantIDConflict, connect.CodeAlreadyExists, commonv1.ErrorReason_ERROR_REASON_TENANT_ID_TAKEN)
	apiutil.RegisterError(ErrDisplayNameConflict, connect.CodeAlreadyExists, commonv1.ErrorReason_ERROR_REASON_DISPLAY_NAME_TAKEN)
	apiutil.RegisterError(ErrAlreadyDeleted, connect.CodeFailedPrecondition, commonv1.ErrorReason_ERROR_REASON_TENANT_ALREADY_DELETED)
	apiutil.RegisterError(ErrNotTrashed, connect.CodeFailedPrecondition, commonv1.ErrorReason_ERROR_REASON_TENANT_NOT_TRASHED)
	apiutil.RegisterError(ErrDefaultBindingBucketMissing, connect.CodeInvalidArgument, commonv1.ErrorReason_ERROR_REASON_DEFAULT_BINDING_BUCKET_MISSING)
	apiutil.RegisterError(ErrTenantHasChildren, connect.CodeFailedPrecondition, commonv1.ErrorReason_ERROR_REASON_TENANT_HAS_CHILDREN)
	// A locked object is a child the tenant still has; the reason is the same.
	apiutil.RegisterError(ErrTenantHoldsLockedObjects, connect.CodeFailedPrecondition, commonv1.ErrorReason_ERROR_REASON_TENANT_HAS_CHILDREN)
}
