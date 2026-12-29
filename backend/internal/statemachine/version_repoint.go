package statemachine

import (
	"context"
	"errors"
	"fmt"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
)

// An object's current version can be moved off the newest one (ADR-0054,
// stage 3b): RestoreVersionInTx makes an older version current again, and
// DeleteVersionInTx removes one version, moving the object to the newest
// remaining version with bytes when it removes the current one. Both copy
// the version's content onto the object row, as a promote does, so every
// reader of the row serves the version's bytes; neither copies a byte in
// storage. Both lock the object first, then the version, as a promote does,
// so every path that moves the current version serializes on the object.

// The refusals of a repoint, each the caller's to translate.
var (
	// ErrVersionNotFound is a version that is not an AVAILABLE version of
	// the object: no such id, PENDING, or another object's.
	ErrVersionNotFound = errors.New("the object has no available version by that id")
	// ErrVersionIsDeleteMarker is a restore or a delete of a delete marker,
	// which RestoreObject drops.
	ErrVersionIsDeleteMarker = errors.New("the version is a delete marker")
	// ErrVersionHasNoBytes is a restore of a version recorded without a key
	// of its own (before migration 153): there are no bytes to serve.
	ErrVersionHasNoBytes = errors.New("the version has no bytes of its own")
	// ErrLastVersionWithBytes is a delete of the only version left with
	// bytes, which only a delete of the object itself removes.
	ErrLastVersionWithBytes = errors.New("the version is the object's last one with bytes")
	// ErrVersionLocked is a delete of a version an Object Lock retention or
	// legal hold still protects (enforce_object_lock_retention).
	ErrVersionLocked = errors.New("the version is locked")
)

// sqlStateCheckViolation is the SQLSTATE enforce_object_lock_retention raises.
const sqlStateCheckViolation = "23514"

// OverrideGovernanceRetention lets the rest of a transaction delete through a
// GOVERNANCE retention: enforce_object_lock_retention reads the setting
// before refusing (ADR-0013). COMPLIANCE and a legal hold ignore it.
const OverrideGovernanceRetention = "SET LOCAL paladin.bypass_governance_retention = 'on'"

// repointObject is the object row a repoint is decided on, read under its
// lock.
type repointObject struct {
	state           string
	storageKey      string
	resourceVersion int64
	currentVersion  *uuid.UUID
}

// repointVersion is the version a repoint names, read under its lock.
type repointVersion struct {
	id         uuid.UUID
	marker     bool
	storageKey *string
}

// holdsCurrent reports whether v is the version the object reads as: the
// one current_version_id names, or the one holding the key the object
// serves.
func (v repointVersion) holdsCurrent(o repointObject) bool {
	return (o.currentVersion != nil && *o.currentVersion == v.id) ||
		(v.storageKey != nil && *v.storageKey == o.storageKey)
}

// decideRestore says whether restoring v onto o changes anything, or why it
// may not: o must be AVAILABLE and at expectedRV, and v a version with bytes.
// Restoring the version the object already reads as changes nothing.
func decideRestore(o repointObject, v repointVersion, expectedRV int64) (bool, error) {
	if State(o.state) != StateAvailable {
		return false, fmt.Errorf("%w: it is %s", ErrObjectNotAvailable, o.state)
	}
	if o.resourceVersion != expectedRV {
		return false, fmt.Errorf("%w: expected %d, current %d", ErrConflict, expectedRV, o.resourceVersion)
	}
	if v.marker {
		return false, ErrVersionIsDeleteMarker
	}
	if v.storageKey == nil {
		return false, ErrVersionHasNoBytes
	}
	return o.currentVersion == nil || *o.currentVersion != v.id || *v.storageKey != o.storageKey, nil
}

// decideDelete says whether deleting v from o must first move the object to
// another version, or why v may not be deleted: o must be AVAILABLE and at
// expectedRV, and v not a delete marker.
func decideDelete(o repointObject, v repointVersion, expectedRV int64) (bool, error) {
	if State(o.state) != StateAvailable {
		return false, fmt.Errorf("%w: it is %s", ErrObjectNotAvailable, o.state)
	}
	if o.resourceVersion != expectedRV {
		return false, fmt.Errorf("%w: expected %d, current %d", ErrConflict, expectedRV, o.resourceVersion)
	}
	if v.marker {
		return false, ErrVersionIsDeleteMarker
	}
	return v.holdsCurrent(o), nil
}

// RestoreVersionInTx makes versionID, an AVAILABLE version of objectID with
// bytes of its own, the object's current version, if the object is still at
// expectedRV, running onRestored on the same transaction (ADR-0003) only when
// the restore changed something. ErrConflict when the object moved on,
// ErrObjectNotAvailable when it is not AVAILABLE, ErrVersionNotFound,
// ErrVersionIsDeleteMarker or ErrVersionHasNoBytes for a version that cannot
// be restored.
func (t *Transitioner) RestoreVersionInTx(
	ctx context.Context,
	objectID, versionID uuid.UUID,
	expectedRV int64,
	onRestored func(ctx context.Context, tx pgx.Tx) error,
) (bool, error) {
	tx, err := t.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("sm: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op once committed

	o, v, err := lockRepoint(ctx, tx, objectID, versionID)
	if err != nil {
		return false, err
	}
	changed, err := decideRestore(o, v, expectedRV)
	if err != nil {
		return false, err
	}
	if !changed {
		logger.FromContext(ctx).Info("object version restore skipped: the object already reads as that version",
			zap.String("object_id", objectID.String()), zap.String("version_id", versionID.String()))
		return false, nil
	}
	if err := keepCurrentBytesOwned(ctx, tx, objectID); err != nil {
		return false, err
	}
	if err := pointObjectAt(ctx, tx, objectID, versionID); err != nil {
		return false, err
	}
	if onRestored != nil {
		if err := onRestored(ctx, tx); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("sm: commit tx: %w", err)
	}
	logger.FromContext(ctx).Info("object version restored and made current",
		zap.String("object_id", objectID.String()), zap.String("version_id", versionID.String()))
	return true, nil
}

// VersionDeletion is what DeleteVersionInTx did.
type VersionDeletion struct {
	// CurrentVersionID is the version the object moved to; uuid.Nil() when
	// the deleted version was not the one it read as.
	CurrentVersionID uuid.UUID
	// StorageKey is the deleted version's key, owed to the purge drainer;
	// empty for a version recorded without one.
	StorageKey string
}

// DeleteVersionInTx deletes versionID, an AVAILABLE version of objectID that
// is not a delete marker, if the object is still at expectedRV, owes its key
// to the purge drainer and runs onDeleted, all on the same transaction
// (ADR-0003). Deleting the version the object reads as first moves the
// object to the newest remaining version with bytes, after checkReplacement
// accepts that version's key (it checks the bytes are there to serve).
// bypassGovernance lets the delete through a GOVERNANCE retention; a
// COMPLIANCE retention and a legal hold refuse it with ErrVersionLocked
// whatever it says. ErrConflict, ErrObjectNotAvailable, ErrVersionNotFound,
// ErrVersionIsDeleteMarker and ErrLastVersionWithBytes are the refusals.
func (t *Transitioner) DeleteVersionInTx(
	ctx context.Context,
	objectID, versionID uuid.UUID,
	expectedRV int64,
	bypassGovernance bool,
	checkReplacement func(ctx context.Context, storageKey string) error,
	onDeleted func(ctx context.Context, tx pgx.Tx, d VersionDeletion) error,
) (VersionDeletion, error) {
	tx, err := t.pool.Begin(ctx)
	if err != nil {
		return VersionDeletion{}, fmt.Errorf("sm: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op once committed

	o, v, err := lockRepoint(ctx, tx, objectID, versionID)
	if err != nil {
		return VersionDeletion{}, err
	}
	holdsCurrent, err := decideDelete(o, v, expectedRV)
	if err != nil {
		return VersionDeletion{}, err
	}
	if err := keepCurrentBytesOwned(ctx, tx, objectID); err != nil {
		return VersionDeletion{}, err
	}
	var out VersionDeletion
	if holdsCurrent {
		if out.CurrentVersionID, err = moveOffVersion(ctx, tx, objectID, versionID, checkReplacement); err != nil {
			return VersionDeletion{}, err
		}
	}
	if bypassGovernance {
		if _, err := tx.Exec(ctx, OverrideGovernanceRetention); err != nil {
			return VersionDeletion{}, fmt.Errorf("sm: set governance bypass: %w", err)
		}
	}
	if out.StorageKey, err = deleteVersionOwingKey(ctx, tx, objectID, versionID, bypassGovernance); err != nil {
		return VersionDeletion{}, err
	}
	if onDeleted != nil {
		if err := onDeleted(ctx, tx, out); err != nil {
			return VersionDeletion{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return VersionDeletion{}, fmt.Errorf("sm: commit tx: %w", err)
	}
	fields := []zap.Field{
		zap.String("object_id", objectID.String()), zap.String("version_id", versionID.String()),
		zap.Bool("bypass_governance", bypassGovernance),
	}
	if out.CurrentVersionID != uuid.Nil() {
		fields = append(fields, zap.String("current_version_id", out.CurrentVersionID.String()))
	}
	if out.StorageKey != "" {
		fields = append(fields, zap.String("key", out.StorageKey))
	}
	logger.FromContext(ctx).Info("object version deleted; the purge drainer deletes its key", fields...)
	return out, nil
}

// lockRepoint locks objectID, then its AVAILABLE version versionID, and reads
// what a repoint is decided on. A version that is not one is
// ErrVersionNotFound; an object that is gone is ErrNotFound.
func lockRepoint(ctx context.Context, exec dbExec, objectID, versionID uuid.UUID) (repointObject, repointVersion, error) {
	const lockObject = `
        SELECT state, storage_key, resource_version, current_version_id
          FROM objects WHERE id = $1 FOR UPDATE
    `
	const lockVersion = `
        SELECT id, is_delete_marker, storage_key
          FROM object_versions
         WHERE id = $1 AND object_id = $2 AND state = 'AVAILABLE'
         FOR UPDATE
    `
	var o repointObject
	if err := exec.QueryRow(ctx, lockObject, objectID).Scan(
		&o.state, &o.storageKey, &o.resourceVersion, &o.currentVersion); err != nil {
		if isNoRows(err) {
			return repointObject{}, repointVersion{}, ErrNotFound
		}
		return repointObject{}, repointVersion{}, fmt.Errorf("sm: lock object: %w", err)
	}
	var v repointVersion
	if err := exec.QueryRow(ctx, lockVersion, versionID, objectID).Scan(&v.id, &v.marker, &v.storageKey); err != nil {
		if isNoRows(err) {
			return repointObject{}, repointVersion{}, ErrVersionNotFound
		}
		return repointObject{}, repointVersion{}, fmt.Errorf("sm: lock version: %w", err)
	}
	return o, v, nil
}

// moveOffVersion points objectID at its newest AVAILABLE version with bytes
// other than versionID, once check accepts that version's key, and returns
// it. ErrLastVersionWithBytes when there is none.
func moveOffVersion(ctx context.Context, exec dbExec, objectID, versionID uuid.UUID, check func(context.Context, string) error) (uuid.UUID, error) {
	const replacement = `
        SELECT id, storage_key
          FROM object_versions
         WHERE object_id = $1 AND id <> $2
           AND state = 'AVAILABLE' AND NOT is_delete_marker AND storage_key IS NOT NULL
         ORDER BY created_at DESC, id DESC
         LIMIT 1
    `
	var (
		next uuid.UUID
		key  string
	)
	if err := exec.QueryRow(ctx, replacement, objectID, versionID).Scan(&next, &key); err != nil {
		if isNoRows(err) {
			return uuid.Nil(), ErrLastVersionWithBytes
		}
		return uuid.Nil(), fmt.Errorf("sm: find the version to move to: %w", err)
	}
	if check != nil {
		if err := check(ctx, key); err != nil {
			return uuid.Nil(), err
		}
	}
	if err := pointObjectAt(ctx, exec, objectID, next); err != nil {
		return uuid.Nil(), err
	}
	return next, nil
}

// pointObjectAt makes versionID the version objectID reads as: its key and
// the content it was written with. Unlike a promote's it leaves where the
// bytes are placed and the upload's anchor alone — the version's bytes are
// in the object's bucket — and marks the content as changed
// (bytes_written_at), so a copy of the object compared by it is redone. The
// key may move only to the current version's (objects_keep_storage_key), so
// the pointer moves with it.
func pointObjectAt(ctx context.Context, exec dbExec, objectID, versionID uuid.UUID) error {
	const q = `
        UPDATE objects o
           SET storage_key = v.storage_key,
               current_version_id = v.id,
               etag = v.etag,
               size_bytes = v.size_bytes,
               checksum_algorithm = v.checksum_algorithm,
               checksum = v.checksum,
               checksum_part_size_bytes = v.checksum_part_size_bytes,
               content_type = COALESCE(v.content_type, o.content_type),
               metadata = v.metadata,
               tags = v.tags,
               bytes_written_at = clock_timestamp()
          FROM object_versions v
         WHERE o.id = $1 AND v.id = $2
    `
	if _, err := exec.Exec(ctx, q, objectID, versionID); err != nil {
		return fmt.Errorf("sm: point object at version: %w", err)
	}
	return nil
}

// refuseUnderMarkerLock refuses, with ErrVersionLocked, the delete of a
// version written before a delete marker of the same object that holds a
// lock still in force: a legal hold, or a retention bypassGovernance does not
// lift. Such a lock was set on a trashed object before locks went to the
// version owning its bytes; which version that marker hid cannot be told, so
// it holds every version written before it (migration 165).
func refuseUnderMarkerLock(ctx context.Context, exec dbExec, objectID, versionID uuid.UUID, bypassGovernance bool) error {
	const q = `
        SELECT m.id::text
          FROM object_versions v
          JOIN object_versions m ON m.object_id = v.object_id AND m.is_delete_marker
                                AND m.created_at > v.created_at
          JOIN object_locks l    ON l.version_id = m.id
         WHERE v.id = $1 AND v.object_id = $2
           AND (l.legal_hold
                OR (l.retain_until > now() AND (l.mode = 'COMPLIANCE' OR NOT $3::bool)))
         LIMIT 1
    `
	var markerID string
	err := exec.QueryRow(ctx, q, versionID, objectID, bypassGovernance).Scan(&markerID)
	if isNoRows(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sm: read the locks of later delete markers: %w", err)
	}
	logger.FromContext(ctx).Warn("refused to delete a version a later delete marker's lock holds",
		zap.String("object_id", objectID.String()), zap.String("version_id", versionID.String()),
		zap.String("marker_version_id", markerID))
	return fmt.Errorf("%w: delete marker %s written after it holds a lock", ErrVersionLocked, markerID)
}

// deleteVersionOwingKey deletes versionID and owes its key, if it has one,
// to the purge drainer in the bucket its bytes were written to: the bytes at
// once, and the key again once no URL can write there any more. Neither
// announces anything: the debts are the ones objects_owe_version_keys writes
// for each version of a deleted object (migration 169).
// The key is never one the object still serves: the version holding that
// one was moved off first. A lock still in force, the version's own or a
// later delete marker's (refuseUnderMarkerLock), is ErrVersionLocked;
// bypassGovernance lifts a GOVERNANCE retention of the marker's as the
// caller's session setting lifts the version's own.
func deleteVersionOwingKey(ctx context.Context, exec dbExec, objectID, versionID uuid.UUID, bypassGovernance bool) (string, error) {
	if err := refuseUnderMarkerLock(ctx, exec, objectID, versionID, bypassGovernance); err != nil {
		return "", err
	}
	const owe = `
        INSERT INTO pending_purges
            (tenant_id, object_id, bucket_id, collection_name, path, storage_key,
             next_attempt_at, writable_until, version_bytes)
        SELECT o.tenant_id, o.id, COALESCE(v.upload_bucket_id, o.placement_bucket_id),
               c.name, o.path, v.storage_key,
               GREATEST(now(), d.writable_until), d.writable_until, d.version_bytes
          FROM object_versions v
          JOIN objects o     ON o.id = v.object_id
          JOIN collections c ON c.id = o.collection_id
         CROSS JOIN LATERAL (
               SELECT now() AS writable_until, true AS version_bytes
                WHERE v.state = 'AVAILABLE'
               UNION ALL
               SELECT v.presign_expires_at, false
                WHERE v.state = 'PENDING' OR v.presign_expires_at > now()) d
         WHERE v.id = $1 AND o.id = $2
           AND v.storage_key IS NOT NULL
           AND v.storage_key <> o.storage_key
           AND COALESCE(v.upload_bucket_id, o.placement_bucket_id) IS NOT NULL
    `
	const remove = `
        DELETE FROM object_versions WHERE id = $1 AND object_id = $2
     RETURNING storage_key
    `
	if _, err := exec.Exec(ctx, owe, versionID, objectID); err != nil {
		return "", fmt.Errorf("sm: owe the version's key: %w", err)
	}
	var key *string
	if err := exec.QueryRow(ctx, remove, versionID, objectID).Scan(&key); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == sqlStateCheckViolation {
			return "", fmt.Errorf("%w: %s", ErrVersionLocked, pgErr.Message)
		}
		return "", fmt.Errorf("sm: delete version: %w", err)
	}
	if key == nil {
		return "", nil
	}
	return *key, nil
}
