package adapters

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/multiparth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
)

var _ multiparth.VersionSessions = (*MultipartRepo)(nil)

// TakenObject reads the object at (collection, key) through the object
// repository, with the bucket its bytes are in.
func (r *MultipartRepo) TakenObject(ctx context.Context, tenantID uuid.UUID, collection, key string) (objecth.Object, error) {
	objects := NewObjectRepo(r.q, r.pool)
	found, err := objects.FindByPath(ctx, tenantID, collection, key)
	if err != nil {
		return objecth.Object{}, err
	}
	return objects.FindByName(ctx, tenantID, collection, found.ObjectID.String())
}

// InitiateVersionSession registers the PENDING version versionID of objectID
// and its session in one transaction, so neither is ever seen without the
// other. The version's URL deadline is the session's, after which the
// reconciler discards it, and the session with it (migration 158).
func (r *MultipartRepo) InitiateVersionSession(ctx context.Context, args multiparth.InitiateArgs, objectID, versionID uuid.UUID, storageUploadID, backendID, bucket string) (multiparth.Session, error) {
	if err := admitSessionKey(args); err != nil {
		return multiparth.Session{}, fmt.Errorf("initiate version session: %w", err)
	}
	if args.Path.IsZero() {
		return multiparth.Session{}, fmt.Errorf("initiate version session: %w", ErrNoObjectPath)
	}
	if objectID == uuid.Nil() || versionID == uuid.Nil() {
		return multiparth.Session{}, fmt.Errorf("initiate version session: %w", ErrNoObjectID)
	}
	uploadID := uuid.NewV7().String()

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return multiparth.Session{}, fmt.Errorf("begin version session tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := r.q.WithTx(tx)

	size := args.SizeHint
	key := args.Path.String()
	n, err := qtx.InsertPendingObjectVersion(ctx,
		pgUUID(versionID),
		&size,
		checksumAlgoInt(args.ChecksumAlgo),
		nil, // the composite is recorded at completion
		strPtr(args.ContentType),
		encodeMap(args.Metadata),
		encodeMap(args.Tags),
		&key,
		pgTS(time.Now().Add(multipartSessionTTL)),
		args.ReplaceExisting,
		pgUUID(objectID),
		backendID,
		bucket,
	)
	if err != nil {
		return multiparth.Session{}, fmt.Errorf("insert pending version of object %s: %w", objectID, err)
	}
	if n == 0 {
		return multiparth.Session{}, fmt.Errorf("version %s of object %s: %w", versionID, objectID, objecth.ErrVersionNotRegistered)
	}
	if err := createSession(ctx, qtx, uploadID, args, objectID, versionID, storageUploadID, backendID, bucket); err != nil {
		return multiparth.Session{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return multiparth.Session{}, fmt.Errorf("commit version session tx: %w", err)
	}
	return openedSession(uploadID, args, objectID, versionID, storageUploadID, backendID, bucket), nil
}

// RecordVersionCompositeChecksum writes a PENDING version's composite
// checksum and its part size; a version past PENDING is
// multiparth.ErrNotPending.
func (r *MultipartRepo) RecordVersionCompositeChecksum(ctx context.Context, versionID uuid.UUID, composite string, partSizeBytes int64) error {
	n, err := r.q.RecordVersionCompositeChecksum(ctx, &composite, &partSizeBytes, pgUUID(versionID))
	if err != nil {
		return fmt.Errorf("record composite checksum of version %s: %w", versionID, err)
	}
	if n == 0 {
		return fmt.Errorf("record composite checksum of version %s: %w", versionID, multiparth.ErrNotPending)
	}
	return nil
}

// VersionChecksum reads an AVAILABLE version's checksum.
func (r *MultipartRepo) VersionChecksum(ctx context.Context, versionID uuid.UUID) (string, error) {
	row, err := r.q.GetObjectVersion(ctx, pgUUID(versionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", objecth.ErrVersionNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read version %s: %w", versionID, err)
	}
	return derefStr(row.ObjectVersion.Checksum), nil
}

// CurrentLock reads the lock on the object's current version, as
// ObjectRepo.ObjectLock does: a zero lock when it has none.
func (r *MultipartRepo) CurrentLock(ctx context.Context, tenantID, objectID uuid.UUID) (objecth.ObjectLock, error) {
	row, err := r.q.GetObjectLockState(ctx, pgUUID(tenantID), pgUUID(objectID))
	if err != nil {
		return objecth.ObjectLock{}, fmt.Errorf("get lock state of object %s: %w", objectID, err)
	}
	return objecth.ObjectLock{
		Mode:        lockModeFromSQL(row.LockMode),
		RetainUntil: timePtr(row.LockRetainUntil),
		LegalHold:   row.LegalHold,
	}, nil
}
