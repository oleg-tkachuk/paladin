package objecth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

// An upload to a key that already exists, in a bucket with versioning on,
// is a new version of the object there (ADR-0054, stage 2a): a PENDING
// version under a key of its own, "<tenant>/_<version id>/<key>", which its
// URL is signed for. The promote that confirms the bytes makes it current
// (statemachine.PromoteVersionInTx). A presigned PUT can therefore never
// write over another version's bytes, and two concurrent uploads each make
// a version; the later promote is current.

// PendingVersion is a new version of an object whose upload is in flight.
type PendingVersion struct {
	VersionID uuid.UUID
	ObjectID  uuid.UUID
	TenantID  uuid.UUID
	// StorageKey is where the version's bytes are written: its own key.
	StorageKey   string
	SizeBytes    int64
	ChecksumAlgo string
	Checksum     string
	// Upload is the bucket the version's URL is signed for, where its bytes
	// land, with the bucket gate's state there.
	Upload *BucketRef
}

// PendingVersionArgs registers a new version of an AVAILABLE object.
type PendingVersionArgs struct {
	VersionID uuid.UUID
	ObjectID  uuid.UUID
	// Path is the version's own key (NewObjectPath of the version id).
	Path             storagepath.Path
	SizeBytes        int64
	ChecksumAlgo     string
	ChecksumValue    string
	ContentType      string
	Metadata         map[string]string
	Tags             map[string]string
	PresignExpiresAt time.Time
	// UploadBackendID and UploadBucket name the bucket the URL is signed
	// for; it must be the one the object's bytes are in.
	UploadBackendID string
	UploadBucket    string
	// ReplacesCurrent marks an upload with replace_existing in a bucket with
	// versioning off: its promote deletes the version the object read as.
	ReplacesCurrent bool
}

// ErrVersionNotRegistered is a new version the store refused to register:
// the object is no longer AVAILABLE, or its bytes are no longer in the bucket
// the URL is signed for, since it was read.
var ErrVersionNotRegistered = errors.New("the object changed while its new version was registered")

// PendingVersionStore persists PENDING versions. Implemented by
// adapters.ObjectVersionRepo.
type PendingVersionStore interface {
	// InsertPending registers a PENDING version: ErrVersionNotRegistered
	// when the object is not AVAILABLE in the URL's bucket.
	InsertPending(ctx context.Context, args PendingVersionArgs) error
	// GetPending reads a PENDING version: ErrVersionNotFound when there is
	// none by that id, promoted or discarded.
	GetPending(ctx context.Context, versionID uuid.UUID) (PendingVersion, error)
}

// VersionPromoter is the slice of *statemachine.Transitioner that confirms
// or discards a PENDING version.
type VersionPromoter interface {
	PromoteVersionInTx(ctx context.Context, versionID uuid.UUID, placed *statemachine.Placement, etag string, sizeBytes int64, checksum, sequencer string, source statemachine.Source, onPromoted func(ctx context.Context, tx pgx.Tx) error) (statemachine.VersionPromotion, error)
	DiscardVersion(ctx context.Context, versionID uuid.UUID, reason statemachine.FailureReason) error
}

// SetVersionUploads wires the new-version upload path. Unset, an upload to a
// key that exists is refused ALREADY_EXISTS whatever the bucket's
// versioning, as before ADR-0054.
func (h *Handler) SetVersionUploads(store PendingVersionStore, promoter VersionPromoter) {
	h.pendingVersions = store
	h.versionPromoter = promoter
}

// versionUploads reports whether the new-version upload path is wired.
func (h *Handler) versionUploads() bool {
	return h.pendingVersions != nil && h.versionPromoter != nil
}

// The refusals of a new version's upload and completion.
const (
	msgVersionRebound = "the collection is bound to another bucket than the one the object's bytes are in; " +
		"a new version cannot be uploaded until its versions are moved there"
	msgVersionRaced      = "the object changed while its new version was registered; retry the upload"
	msgVersionInvalid    = "version_id: not a version id"
	msgVersionNotPending = "the version is not an upload of this object in flight"
	msgObjectUnavailable = "the object is not available; its new version cannot be completed"
	msgReplaceLocked     = "the object's current version is under retention or a legal hold; it cannot be replaced"
)

// registerVersion signs the upload of a new version of the object at key,
// whose CreateObject was refused because the key is taken (taken). Anything
// but an AVAILABLE object there keeps the refusal. replace marks an upload
// with replace_existing in a bucket with versioning off, which must also be
// allowed to delete the object's bytes (CheckReplace).
func (h *Handler) registerVersion(ctx context.Context, tenantID uuid.UUID, in UploadObjectInput, meta BucketMeta, key string, ttl time.Duration, presignExp time.Time, taken error, replace bool) (*UploadObjectOutput, error) {
	log := logger.FromContext(ctx).With(zap.String(fieldCollection, in.Collection), zap.String(fieldKey, key))
	found, err := h.repo.FindByPath(ctx, tenantID, in.Collection, key)
	if errors.Is(err, ErrObjectNotFound) {
		return nil, PathTaken(taken)
	}
	if err != nil {
		return nil, apiutil.MapError(err)
	}
	existing, err := h.repo.FindByName(ctx, tenantID, in.Collection, found.ObjectID.String())
	if errors.Is(err, ErrObjectNotFound) {
		return nil, PathTaken(taken)
	}
	if err != nil {
		return nil, apiutil.MapError(err)
	}
	if err := CheckVersionTarget(ctx, existing, meta, taken); err != nil {
		return nil, err
	}
	if replace {
		if err := h.authorizeReplace(ctx, tenantID, existing, meta); err != nil {
			return nil, err
		}
	}
	versionID := uuid.NewV7()
	path, err := NewObjectPath(tenantID, versionID, key)
	if err != nil {
		return nil, apiutil.MapError(err)
	}
	err = h.pendingVersions.InsertPending(ctx, PendingVersionArgs{
		VersionID: versionID, ObjectID: existing.ObjectID, Path: path,
		SizeBytes: in.SizeBytes, ChecksumAlgo: in.ChecksumAlgo, ChecksumValue: in.ChecksumValue,
		ContentType: in.ContentType, Metadata: in.Metadata, Tags: in.Tags,
		PresignExpiresAt: presignExp, UploadBackendID: meta.BackendID, UploadBucket: meta.BucketName,
		ReplacesCurrent: replace,
	})
	if errors.Is(err, ErrVersionNotRegistered) {
		log.Info("object changed while its new version was registered", zap.String(fieldObjectID, existing.ObjectID.String()))
		return nil, VersionRaced(err)
	}
	if err != nil {
		return nil, apiutil.MapError(err)
	}
	out := &UploadObjectOutput{
		Object:         existing,
		VersionID:      versionID,
		CompletionMode: completionMode(meta),
		Method:         http.MethodPut,
	}
	if err := h.presignUpload(ctx, in, meta, path, ttl, out); err != nil {
		return nil, err
	}
	if err := auth.ChargeRequest(ctx); err != nil {
		return nil, err
	}
	log.Info("upload registered as a new version of the object",
		zap.String(fieldObjectID, existing.ObjectID.String()), zap.String(fieldVersionID, versionID.String()),
		zap.Bool(fieldReplaces, replace))
	return out, nil
}

// fieldReplaces says in a log line whether an upload replaces the object's
// bytes rather than adding a version.
const fieldReplaces = "replaces_current"

// authorizeReplace decides whether the caller may replace existing, whose
// bytes the promote deletes for good: a delete of the object, as a
// capability operation and as Cedar's DeleteObject, besides the write the
// upload was authorized as (CheckReplace for the lock).
func (h *Handler) authorizeReplace(ctx context.Context, tenantID uuid.UUID, existing Object, meta BucketMeta) error {
	objectURI := paladin.ObjectResource(tenantID.String(), existing.Collection, existing.Key)
	if err := auth.AssertCapabilityOp(ctx, limes.OpDelete, objectURI); err != nil {
		return err
	}
	principal, _ := auth.PrincipalFromContext(ctx)
	if err := h.authorize(ctx, principal, tenantID, &cedar.Resource{
		TenantID: tenantID, Collection: existing.Collection, Key: existing.Key,
		BackendID: meta.BackendID, BucketName: meta.BucketName,
		ContentType: existing.ContentType, SizeBytes: existing.SizeBytes, Tags: existing.Tags,
	}, cedar.ActionDeleteObject, existing.SizeBytes, existing.ContentType); err != nil {
		return err
	}
	lock, err := h.repo.ObjectLock(ctx, tenantID, existing.ObjectID)
	if err != nil {
		return rpcerr.New(connect.CodeInternal, fmt.Errorf("read the lock of the object a replace deletes: %w", err))
	}
	return CheckReplace(ctx, existing.ObjectID, lock, time.Now())
}

// CheckReplace refuses the replace of objectID while lock, its current
// version's, is in force at now, as FailedPrecondition: the replace deletes
// those bytes, and no governance bypass is taken. The promote's own delete
// refuses a lock placed since (statemachine.ErrVersionLocked). A multipart
// upload decides the same way.
func CheckReplace(ctx context.Context, objectID uuid.UUID, lock ObjectLock, now time.Time) error {
	if !lock.Active(now, false) {
		return nil
	}
	logger.FromContext(ctx).Info("refusing to replace an object whose current version is locked",
		zap.String(fieldObjectID, objectID.String()), zap.String(fieldLockReason, lock.Reason()))
	return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgReplaceLocked+": "+lock.Reason()), commonv1.ErrorReason_ERROR_REASON_OBJECT_LOCKED)
}

// fieldLockReason names in a log line why a lock refuses.
const fieldLockReason = "lock_reason"

// fieldVersionID names a version in a log line.
const fieldVersionID = "version_id"

// CheckVersionTarget decides whether existing, the object whose key an upload
// found taken (taken), takes a new version of it uploaded to the bucket meta
// binds its collection to: nil when it does. An object that is not AVAILABLE
// keeps the refusal; one whose bytes are in another bucket is
// FailedPrecondition, since a version is never placed apart from the
// object's others. A multipart upload decides the same way.
func CheckVersionTarget(ctx context.Context, existing Object, meta BucketMeta, taken error) error {
	log := logger.FromContext(ctx).With(zap.String(fieldObjectID, existing.ObjectID.String()))
	if existing.State != statemachine.StateAvailable {
		log.Info("key is taken by an object that is not available; refusing the upload",
			zap.String(fieldState, string(existing.State)))
		return PathTaken(taken)
	}
	if existing.Stored == nil || existing.Stored.BackendID != meta.BackendID || existing.Stored.Bucket != meta.BucketName {
		log.Warn("refusing a new version: the collection's binding is not the object's bucket")
		return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionRebound), commonv1.ErrorReason_ERROR_REASON_COLLECTION_REBOUND)
	}
	return nil
}

// VersionRaced refuses a new version the store would not register
// (ErrVersionNotRegistered): the object changed since it was read, and the
// caller retries.
func VersionRaced(cause error) error {
	return rpcerr.WithReason(connect.NewError(connect.CodeAborted, msgVersionRaced), commonv1.ErrorReason_ERROR_REASON_VERSION_CONFLICT).WithCause(cause)
}

// completeVersion confirms the bytes of the PENDING version in.VersionID of
// obj, already authorized, and makes it current. A version already promoted
// answers the object as it is, as a repeated CompleteObject does.
func (h *Handler) completeVersion(ctx context.Context, tenantID uuid.UUID, in CompleteObjectInput, obj Object) (*Object, error) {
	versionID, err := uuid.Parse(in.VersionID)
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("%s: %w", msgVersionInvalid, err))
	}
	if !h.versionUploads() {
		return nil, rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionNotPending), commonv1.ErrorReason_ERROR_REASON_OBJECT_VERSION_STATE)
	}
	pv, err := h.pendingVersions.GetPending(ctx, versionID)
	if errors.Is(err, ErrVersionNotFound) {
		return h.promotedVersion(ctx, tenantID, in, obj, versionID)
	}
	if err != nil {
		return nil, apiutil.MapError(err)
	}
	if pv.ObjectID != obj.ObjectID {
		return nil, connect.NewError(connect.CodeNotFound, msgVersionNotOfObject)
	}
	at, err := pv.Upload.At(tenantID, obj.Collection, obj.Key, pv.StorageKey, bucketgate.Read)
	if err != nil {
		return nil, MapResolveErr(err)
	}
	b, err := h.head(ctx, at, pv.ChecksumAlgo)
	if err != nil {
		return nil, headFailure(err)
	}
	if err := checkUploadClaims(in, Object{Checksum: pv.Checksum}, b.etag); err != nil {
		return nil, err
	}
	okPrefix := h.canonicalObjectPrefix(ctx, opComplete, tenantID, obj.Collection)
	placed := &statemachine.Placement{BackendID: at.BackendID, Bucket: at.Bucket}
	promoted, err := h.versionPromoter.PromoteVersionInTx(ctx, versionID, placed, b.etag, b.size, b.checksum, b.sequencer, statemachine.SourceRPC,
		func(ctx context.Context, tx pgx.Tx) error {
			return h.dispatchEventTx(ctx, tx, tenantID, eventtype.ObjectUploaded,
				objectResourceNameFrom(okPrefix, tenantID, obj.Collection, obj.Key),
				objectEventPayload(tenantID, obj.Collection, obj.Key, obj.ObjectID, map[string]any{
					payloadSizeBytes:   b.size,
					payloadETag:        b.etag,
					payloadContentType: obj.ContentType,
				}))
		})
	if err := VersionPromoteError(err); err != nil {
		if errors.Is(err, statemachine.ErrContentMismatch) {
			return nil, h.discardMismatchedVersion(ctx, versionID, at, err)
		}
		return nil, err
	}
	fresh, err := h.repo.FindByName(ctx, tenantID, obj.Collection, obj.ObjectID.String())
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err.Error()).WithCause(err)
	}
	if !promoted.Changed {
		return &fresh, nil
	}
	h.touchVersionQuota(ctx, fresh)
	if promoted.Replaced != nil && h.quota != nil {
		LogSideEffect(ctx, EffectQuota, fresh.ObjectID,
			h.quota.OnVersionDeleted(ctx, fresh.TenantID, fresh.ObjectID, promoted.Replaced.SizeBytes))
	}
	if err := auth.ChargeRequest(ctx); err != nil {
		return nil, err
	}
	return &fresh, nil
}

// VersionPromoteError answers a failed version promote: the refusals the
// caller can act on keep their cause for errors.Is; anything else is
// internal.
func VersionPromoteError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, statemachine.ErrContentMismatch):
		return err
	case errors.Is(err, statemachine.ErrObjectNotAvailable):
		return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgObjectUnavailable), commonv1.ErrorReason_ERROR_REASON_OBJECT_STATE).WithCause(err)
	case errors.Is(err, statemachine.ErrVersionPlacement):
		return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionRebound), commonv1.ErrorReason_ERROR_REASON_COLLECTION_REBOUND).WithCause(err)
	case errors.Is(err, statemachine.ErrVersionLocked):
		return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, msgReplaceLocked), commonv1.ErrorReason_ERROR_REASON_OBJECT_LOCKED).WithCause(err)
	default:
		return connect.NewError(connect.CodeInternal, err.Error()).WithCause(err)
	}
}

// promotedVersion answers the completion of a version that is not PENDING:
// the object as it is when the version is one of its own already promoted,
// NotFound otherwise.
func (h *Handler) promotedVersion(ctx context.Context, tenantID uuid.UUID, in CompleteObjectInput, obj Object, versionID uuid.UUID) (*Object, error) {
	if h.versions == nil || h.versions.versions == nil {
		return nil, connect.NewError(connect.CodeNotFound, msgVersionNotPending)
	}
	v, err := h.versions.versions.Get(ctx, versionID)
	if errors.Is(err, ErrVersionNotFound) || (err == nil && v.ObjectID != obj.ObjectID) {
		return nil, connect.NewError(connect.CodeNotFound, msgVersionNotPending)
	}
	if err != nil {
		return nil, apiutil.MapError(err)
	}
	fresh, err := h.repo.FindByName(ctx, tenantID, in.Collection, obj.ObjectID.String())
	if err != nil {
		return nil, objectLookupError(err)
	}
	return &fresh, nil
}

// discardMismatchedVersion settles a version whose stored bytes broke its
// registration: the bytes first, then the row, as discardMismatched does for
// an object. The caller gets FailedPrecondition naming what did not match.
func (h *Handler) discardMismatchedVersion(ctx context.Context, versionID uuid.UUID, at Location, cause error) error {
	if err := h.storage.DeleteObject(ctx, at.BackendID, at.Bucket, at.Path); err != nil {
		return rpcerr.New(connect.CodeInternal, fmt.Errorf("%w; deleting the stored bytes failed: %w", cause, err))
	}
	if err := h.versionPromoter.DiscardVersion(ctx, versionID, statemachine.FailedContentMismatch); err != nil {
		return rpcerr.New(connect.CodeInternal, fmt.Errorf("%w; discarding the version failed: %w", cause, err))
	}
	return rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, cause.Error()), commonv1.ErrorReason_ERROR_REASON_CONTENT_MISMATCH).WithCause(cause)
}
