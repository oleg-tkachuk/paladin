// Package batch implements the BatchService business logic.
//
// Batch RPCs return a long-running Operation (AIP-151). The actual work
// happens in a background worker consuming the operations table. Handlers
// validate, authorize, and enqueue — they never block on backend calls.
package batchh

import (
	"context"
	"encoding/json"
	"fmt"
	"uuid"

	"connectrpc.com/connect/v2"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

type BatchDeleteArgs struct {
	TenantID   uuid.UUID
	Collection string
	ObjectIDs  []uuid.UUID
	// Permanent selects hard deletion — bytes and row — over the default
	// soft delete, honouring each object's lock exactly as DeleteObject
	// does. There is deliberately no batch equivalent of
	// bypass_governance_retention: one call that overrode compliance locks
	// on up to 10k objects is a different kind of authority from one that
	// overrides a single object's, and a locked object simply lands in the
	// per-object failure list instead.
	Permanent bool
	// Filter selects the objects instead of ObjectIDs: a CEL expression over
	// ObjectSchema, expanded into ObjectIDs when the batch is accepted and
	// kept in the operation's metadata as the caller wrote it.
	Filter string
}

type BatchCopyArgs struct {
	TenantID      uuid.UUID
	SrcCollection string
	DstCollection string
	ObjectIDs     []uuid.UUID
	KeyPrefix     string // optional destination prefix
	// Filter selects the objects instead of ObjectIDs: a CEL expression over
	// ObjectSchema, expanded into ObjectIDs when the batch is accepted and
	// kept in the operation's metadata as the caller wrote it.
	Filter string
}

type BatchUpdateTagsArgs struct {
	TenantID   uuid.UUID
	Collection string
	ObjectIDs  []uuid.UUID
	Tags       map[string]string
	// Replace selects wholesale replacement over per-key merge. The request
	// has carried this flag all along and nothing read it: the executor
	// always replaced, so the DEFAULT call — replace=false, meaning merge —
	// silently dropped every tag the caller did not restate.
	Replace bool
	// Filter selects the objects instead of ObjectIDs: a CEL expression over
	// ObjectSchema, expanded into ObjectIDs when the batch is accepted and
	// kept in the operation's metadata as the caller wrote it.
	Filter string
}

type BatchRestoreObjectsArgs struct {
	TenantID   uuid.UUID
	Collection string
	ObjectIDs  []uuid.UUID
	// Filter selects the objects instead of ObjectIDs: a CEL expression over
	// ObjectSchema, expanded into ObjectIDs when the batch is accepted and
	// kept in the operation's metadata as the caller wrote it.
	Filter string
}

// Submitter records LROs. Provided by the operation package.
type Submitter interface {
	Submit(ctx context.Context, opType string, metadata []byte) (uuid.UUID, error)
}

// BucketResolver resolves an object-key to its physical (backend, bucket) so
// the SUBMIT-time Cedar check can enforce bucket:/collection: PAT scopes.
//
// This matters because the batch WORKER does NOT re-check Cedar per object
// (see internal/worker/operations/batch_copy.go — "Per-object Cedar would be
// defence-in-depth; not free in latency"): the submit-time object-key check is
// the sole Cedar gate for a batch, so its Resource must carry the bucket or a
// bucket:/collection:-scoped PAT is fail-closed on its own object-keys. The
// object repository (object.Repository) satisfies this.
type BucketResolver interface {
	LookupBucket(ctx context.Context, tenantID uuid.UUID, collection string, access bucketgate.Access) (backendID, bucket string, err error)
}

// ObjectFinder reads the objects a batch names by id, as the worker does.
type ObjectFinder interface {
	FindByIDs(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]objecth.Object, error)
	// ListObjects reads a collection's objects a page at a time, narrowed by
	// a filter as a listing is: how a filter selection is expanded.
	ListObjects(ctx context.Context, args objecth.ListObjectsArgs) ([]objecth.Object, string, error)
}

type Handler struct {
	submitter Submitter
	policy    cedar.Authorizer
	buckets   BucketResolver
	objects   ObjectFinder
	// cel compiles a filter selection.
	cel *cel.Evaluator
	log *zap.Logger
}

// SetLogger sets where each submitted batch is recorded. Unset, nothing is.
func (h *Handler) SetLogger(l *zap.Logger) { h.log = l }

func NewHandler(submitter Submitter, policy cedar.Authorizer, buckets BucketResolver, objects ObjectFinder) *Handler {
	return &Handler{submitter: submitter, policy: policy, buckets: buckets, objects: objects, cel: cel.NewEvaluator(), log: zap.NewNop()}
}

// BatchDelete validates and enqueues an async delete across up to 10k objects.
// Returns the operation_id to poll via GetOperation.
func (h *Handler) BatchDelete(ctx context.Context, args BatchDeleteArgs) (uuid.UUID, error) {
	tenantID, p, err := apiutil.ActingContext(ctx)
	if err != nil {
		return uuid.Nil(), err
	}
	args.TenantID = tenantID
	// Collection-level authorization, and the ONLY authorization this batch
	// gets. The comment here used to promise a per-object Cedar check inside
	// the worker; the worker has never done one, and batch_copy.go documents
	// why it deliberately does not — the caveat scope is identical for every
	// row, so per-row Cedar buys defence in depth at a latency cost across up
	// to 10k objects. Saying it happens when it does not is worse than either
	// choice, because a reader counts on a second line of defence.
	if err := h.authorize(ctx, p, tenantID, args.Collection, cedar.ActionDeleteObject, bucketgate.DeleteAccess(args.Permanent)); err != nil {
		return uuid.Nil(), err
	}
	if args.ObjectIDs, err = h.selected(ctx, OpBatchDelete, tenantID, args.Collection, args.ObjectIDs, args.Filter, statemachine.StateAvailable); err != nil {
		return uuid.Nil(), err
	}
	if err := h.assertOnObjects(ctx, tenantID, args.Collection, args.ObjectIDs, limes.OpDelete); err != nil {
		return uuid.Nil(), err
	}
	md, err := json.Marshal(args)
	if err != nil {
		return uuid.Nil(), rpcerr.New(connect.CodeInternal, fmt.Errorf("marshal BatchDelete args: %w", err))
	}
	return h.chargeAndSubmit(ctx, OpBatchDelete, md)
}

func (h *Handler) BatchCopy(ctx context.Context, args BatchCopyArgs) (uuid.UUID, error) {
	tenantID, p, err := apiutil.ActingContext(ctx)
	if err != nil {
		return uuid.Nil(), err
	}
	args.TenantID = tenantID
	// Each copy's key is checked by the worker; a prefix no key can follow
	// is refused here, before anything is charged.
	if err := objecth.AdmitKeyPrefix(objecth.FieldDestinationKeyPrefix, args.KeyPrefix); err != nil {
		h.log.Warn("batch not submitted", zap.String(fieldOpType, OpBatchCopy),
			zap.String(fieldTenantID, tenantID.String()), zap.Error(err))
		return uuid.Nil(), err
	}
	// Require copy on source and put on destination — collection-level check.
	if err := h.authorize(ctx, p, tenantID, args.SrcCollection, cedar.ActionCopyObject, bucketgate.Read); err != nil {
		return uuid.Nil(), err
	}
	if err := h.authorize(ctx, p, tenantID, args.DstCollection, cedar.ActionPutObject, bucketgate.BytesWrite); err != nil {
		return uuid.Nil(), err
	}
	if args.ObjectIDs, err = h.selected(ctx, OpBatchCopy, tenantID, args.SrcCollection, args.ObjectIDs, args.Filter, statemachine.StateAvailable); err != nil {
		return uuid.Nil(), err
	}
	if err := h.assertCopy(ctx, tenantID, args); err != nil {
		return uuid.Nil(), err
	}
	md, err := json.Marshal(args)
	if err != nil {
		return uuid.Nil(), rpcerr.New(connect.CodeInternal, fmt.Errorf("marshal BatchCopy args: %w", err))
	}
	return h.chargeAndSubmit(ctx, OpBatchCopy, md)
}

func (h *Handler) BatchUpdateTags(ctx context.Context, args BatchUpdateTagsArgs) (uuid.UUID, error) {
	tenantID, p, err := apiutil.ActingContext(ctx)
	if err != nil {
		return uuid.Nil(), err
	}
	args.TenantID = tenantID
	if err := h.authorize(ctx, p, tenantID, args.Collection, cedar.ActionUpdateObject, bucketgate.MetadataWrite); err != nil {
		return uuid.Nil(), err
	}
	if args.ObjectIDs, err = h.selected(ctx, OpBatchUpdateTags, tenantID, args.Collection, args.ObjectIDs, args.Filter, statemachine.StateAvailable); err != nil {
		return uuid.Nil(), err
	}
	if err := h.assertOnObjects(ctx, tenantID, args.Collection, args.ObjectIDs, auth.OpTag); err != nil {
		return uuid.Nil(), err
	}
	md, err := json.Marshal(args)
	if err != nil {
		return uuid.Nil(), rpcerr.New(connect.CodeInternal, fmt.Errorf("marshal BatchUpdateTags args: %w", err))
	}
	return h.chargeAndSubmit(ctx, OpBatchUpdateTags, md)
}

func (h *Handler) BatchRestoreObjects(ctx context.Context, args BatchRestoreObjectsArgs) (uuid.UUID, error) {
	tenantID, p, err := apiutil.ActingContext(ctx)
	if err != nil {
		return uuid.Nil(), err
	}
	args.TenantID = tenantID
	if err := h.authorize(ctx, p, tenantID, args.Collection, cedar.ActionRestoreObject, bucketgate.MetadataWrite); err != nil {
		return uuid.Nil(), err
	}
	if args.ObjectIDs, err = h.selected(ctx, OpBatchRestoreObjects, tenantID, args.Collection, args.ObjectIDs, args.Filter, statemachine.StateDeleted); err != nil {
		return uuid.Nil(), err
	}
	// Restoring a soft-deleted object is a write to the lifecycle —
	// the operator authority required mirrors the put path.
	if err := h.assertOnObjects(ctx, tenantID, args.Collection, args.ObjectIDs, limes.OpPut); err != nil {
		return uuid.Nil(), err
	}
	md, _ := json.Marshal(args)
	return h.chargeAndSubmit(ctx, OpBatchRestoreObjects, md)
}

// batchObjects is what a batch will act on: the objects of collection among
// ids, read and filtered as the worker reads them. Ids missing here are left
// for the worker to report as not found.
func (h *Handler) batchObjects(ctx context.Context, tenantID uuid.UUID, collection string, ids []uuid.UUID) ([]objecth.Object, error) {
	if h.objects == nil {
		h.log.Error(msgNoObjectFinder, bindingFields(tenantID, collection)...)
		return nil, wiringFault()
	}
	found, err := h.objects.FindByIDs(ctx, tenantID, ids)
	if err != nil {
		return nil, apiutil.MapError(fmt.Errorf("batch lookup: %w", err))
	}
	objs := make([]objecth.Object, 0, len(found))
	for _, o := range found {
		if o.Collection == collection {
			objs = append(objs, o)
		}
	}
	return objs, nil
}

// errNothingInScope refuses a resource-restricted capability a batch that
// would act on none of its objects: nothing in it is shown to be in scope, so
// the capability is refused as it would be any unbound operation. Missing ids
// are otherwise the worker's to report, per object.
func errNothingInScope(collection string) error {
	return rpcerr.New(connect.CodePermissionDenied, fmt.Errorf("%w: none of object_ids is an object of collection %q", limes.ErrResourceNotAllowed, collection))
}

// assertOnObjects checks the capability on ctx, if any, for op over a batch.
// A capability that is not resource-restricted needs only the op, and nothing
// is read. A restricted one is checked against each object the batch will act
// on; the batch names them by id, so they are read to learn their URIs.
func (h *Handler) assertOnObjects(ctx context.Context, tenantID uuid.UUID, collection string, ids []uuid.UUID, op limes.Op) error {
	cap, ok := auth.CapabilityFromContext(ctx)
	if !ok || !cap.Caveats.RestrictsResources() {
		return auth.AssertCapabilityOp(ctx, op, "")
	}
	objs, err := h.batchObjects(ctx, tenantID, collection, ids)
	if err != nil {
		return err
	}
	if len(objs) == 0 {
		return errNothingInScope(collection)
	}
	for _, o := range objs {
		uri := objecth.CapabilityObjectURI(tenantID, o.Collection, o.Key)
		if err := auth.AssertCapabilityOpOnObject(ctx, op, uri, len(o.Taint) > 0); err != nil {
			return err
		}
	}
	return nil
}

// assertCopy checks the capability on ctx, if any, for a BatchCopy: get on
// each source and put on each destination. The sources are read whatever the
// capability's resource caveats, because a copy reads them: a capability not
// allowed tainted reads must not copy a tainted object where it can read it.
func (h *Handler) assertCopy(ctx context.Context, tenantID uuid.UUID, args BatchCopyArgs) error {
	cap, ok := auth.CapabilityFromContext(ctx)
	if !ok {
		return nil
	}
	objs, err := h.batchObjects(ctx, tenantID, args.SrcCollection, args.ObjectIDs)
	if err != nil {
		return err
	}
	if len(objs) == 0 {
		if cap.Caveats.RestrictsResources() {
			return errNothingInScope(args.SrcCollection)
		}
		if err := auth.AssertCapabilityOp(ctx, limes.OpGet, ""); err != nil {
			return err
		}
		return auth.AssertCapabilityOp(ctx, limes.OpPut, "")
	}
	for _, o := range objs {
		src := objecth.CapabilityObjectURI(tenantID, o.Collection, o.Key)
		if err := auth.AssertCapabilityOpOnObject(ctx, limes.OpGet, src, len(o.Taint) > 0); err != nil {
			return err
		}
	}
	// Put last: the op asserted last is the one a charge is attributed to.
	for _, o := range objs {
		// The worker writes each copy at KeyPrefix + the source key.
		dst := objecth.CapabilityObjectURI(tenantID, args.DstCollection, args.KeyPrefix+o.Key)
		if err := auth.AssertCapabilityOpOnObject(ctx, limes.OpPut, dst, false); err != nil {
			return err
		}
	}
	return nil
}

// authorize runs the submit-time Cedar check for ONE target object-key. It
// resolves that object-key's bucket and injects it so bucket:/collection: PAT
// scopes enforce — a scoped principal is admitted on its own object-key(s) and
// DENIED when a target is off-scope. Each Batch RPC calls this per object-key
// (BatchCopy: src + dst); any denial short-circuits the whole submit.
//
// access says what the batch does to the collection, and so how its binding
// resolves (binding).
func (h *Handler) authorize(ctx context.Context, p *auth.Principal, tenantID uuid.UUID, collection string, action cedar.Action, access bucketgate.Access) error {
	backendID, bucket, err := h.binding(ctx, tenantID, collection, access)
	if err != nil {
		return err
	}
	return apiutil.Decide(ctx, h.policy, apiutil.CedarPrincipal(p), action,
		&cedar.Resource{TenantID: tenantID, Collection: collection, BackendID: backendID, BucketName: bucket},
		cedar.RequestContext{})
}

// The lines of a handler built without a dependency the batch needs: no
// bucket resolver, without which the write gate cannot be asked, or no
// object finder. Both are the wiring's fault — NewHandler is given both in
// every deployment (wire.ProvideBatchHandler) — and never the caller's.
const (
	msgNoBucketResolver = "batch not submitted: no bucket resolver wired"
	msgNoObjectFinder   = "batch not submitted: no object finder wired"
)

// msgServerFault is what a caller is told of a batch a wiring fault kept
// from being submitted: the cause is the server's, and is logged instead.
const msgServerFault = "the batch could not be submitted: the server is at fault"

// wiringFault is Internal with msgServerFault.
func wiringFault() error {
	return connect.NewError(connect.CodeInternal, msgServerFault)
}

// FaultMessages is every message a batch is answered with for the server's
// own fault, outside MapError.
func FaultMessages() []string {
	return []string{msgServerFault}
}

// The lines binding leaves.
const (
	msgSourceUnresolved = "batch source binding unresolved; authorizing without it"
	msgBindingUnread    = "batch not submitted: bucket binding unreadable"
	msgGateRefused      = "batch refused by the bucket gate"
)

// The log keys this package writes.
const (
	fieldTenantID   = "tenant_id"
	fieldCollection = "collection"
	fieldCode       = "code"
	fieldOpType     = "op_type"
	fieldOperation  = "operation_id"
)

// bindingFields names the collection a binding line is about.
func bindingFields(tenantID uuid.UUID, collection string) []zap.Field {
	return []zap.Field{zap.String(fieldTenantID, tenantID.String()), zap.String(fieldCollection, collection)}
}

// binding resolves collection's (backend, bucket) for the submit-time check.
//
// A collection the batch only reads (a copy's source) resolves best-effort, as
// the single-object reads do: a failure, or no resolver wired, emits no bucket
// scope key and is warned about, which leaves a scoped principal fail-closed
// and an unscoped one unaffected. A collection the batch writes goes through
// the write gate and fails closed, so the batch answers the bucket's state as
// the single-object write does and is never submitted on an empty binding.
func (h *Handler) binding(ctx context.Context, tenantID uuid.UUID, collection string, access bucketgate.Access) (backendID, bucket string, err error) {
	if access == bucketgate.Read {
		if h.buckets == nil {
			return "", "", nil
		}
		backendID, bucket, err = h.buckets.LookupBucket(ctx, tenantID, collection, bucketgate.Read)
		if err != nil {
			h.log.Warn(msgSourceUnresolved, append(bindingFields(tenantID, collection), zap.Error(err))...)
			return "", "", nil
		}
		return backendID, bucket, nil
	}
	if h.buckets == nil {
		h.log.Error(msgNoBucketResolver, bindingFields(tenantID, collection)...)
		return "", "", wiringFault()
	}
	backendID, bucket, err = h.buckets.LookupBucket(ctx, tenantID, collection, access)
	if err != nil {
		mapped := objecth.MapResolveErr(err)
		code := connect.CodeOf(mapped)
		fields := append(bindingFields(tenantID, collection), zap.String(fieldCode, code.String()), zap.Error(err))
		if code == connect.CodeInternal {
			h.log.Error(msgBindingUnread, fields...)
		} else {
			h.log.Warn(msgGateRefused, fields...)
		}
		return "", "", mapped
	}
	return backendID, bucket, nil
}

// chargeAndSubmit charges the per-request capability budget BEFORE
// enqueuing the operation. Order matters: an over-budget caller
// must NOT leave a dangling PENDING row that the runner will then
// pick up and execute. ChargeRequest is a no-op when no capability
// is on context (JWT path) or when cfg.Capability.ChargePerRequest
// is 0 (default), so the JWT/unmetered call shape is unchanged.
func (h *Handler) chargeAndSubmit(ctx context.Context, opType string, md []byte) (uuid.UUID, error) {
	if err := auth.ChargeRequest(ctx); err != nil {
		return uuid.Nil(), err
	}
	id, err := h.submitter.Submit(ctx, opType, md)
	if err != nil {
		// The submitter logs its own store failure; this is the batch's.
		h.log.Warn("batch not submitted", zap.String(fieldOpType, opType), zap.Error(err))
		return uuid.Nil(), err
	}
	fields := []zap.Field{zap.String(fieldOpType, opType), zap.String(fieldOperation, id.String())}
	if tenant, terr := auth.EffectiveTenant(ctx); terr == nil {
		fields = append(fields, zap.String(fieldTenantID, tenant.String()))
	}
	h.log.Info("batch submitted", fields...)
	return id, nil
}

// maxBatchSize caps the number of objects per BatchXxx call.
const maxBatchSize = 10_000

// Compile-time check: the operation package provides a compatible Submitter.
var _ Submitter = (*operationh.Handler)(nil)
