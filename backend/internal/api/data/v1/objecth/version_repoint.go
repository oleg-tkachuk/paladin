package objecth

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

// An object can be moved off its newest version (ADR-0054, stage 3b):
// RestoreObjectVersion makes an older version with bytes current again, and
// DeleteObjectVersion removes one version and owes its bytes. A restore is
// authorized as a write of the object and no lock blocks it, since it
// changes which version is current and no version's bytes; a delete is
// authorized as a delete of the object, and a version's lock refuses it as
// it refuses DeleteObject (ADR-0013).

// VersionRepointer moves an object's current version.
// *statemachine.Transitioner is the production one.
type VersionRepointer interface {
	RestoreVersionInTx(ctx context.Context, objectID, versionID uuid.UUID, expectedRV int64,
		onRestored func(ctx context.Context, tx pgx.Tx) error) (bool, error)
	DeleteVersionInTx(ctx context.Context, objectID, versionID uuid.UUID, expectedRV int64, bypassGovernance bool,
		checkReplacement func(ctx context.Context, storageKey string) error,
		onDeleted func(ctx context.Context, tx pgx.Tx, d statemachine.VersionDeletion) error) (statemachine.VersionDeletion, error)
}

// SetVersionRepoints wires what RestoreObjectVersion and DeleteObjectVersion
// move the object's current version with. Unwired, both refuse as a wiring
// defect.
func (h *Handler) SetVersionRepoints(r VersionRepointer) { h.repoints = r }

// The refusals of a restore or a delete of a version.
const (
	msgVersionIsMarker  = "the version is a delete marker; RestoreObject drops it"
	msgVersionNoBytes   = "the version has no bytes of its own to restore"
	msgVersionTrashed   = "the object is in the trash; restore it with RestoreObject first"
	msgLastVersionBytes = "the version is the object's last one with bytes; delete the object with DeleteObject"
	msgVersionBytesGone = "the version's bytes are not in the object's bucket"
)

// errVersionRepointsUnwired is a restore or delete of a version on a handler
// no state machine is wired to for it: a wiring defect, not the caller's.
var errVersionRepointsUnwired = errors.New("version restores and deletes: no state machine is wired")

// The payload fields of a version event: the version it is about, and the
// version the object reads as after it, when that moved.
const (
	payloadVersionID        = eventtype.PayloadVersionID
	payloadCurrentVersionID = "current_version_id"
)

// RestoreObjectVersion makes the version name names the object's current
// one again, if the object is still at resourceVersion, and returns the
// object as it then reads.
func (h *Handler) RestoreObjectVersion(ctx context.Context, name, resourceVersion string) (_ *Object, err error) {
	defer func() {
		logOutcome(ctx, h.log, opRestoreVersion, zapcore.InfoLevel, err, zap.String(fieldVersion, name))
	}()
	expected, err := requiredResourceVersion(resourceVersion)
	if err != nil {
		return nil, err
	}
	r, err := h.versionRequest(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := auth.AssertCapabilityOp(ctx, limes.OpPut, r.objectURI()); err != nil {
		return nil, err
	}
	backendID, bucket, err := writeBinding(ctx, h.repo, r.tenantID, r.parent.Collection, bucketgate.BytesWrite)
	if err != nil {
		return nil, err
	}
	if err := h.authorize(ctx, r.principal, r.tenantID, r.resource(backendID, bucket),
		cedar.ActionPutObject, r.parent.SizeBytes, r.parent.ContentType); err != nil {
		return nil, err
	}
	v, err := h.repointedVersion(ctx, r)
	if err != nil {
		return nil, err
	}
	if !v.HasBytes() {
		return nil, rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionNoBytes), commonv1.ErrorReason_ERROR_REASON_OBJECT_VERSION_STATE)
	}
	if err := h.versionBytesPresent(ctx, r.tenantID, r.parent, v.StorageKey); err != nil {
		return nil, err
	}
	okPrefix := h.canonicalObjectPrefix(ctx, opRestoreVersion, r.tenantID, r.parent.Collection)
	_, err = h.repoints.RestoreVersionInTx(ctx, r.parent.ObjectID, v.VersionID, expected, func(ctx context.Context, tx pgx.Tx) error {
		return h.dispatchEventTx(ctx, tx, r.tenantID, eventtype.ObjectVersionRestored,
			objectResourceNameFrom(okPrefix, r.tenantID, r.parent.Collection, r.parent.Key),
			objectEventPayload(r.tenantID, r.parent.Collection, r.parent.Key, r.parent.ObjectID, map[string]any{
				payloadVersionID: v.VersionID.String(),
			}))
	})
	if err != nil {
		return nil, repointError(err)
	}
	return h.reread(ctx, r.tenantID, r.parent)
}

// DeleteObjectVersion deletes the version name names, if the object is still
// at resourceVersion, and returns the object as it then reads. bypassGovernance
// lets a caller holding the bypass role through a GOVERNANCE retention.
func (h *Handler) DeleteObjectVersion(ctx context.Context, name, resourceVersion string, bypassGovernance bool) (_ *Object, err error) {
	defer func() {
		logOutcome(ctx, h.log, opDeleteVersion, zapcore.InfoLevel, err,
			zap.String(fieldVersion, name), zap.Bool(fieldBypassGovernance, bypassGovernance))
	}()
	expected, err := requiredResourceVersion(resourceVersion)
	if err != nil {
		return nil, err
	}
	r, err := h.versionRequest(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := auth.AssertCapabilityOp(ctx, limes.OpDelete, r.objectURI()); err != nil {
		return nil, err
	}
	// The version's bytes are removed, so the delete is a write of bytes.
	backendID, bucket, err := writeBinding(ctx, h.repo, r.tenantID, r.parent.Collection, bucketgate.DeleteAccess(true))
	if err != nil {
		return nil, err
	}
	if err := h.authorize(ctx, r.principal, r.tenantID, r.resource(backendID, bucket),
		cedar.ActionDeleteObject, r.parent.SizeBytes, r.parent.ContentType); err != nil {
		return nil, err
	}
	if err := h.assertBypassAllowed(r.principal, bypassGovernance); err != nil {
		return nil, err
	}
	v, err := h.repointedVersion(ctx, r)
	if err != nil {
		return nil, err
	}
	if err := h.versionLockRefusal(ctx, v.VersionID, bypassGovernance); err != nil {
		return nil, err
	}
	okPrefix := h.canonicalObjectPrefix(ctx, opDeleteVersion, r.tenantID, r.parent.Collection)
	_, err = h.repoints.DeleteVersionInTx(ctx, r.parent.ObjectID, v.VersionID, expected, bypassGovernance,
		func(ctx context.Context, storageKey string) error {
			return h.versionBytesPresent(ctx, r.tenantID, r.parent, storageKey)
		},
		func(ctx context.Context, tx pgx.Tx, d statemachine.VersionDeletion) error {
			if err := h.repo.OweMigrationCopiesTx(ctx, tx, r.tenantID, r.parent.ObjectID); err != nil {
				return err
			}
			return h.dispatchEventTx(ctx, tx, r.tenantID, eventtype.ObjectVersionDeleted,
				objectResourceNameFrom(okPrefix, r.tenantID, r.parent.Collection, r.parent.Key),
				objectEventPayload(r.tenantID, r.parent.Collection, r.parent.Key, r.parent.ObjectID, versionDeletedPayload(v.VersionID, d)))
		})
	if err != nil {
		return nil, repointError(err)
	}
	h.creditDeletedVersion(ctx, r.parent, v)
	return h.reread(ctx, r.tenantID, r.parent)
}

// creditDeletedVersion gives back the bytes of a deleted version that had
// any: a version stores bytes in the quota (ADR-0054), and its delete is the
// moment they stop counting. Lossy as the charge is; the reconciler corrects
// a dropped credit.
func (h *Handler) creditDeletedVersion(ctx context.Context, parent Object, v ObjectVersion) {
	if h.quota == nil || v.StorageKey == "" {
		return
	}
	LogSideEffect(ctx, EffectQuota, parent.ObjectID, h.quota.OnVersionDeleted(ctx, parent.TenantID, parent.ObjectID, v.SizeBytes))
}

// versionDeletedPayload names the version deleted and, when the delete moved
// the object off it, the version the object now reads as.
func versionDeletedPayload(deleted uuid.UUID, d statemachine.VersionDeletion) map[string]any {
	out := map[string]any{payloadVersionID: deleted.String()}
	if d.CurrentVersionID != uuid.Nil() {
		out[payloadCurrentVersionID] = d.CurrentVersionID.String()
	}
	return out
}

// versionCall is a restore or a delete of a version: who asks, and the
// object and version its name names.
type versionCall struct {
	tenantID  uuid.UUID
	principal *auth.Principal
	parent    Object
	versionID uuid.UUID
}

// objectURI is the resource a capability names the call's object by.
func (r versionCall) objectURI() string {
	return paladin.ObjectResource(r.tenantID.String(), r.parent.Collection, r.parent.Key)
}

// resource is the call's object as Cedar decides on it, in the bucket the
// call's binding resolved.
func (r versionCall) resource(backendID, bucket string) *cedar.Resource {
	return &cedar.Resource{
		TenantID: r.tenantID, Collection: r.parent.Collection, Key: r.parent.Key,
		BackendID: backendID, BucketName: bucket,
		ContentType: r.parent.ContentType, SizeBytes: r.parent.SizeBytes, Tags: r.parent.Tags,
	}
}

// versionRequest resolves who asks and the object a version name names.
func (h *Handler) versionRequest(ctx context.Context, name string) (versionCall, error) {
	tenantID, principal, err := apiutil.ActingContext(ctx)
	if err != nil {
		return versionCall{}, err
	}
	parsed, err := parseVersionName(name)
	if err != nil {
		return versionCall{}, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	if h.repoints == nil || h.versionGetter() == nil {
		return versionCall{}, rpcerr.New(connect.CodeInternal, errVersionRepointsUnwired)
	}
	parent, err := h.repo.FindByName(ctx, tenantID, parsed.collection, parsed.objectID.String())
	if err != nil {
		return versionCall{}, objectLookupError(err)
	}
	return versionCall{tenantID: tenantID, principal: principal, parent: parent, versionID: parsed.versionID}, nil
}

// repointedVersion reads the version an authorized call names. The object
// must be AVAILABLE and the version one of its versions that is not a
// delete marker.
func (h *Handler) repointedVersion(ctx context.Context, r versionCall) (ObjectVersion, error) {
	v, err := h.versionGetter().Get(ctx, r.versionID)
	if errors.Is(err, ErrVersionNotFound) || (err == nil && v.ObjectID != r.parent.ObjectID) {
		return ObjectVersion{}, connect.NewError(connect.CodeNotFound, msgVersionNotOfObject)
	}
	if err != nil {
		return ObjectVersion{}, rpcerr.New(connect.CodeInternal, fmt.Errorf("read version %s: %w", r.versionID, err))
	}
	if r.parent.State != statemachine.StateAvailable {
		return ObjectVersion{}, rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionTrashed), commonv1.ErrorReason_ERROR_REASON_OBJECT_STATE)
	}
	if v.IsDeleteMarker {
		return ObjectVersion{}, rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionIsMarker), commonv1.ErrorReason_ERROR_REASON_OBJECT_VERSION_STATE)
	}
	return v, nil
}

// versionBytesPresent refuses to make the object read as storageKey when
// the bucket its bytes are in has nothing there: a storage migration before
// it moved every version (ADR-0054, stage 4b) left older versions' bytes in
// the bucket it emptied.
func (h *Handler) versionBytesPresent(ctx context.Context, tenantID uuid.UUID, parent Object, storageKey string) error {
	at, err := parent.Stored.At(tenantID, parent.Collection, parent.Key, storageKey, bucketgate.Read) // a HEAD; the write gate was passed already
	if err != nil {
		return MapResolveErr(err)
	}
	_, _, _, _, err = h.storage.Head(ctx, at.BackendID, at.Bucket, at.Path, parent.ChecksumAlgo)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrStoredObjectNotFound):
		return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionBytesGone), commonv1.ErrorReason_ERROR_REASON_OBJECT_BYTES_MISSING).WithCause(err)
	default:
		return connect.NewError(connect.CodeUnavailable, msgBytesUnchecked).WithCause(fmt.Errorf("check the version's bytes: %w", err))
	}
}

// versionLockRefusal refuses the delete of a version a lock still holds,
// with the lock's reason. The delete's own SQL refuses it anyway
// (enforce_object_lock_retention); this says why. A lock that cannot be
// read is logged and left to that SQL.
func (h *Handler) versionLockRefusal(ctx context.Context, versionID uuid.UUID, bypassGovernance bool) error {
	if h.versions == nil || h.versions.locks == nil {
		return nil
	}
	lock, err := h.versions.locks.GetByVersion(ctx, versionID)
	if err != nil {
		logger.FromContext(ctx).Warn("version lock pre-check failed; relying on the delete's SQL guard",
			zap.String(fieldVersionID, versionID.String()), zap.Error(err))
		return nil
	}
	if lock.Active(time.Now(), bypassGovernance) {
		return rpcerr.WithReason(connect.Errorf(connect.CodeFailedPrecondition, "cannot delete the version: %s", lock.Reason()), commonv1.ErrorReason_ERROR_REASON_OBJECT_LOCKED)
	}
	return nil
}

// reread is the object as it reads after a repoint committed.
func (h *Handler) reread(ctx context.Context, tenantID uuid.UUID, parent Object) (*Object, error) {
	fresh, err := h.repo.FindByName(ctx, tenantID, parent.Collection, parent.ObjectID.String())
	if err != nil {
		return nil, rpcerr.New(connect.CodeInternal, fmt.Errorf("read the object back: %w", err))
	}
	return &fresh, nil
}

// repointError is the answer to a repoint the state machine refused: the
// version or the object changed since they were read. An error the
// replacement check returned is passed through as it is.
func repointError(err error) error {
	var cerr *connect.Error
	switch {
	case errors.As(err, &cerr):
		return err
	case errors.Is(err, statemachine.ErrConflict):
		return rpcerr.WithReason(connect.NewError(connect.CodeAborted, err.Error()), commonv1.ErrorReason_ERROR_REASON_VERSION_CONFLICT).WithCause(err)
	case errors.Is(err, statemachine.ErrNotFound), errors.Is(err, statemachine.ErrVersionNotFound):
		return connect.NewError(connect.CodeNotFound, msgVersionNotOfObject).WithCause(err)
	case errors.Is(err, statemachine.ErrObjectNotAvailable):
		return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionTrashed), commonv1.ErrorReason_ERROR_REASON_OBJECT_STATE).WithCause(err)
	case errors.Is(err, statemachine.ErrVersionIsDeleteMarker):
		return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionIsMarker), commonv1.ErrorReason_ERROR_REASON_OBJECT_VERSION_STATE).WithCause(err)
	case errors.Is(err, statemachine.ErrVersionHasNoBytes):
		return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionNoBytes), commonv1.ErrorReason_ERROR_REASON_OBJECT_VERSION_STATE).WithCause(err)
	case errors.Is(err, statemachine.ErrLastVersionWithBytes):
		return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgLastVersionBytes), commonv1.ErrorReason_ERROR_REASON_OBJECT_VERSION_STATE).WithCause(err)
	case errors.Is(err, statemachine.ErrVersionLocked):
		return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, err.Error()), commonv1.ErrorReason_ERROR_REASON_OBJECT_LOCKED).WithCause(err)
	default:
		return rpcerr.New(connect.CodeInternal, err)
	}
}
