package adapters

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/keyset"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

type ObjectVersionRepo struct {
	q *sqlc.Queries
}

func NewObjectVersionRepo(q *sqlc.Queries) *ObjectVersionRepo {
	return &ObjectVersionRepo{q: q}
}

var _ objecth.VersionRepository = (*ObjectVersionRepo)(nil)

func (r *ObjectVersionRepo) Insert(ctx context.Context, v objecth.ObjectVersion) error {
	if v.VersionID == uuid.Nil() {
		v.VersionID = uuid.NewV7()
	}
	var sizeBytes *int64
	if v.SizeBytes > 0 {
		s := v.SizeBytes
		sizeBytes = &s
	}
	if !v.IsDeleteMarker {
		if err := r.q.ReleaseObjectVersionStorageKey(ctx, pgUUID(v.ObjectID)); err != nil {
			return fmt.Errorf("release storage key of object %s: %w", v.ObjectID, err)
		}
	}
	n, err := r.q.InsertObjectVersion(ctx,
		pgUUID(v.VersionID),
		pgUUID(v.ObjectID),
		v.IsDeleteMarker,
		sizeBytes,
		strPtr(v.ETag),
		checksumAlgoInt(v.ChecksumAlgo),
		strPtr(v.Checksum),
		positivePtr(v.ChecksumPartSizeBytes),
		strPtr(v.ContentType),
		encodeMap(v.Metadata),
		encodeMap(v.Tags),
	)
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("version of object %s: %w", v.ObjectID, objecth.ErrObjectNotFound)
	}
	return nil
}

func (r *ObjectVersionRepo) Get(ctx context.Context, versionID uuid.UUID) (objecth.ObjectVersion, error) {
	row, err := r.q.GetObjectVersion(ctx, pgUUID(versionID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return objecth.ObjectVersion{}, objecth.ErrVersionNotFound
		}
		return objecth.ObjectVersion{}, err
	}
	return versionFromSQLC(row.ObjectVersion, lockModeFromSQL(row.LockMode), row.LockRetainUntil, row.LegalHold), nil
}

func (r *ObjectVersionRepo) List(ctx context.Context, objectID uuid.UUID, pageSize int32, pageToken string) ([]objecth.ObjectVersion, string, error) {
	pageSize = pageSizeOrDefault(pageSize)
	var (
		afterAt pgtype.Timestamptz
		afterID pgtype.UUID
	)
	if pageToken != "" {
		at, id, err := decodeVersionCursor(pageToken)
		if err != nil {
			return nil, "", fmt.Errorf("list versions: %w", err)
		}
		if !at.IsZero() {
			afterAt = pgTS(at)
		}
		afterID = pgUUID(id)
	}
	rows, err := r.q.ListObjectVersions(ctx, pgUUID(objectID), afterAt, afterID, pageSize)
	if err != nil {
		return nil, "", fmt.Errorf("list versions: %w", err)
	}
	currentID, _ := r.CurrentVersionID(ctx, objectID)
	out := make([]objecth.ObjectVersion, 0, len(rows))
	for _, row := range rows {
		v := versionFromSQLC(row.ObjectVersion, lockModeFromSQL(row.LockMode), row.LockRetainUntil, row.LegalHold)
		if v.VersionID == currentID {
			v.IsCurrent = true
		}
		out = append(out, v)
	}
	var next string
	if len(out) == int(pageSize) && len(out) > 0 {
		last := out[len(out)-1]
		next = encodeVersionCursor(last.CreatedAt, last.VersionID)
	}
	return out, next, nil
}

func (r *ObjectVersionRepo) CurrentVersionID(ctx context.Context, objectID uuid.UUID) (uuid.UUID, error) {
	id, err := r.q.GetCurrentVersionID(ctx, pgUUID(objectID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil(), nil
		}
		return uuid.Nil(), err
	}
	return uuidFrom(id), nil
}

func (r *ObjectVersionRepo) BytesVersionID(ctx context.Context, objectID uuid.UUID) (uuid.UUID, error) {
	id, err := r.q.GetBytesVersionID(ctx, pgUUID(objectID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil(), nil
		}
		return uuid.Nil(), fmt.Errorf("read the version owning object %s's bytes: %w", objectID, err)
	}
	return uuidFrom(id), nil
}

func (r *ObjectVersionRepo) SetCurrentVersionID(ctx context.Context, objectID, versionID uuid.UUID) error {
	return r.q.SetCurrentVersionID(ctx, pgUUID(objectID), pgUUID(versionID))
}

// lock* arrive from the LEFT JOIN to object_locks: most versions have no lock
// row at all, so they are passed separately rather than assumed present.
func versionFromSQLC(row sqlc.ObjectVersion, lockMode string, lockRetainUntil pgtype.Timestamptz, legalHold bool) objecth.ObjectVersion {
	var size int64
	if row.SizeBytes != nil {
		size = *row.SizeBytes
	}
	return objecth.ObjectVersion{
		VersionID:             uuidFrom(row.ID),
		ObjectID:              uuidFrom(row.ObjectID),
		IsDeleteMarker:        row.IsDeleteMarker,
		SizeBytes:             size,
		ETag:                  derefStr(row.Etag),
		ChecksumAlgo:          checksumAlgoName(row.ChecksumAlgorithm),
		Checksum:              derefStr(row.Checksum),
		ChecksumPartSizeBytes: derefInt64(row.ChecksumPartSizeBytes),
		ContentType:           derefStr(row.ContentType),
		Metadata:              decodeMap(row.Metadata),
		Tags:                  decodeMap(row.Tags),
		LockMode:              lockMode,
		LockRetainUntil:       timePtr(lockRetainUntil),
		LegalHold:             legalHold,
		CreatedAt:             timeFrom(row.CreatedAt),
		StorageKey:            derefStr(row.StorageKey),
	}
}

// versionCursorSep joins a version cursor's time and id; neither holds one.
const versionCursorSep = "/"

// encodeVersionCursor / decodeVersionCursor format: "{rfc3339nano}/{uuid}".
func encodeVersionCursor(at time.Time, id uuid.UUID) string {
	return at.UTC().Format(time.RFC3339Nano) + versionCursorSep + id.String()
}

// decodeVersionCursor refuses a token it did not mint with keyset.ErrMalformed,
// the error the list handlers answer as InvalidArgument: the token is the
// caller's input, so a bad one is never the store failing. As keyset.Decode,
// the parsers' own errors stay out of the refusal the caller reads.
func decodeVersionCursor(tok string) (time.Time, uuid.UUID, error) {
	idx := strings.LastIndex(tok, versionCursorSep)
	if idx <= 0 {
		return time.Time{}, uuid.Nil(), keyset.ErrMalformed
	}
	at, err := time.Parse(time.RFC3339Nano, tok[:idx])
	if err != nil {
		return time.Time{}, uuid.Nil(), keyset.ErrMalformed
	}
	id, err := uuid.Parse(tok[idx+len(versionCursorSep):])
	if err != nil {
		return time.Time{}, uuid.Nil(), keyset.ErrMalformed
	}
	return at, id, nil
}

var _ objecth.PendingVersionStore = (*ObjectVersionRepo)(nil)

// InsertPending registers a PENDING version under its own key (ADR-0054).
// The statement inserts nothing when the object is not AVAILABLE, or its
// bytes are not in the bucket the URL is signed for: ErrVersionNotRegistered.
func (r *ObjectVersionRepo) InsertPending(ctx context.Context, args objecth.PendingVersionArgs) error {
	if args.VersionID == uuid.Nil() || args.ObjectID == uuid.Nil() {
		return fmt.Errorf("insert pending version: %w", ErrNoObjectID)
	}
	if args.Path.IsZero() {
		return fmt.Errorf("insert pending version: %w", ErrNoObjectPath)
	}
	size := args.SizeBytes
	key := args.Path.String()
	n, err := r.q.InsertPendingObjectVersion(ctx,
		pgUUID(args.VersionID),
		&size,
		checksumAlgoInt(args.ChecksumAlgo),
		strPtr(args.ChecksumValue),
		strPtr(args.ContentType),
		encodeMap(args.Metadata),
		encodeMap(args.Tags),
		&key,
		pgTS(args.PresignExpiresAt),
		args.ReplacesCurrent,
		pgUUID(args.ObjectID),
		args.UploadBackendID,
		args.UploadBucket,
	)
	if err != nil {
		return fmt.Errorf("insert pending version of object %s: %w", args.ObjectID, err)
	}
	if n == 0 {
		return fmt.Errorf("version %s of object %s: %w", args.VersionID, args.ObjectID, objecth.ErrVersionNotRegistered)
	}
	return nil
}

// GetPending reads a PENDING version with the bucket its URL is signed for.
func (r *ObjectVersionRepo) GetPending(ctx context.Context, versionID uuid.UUID) (objecth.PendingVersion, error) {
	row, err := r.q.GetPendingObjectVersion(ctx, pgUUID(versionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return objecth.PendingVersion{}, objecth.ErrVersionNotFound
	}
	if err != nil {
		return objecth.PendingVersion{}, fmt.Errorf("get pending version %s: %w", versionID, err)
	}
	return objecth.PendingVersion{
		VersionID:    uuidFrom(row.ID),
		ObjectID:     uuidFrom(row.ObjectID),
		TenantID:     uuidFrom(row.TenantID),
		StorageKey:   derefStr(row.StorageKey),
		SizeBytes:    derefInt64(row.SizeBytes),
		ChecksumAlgo: checksumAlgoName(row.ChecksumAlgorithm),
		Checksum:     derefStr(row.Checksum),
		Upload: bucketRefFrom(&row.AnchorBackendName, &row.AnchorBucketName,
			&row.Enabled, &row.ReadOnly, &row.ProvisionState),
	}, nil
}
