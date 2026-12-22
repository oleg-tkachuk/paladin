package multiparth

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

// A multipart upload to a key that already exists, in a bucket with
// versioning on, uploads a new version of the object there (ADR-0054, stage
// 2b), as a single upload does (objecth.registerVersion): its session names a
// PENDING version under a key of its own, "<tenant>/_<version id>/<key>",
// where the parts are assembled. Completing it promotes the version, which
// becomes current; aborting it, or its expiry, discards the version. The
// upload_id is the only handle a caller needs: the session names the version.

// VersionSessions persists the sessions of new versions. Implemented by
// adapters.MultipartRepo.
type VersionSessions interface {
	// TakenObject reads the object whose key is taken, with the bucket its
	// bytes are in: objecth.ErrObjectNotFound when none is there to read.
	TakenObject(ctx context.Context, tenantID uuid.UUID, collection, key string) (objecth.Object, error)
	// InitiateVersionSession registers the PENDING version versionID of
	// objectID, under args.Path, and the session that uploads it, together:
	// objecth.ErrVersionNotRegistered when the object is no longer AVAILABLE
	// in the session's bucket.
	InitiateVersionSession(ctx context.Context, args InitiateArgs, objectID, versionID uuid.UUID, storageUploadID, backendID, bucket string) (Session, error)
	// RecordVersionCompositeChecksum is RecordCompositeChecksum for a
	// PENDING version: ErrNotPending when it is not PENDING.
	RecordVersionCompositeChecksum(ctx context.Context, versionID uuid.UUID, composite string, partSizeBytes int64) error
	// VersionChecksum reads the checksum of an AVAILABLE version:
	// objecth.ErrVersionNotFound when there is none by that id.
	VersionChecksum(ctx context.Context, versionID uuid.UUID) (string, error)
	// CurrentLock reads the lock on the object's current version; a zero
	// lock when it has none.
	CurrentLock(ctx context.Context, tenantID, objectID uuid.UUID) (objecth.ObjectLock, error)
}

// VersionStateMachine is the slice of *statemachine.Transitioner that
// promotes or discards a PENDING version.
type VersionStateMachine interface {
	PromoteVersionInTx(ctx context.Context, versionID uuid.UUID, placed *statemachine.Placement, etag string, sizeBytes int64, checksum, sequencer string, source statemachine.Source, onPromoted func(ctx context.Context, tx pgx.Tx) error) (statemachine.VersionPromotion, error)
	DiscardVersion(ctx context.Context, versionID uuid.UUID, reason statemachine.FailureReason) error
}

// VersionPromotionRecorder applies what follows a new version's promote: the
// bucket's default lock. Implemented by *objecth.VersionHandler.
type VersionPromotionRecorder interface {
	OnVersionPromoted(ctx context.Context, obj objecth.Object, versionID uuid.UUID) error
}

// SetVersionSessions wires the new-version path. Unset, a multipart upload
// to a key that exists is refused ALREADY_EXISTS whatever the bucket's
// versioning, as before ADR-0054. recorder may be nil.
func (h *Handler) SetVersionSessions(store VersionSessions, sm VersionStateMachine, recorder VersionPromotionRecorder) {
	h.versionStore, h.versionSM, h.versionRecorder = store, sm, recorder
}

// versionSessions reports whether the new-version path is wired.
func (h *Handler) versionSessions() bool {
	return h.versionStore != nil && h.versionSM != nil
}

// isVersion reports whether the session uploads a new version of its
// object rather than the object itself.
func (s Session) isVersion() bool {
	return s.VersionID != uuid.Nil()
}

// logFieldVersionID is the log key of a version's id.
const logFieldVersionID = "version_id"

// openVersionSession opens the upload of a new version of the object at
// args.Key, whose own session was refused because the key is taken (taken).
// Anything but an AVAILABLE object in the session's bucket keeps a refusal.
func (h *Handler) openVersionSession(ctx context.Context, args InitiateArgs, backendID, bucket string, meta objecth.BucketMeta, taken error) (*Session, error) {
	log := logger.FromContext(ctx).With(zap.String("collection", args.Collection))
	existing, err := h.versionStore.TakenObject(ctx, args.TenantID, args.Collection, args.Key)
	if errors.Is(err, objecth.ErrObjectNotFound) {
		return nil, objecth.PathTaken(taken)
	}
	if err != nil {
		return nil, rpcerr.New(connect.CodeInternal, fmt.Errorf("read the object at the taken key: %w", err))
	}
	if err := objecth.CheckVersionTarget(ctx, existing, meta, taken); err != nil {
		return nil, err
	}
	if args.ReplaceExisting {
		if err := h.authorizeReplace(ctx, args, existing, meta); err != nil {
			return nil, err
		}
	}
	versionID := uuid.NewV7()
	if args.Path, err = objecth.NewObjectPath(args.TenantID, versionID, args.Key); err != nil {
		return nil, apiutil.MapError(err)
	}
	storageUploadID, err := h.storage.InitiateMultipart(ctx, backendID, bucket, args.Path, args.ContentType, meta.CacheControl, args.ChecksumAlgo)
	if err != nil {
		return nil, rpcerr.New(connect.CodeInternal, fmt.Errorf("storage initiate: %w", err))
	}
	session, err := h.versionStore.InitiateVersionSession(ctx, args, existing.ObjectID, versionID, storageUploadID, backendID, bucket)
	if err != nil {
		objecth.LogSideEffect(ctx, objecth.EffectStorageCleanup, existing.ObjectID,
			h.storage.AbortMultipart(ctx, backendID, bucket, args.Path, storageUploadID))
		if errors.Is(err, objecth.ErrVersionNotRegistered) {
			log.Info("object changed while its new version was registered",
				zap.String("object_id", existing.ObjectID.String()))
			return nil, objecth.VersionRaced(err)
		}
		return nil, rpcerr.New(connect.CodeInternal, fmt.Errorf("register the version's session: %w", err))
	}
	log.Info("multipart upload registered as a new version of the object",
		zap.String("object_id", existing.ObjectID.String()), zap.String(logFieldVersionID, versionID.String()),
		zap.String(logFieldUploadID, session.UploadID), zap.Bool(logFieldReplaces, args.ReplaceExisting))
	return &session, nil
}

// logFieldReplaces says whether an upload replaces the object's bytes.
const logFieldReplaces = "replaces_current"

// authorizeReplace decides whether the caller may replace existing, whose
// bytes the completion deletes for good, as objecth's single upload does:
// a delete of the object, as a capability operation and as Cedar's
// DeleteObject, and no lock in force on its current version.
func (h *Handler) authorizeReplace(ctx context.Context, args InitiateArgs, existing objecth.Object, meta objecth.BucketMeta) error {
	objectURI := paladin.ObjectResource(args.TenantID.String(), args.Collection, existing.Key)
	if err := auth.AssertCapabilityOp(ctx, limes.OpDelete, objectURI); err != nil {
		return err
	}
	// The resource is the object as it is, its tags included, as DeleteObject
	// decides on it: a policy that forbids deleting a tagged object forbids
	// replacing it.
	p, _ := auth.PrincipalFromContext(ctx)
	if err := apiutil.Decide(ctx, h.policy, apiutil.CedarPrincipal(p), cedar.ActionDeleteObject,
		&cedar.Resource{
			TenantID: args.TenantID, Collection: args.Collection, Key: existing.Key,
			BackendID: meta.BackendID, BucketName: meta.BucketName,
			SizeBytes: existing.SizeBytes, ContentType: existing.ContentType, Tags: existing.Tags,
		},
		cedar.RequestContext{SizeBytes: existing.SizeBytes, ContentType: existing.ContentType}); err != nil {
		return err
	}
	lock, err := h.versionStore.CurrentLock(ctx, args.TenantID, existing.ObjectID)
	if err != nil {
		return rpcerr.New(connect.CodeInternal, fmt.Errorf("read the lock of the object a replace deletes: %w", err))
	}
	return objecth.CheckReplace(ctx, existing.ObjectID, lock, time.Now())
}

// recordVersionComposite is recordComposite's write for a version session.
func (h *Handler) recordVersionComposite(ctx context.Context, sess Session, composite string) error {
	err := h.versionStore.RecordVersionCompositeChecksum(ctx, sess.VersionID, composite, sess.PartSizeBytes)
	if errors.Is(err, ErrNotPending) {
		return h.versionNotPending(ctx, sess, composite)
	}
	if err != nil {
		return rpcerr.New(connect.CodeInternal, fmt.Errorf("record the version's composite checksum: %w", err))
	}
	return nil
}

// versionNotPending decides a completion whose version recorded no
// composite because it is past PENDING, as notPending does for an object: a
// retry after the version was promoted with this composite goes on, and its
// promote is a no-op.
func (h *Handler) versionNotPending(ctx context.Context, sess Session, composite string) error {
	got, err := h.versionStore.VersionChecksum(ctx, sess.VersionID)
	if errors.Is(err, objecth.ErrVersionNotFound) {
		return connect.Errorf(connect.CodeFailedPrecondition, "version %s is not waiting for these parts", sess.VersionID)
	}
	if err != nil {
		return rpcerr.New(connect.CodeInternal, fmt.Errorf("read version past pending: %w", err))
	}
	if got != composite {
		return connect.Errorf(connect.CodeFailedPrecondition, "version %s is not waiting for these parts", sess.VersionID)
	}
	logger.FromContext(ctx).Info("multipart completion retried after its version was promoted",
		zap.String(logFieldUploadID, sess.UploadID), zap.String(logFieldVersionID, sess.VersionID.String()))
	return nil
}

// settleVersion promotes the version the store assembled at anchor, the
// bucket the session was anchored to, and makes it current; settled, as
// settle's promote is, since the store consumed the upload.
func (h *Handler) settleVersion(ctx context.Context, sess Session, anchor objecth.Location, a assembled, uploadID string) (assembled, error) {
	placed := &statemachine.Placement{BackendID: anchor.BackendID, Bucket: anchor.Bucket, Settled: true}
	promoted, err := h.versionSM.PromoteVersionInTx(ctx, sess.VersionID, placed, a.etag, a.size, "", "", statemachine.SourceRPC, nil)
	if errors.Is(err, statemachine.ErrContentMismatch) {
		return assembled{}, h.discardMismatchedVersion(ctx, sess, uploadID, err, anchor)
	}
	if err := objecth.VersionPromoteError(err); err != nil {
		logger.FromContext(ctx).Warn("promoting the assembled version failed",
			zap.String(logFieldUploadID, uploadID), zap.String(logFieldVersionID, sess.VersionID.String()), zap.Error(err))
		return assembled{}, err
	}
	a.changed = promoted.Changed
	a.replaced = promoted.Replaced
	return a, nil
}

// discardMismatchedVersion is discardMismatched for a version session: the
// assembled bytes first, then the session, then the version.
func (h *Handler) discardMismatchedVersion(ctx context.Context, sess Session, uploadID string, cause error, at objecth.Location) error {
	if err := h.storage.DeleteObject(ctx, at.BackendID, at.Bucket, at.Path); err != nil {
		return rpcerr.New(connect.CodeInternal, fmt.Errorf("%w; deleting the stored bytes failed: %w", cause, err))
	}
	h.dropSession(ctx, uploadID, "multipart session not deleted after a refused complete")
	if err := h.versionSM.DiscardVersion(ctx, sess.VersionID, statemachine.FailedContentMismatch); err != nil {
		return rpcerr.New(connect.CodeInternal, fmt.Errorf("%w; discarding the version failed: %w", cause, err))
	}
	return connect.NewError(connect.CodeFailedPrecondition, cause.Error()).WithCause(cause)
}

// afterVersionPromote applies the bucket's default lock to a version this
// call promoted, and credits its bytes, as afterPromote does for an object.
// The lock is decided on the object's collection, which the session names.
func (h *Handler) afterVersionPromote(ctx context.Context, sess Session, a assembled) {
	if !a.changed {
		return
	}
	if h.versionRecorder != nil {
		obj := objecth.Object{ObjectID: sess.ObjectID, TenantID: sess.TenantID, Collection: sess.Collection, Key: sess.Key}
		objecth.LogSideEffect(ctx, objecth.EffectVersion, sess.ObjectID,
			h.versionRecorder.OnVersionPromoted(ctx, obj, sess.VersionID))
	}
	if h.quota != nil {
		objecth.LogSideEffect(ctx, objecth.EffectQuota, sess.ObjectID,
			h.quota.OnVersionStored(ctx, sess.TenantID, sess.ObjectID, a.size))
	}
	if h.quota != nil && a.replaced != nil {
		objecth.LogSideEffect(ctx, objecth.EffectQuota, sess.ObjectID,
			h.quota.OnVersionDeleted(ctx, sess.TenantID, sess.ObjectID, a.replaced.SizeBytes))
	}
}

// discardSession discards what an aborted session uploads: its version, or
// its PENDING object.
func (h *Handler) discardSession(ctx context.Context, sess Session) error {
	if sess.isVersion() {
		return h.versionSM.DiscardVersion(ctx, sess.VersionID, statemachine.FailedMultipartAborted)
	}
	return h.sm.DiscardFailed(ctx, sess.ObjectID, statemachine.FailedMultipartAborted)
}
