package objecth

import (
	"context"
	"errors"
	"fmt"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	"go.uber.org/zap"
)

// A read of an object may name one of its versions (ADR-0054, stage 3a): the
// URL is signed for the version's own key, in the bucket the object's bytes
// are in, and authorized as a read of the object, so reading an older version
// is not a privilege of its own.

// VersionGetter reads an AVAILABLE version: ErrVersionNotFound when there is
// none by that id. Implemented by adapters.ObjectVersionRepo.
type VersionGetter interface {
	Get(ctx context.Context, versionID uuid.UUID) (ObjectVersion, error)
}

// HasBytes reports whether the version keeps bytes of its own a download can
// read: not a delete marker, and recorded with a key (ADR-0054).
func (v ObjectVersion) HasBytes() bool {
	return !v.IsDeleteMarker && v.StorageKey != ""
}

// The refusals of a version read.
const (
	msgReadVersionInvalid  = "version_id: not a version id"
	msgReadVersionNotFound = "the object has no version by that id with bytes to read"
)

// errVersionReadsUnwired is a version read on a handler no version store is
// wired to: a wiring defect, not the caller's.
var errVersionReadsUnwired = errors.New("version reads: no version store is wired")

// VersionReadFields names the version a read asked for in its outcome line;
// none for a read of the current version.
func VersionReadFields(versionID string) []zap.Field {
	if versionID == "" {
		return nil
	}
	return []zap.Field{zap.String(fieldVersionID, versionID)}
}

// ReadAsVersion is obj as a read of its version versionID sees it: the
// version's key and ETag in place of the current one's. An empty versionID
// is the current version, obj itself. A version that is a delete marker,
// has no bytes of its own or is another object's is NotFound.
func ReadAsVersion(ctx context.Context, versions VersionGetter, obj Object, versionID string) (Object, error) {
	if versionID == "" {
		return obj, nil
	}
	id, err := uuid.Parse(versionID)
	if err != nil {
		return Object{}, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("%s: %w", msgReadVersionInvalid, err))
	}
	if versions == nil {
		return Object{}, rpcerr.New(connect.CodeInternal, errVersionReadsUnwired)
	}
	v, err := versions.Get(ctx, id)
	if errors.Is(err, ErrVersionNotFound) || (err == nil && (v.ObjectID != obj.ObjectID || !v.HasBytes())) {
		logger.FromContext(ctx).Info("refusing a read of a version with no bytes of this object",
			zap.String(fieldObjectID, obj.ObjectID.String()), zap.String(fieldVersionID, versionID))
		return Object{}, connect.NewError(connect.CodeNotFound, msgReadVersionNotFound)
	}
	if err != nil {
		return Object{}, rpcerr.New(connect.CodeInternal, fmt.Errorf("read version %s: %w", id, err))
	}
	read := obj
	read.StorageKey, read.ETag = v.StorageKey, v.ETag
	return read, nil
}
