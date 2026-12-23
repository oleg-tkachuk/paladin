package statemachine

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
)

// A new version of an object, uploaded to a key that already exists in a
// bucket with versioning on, is written PENDING under a key of its own
// (ADR-0054, stage 2a). Its promote confirms the bytes, makes it AVAILABLE
// and current, and moves the object row onto it: objects.storage_key and
// current_version_id change together, with the bytes the row records, so
// every reader of the row serves the new version. Versions are a separate
// automaton from the object's own:
//
//	PENDING version ─(event|rpc|reconciler)→ AVAILABLE, current
//	PENDING version ─(URL expired + no bytes, bad bytes)→ ∅ (row removed, key owed)

// ErrObjectNotAvailable is a version promote of an object that is not
// AVAILABLE — trashed, or gone — since the version was signed. The version
// stays PENDING; the reconciler discards it once its URL has expired.
var ErrObjectNotAvailable = errors.New("the version's object is not available")

// ErrVersionPlacement is a version whose URL was signed in a bucket other
// than the one the object's bytes are in: its collection was rebound since.
// An object's versions share its bucket, which a storage migration moves
// together (ADR-0054, stage 4b), so such a version is not promoted. The version stays PENDING.
var ErrVersionPlacement = errors.New("the version's bytes are not in the bucket the object's other versions are in")

// versionRegistration is what a version promote is decided on, read under
// the object's and the version's lock.
type versionRegistration struct {
	registration
	objectID       uuid.UUID
	anchorBucketID pgtype.UUID
	objectState    string
	placementID    pgtype.UUID
	// replacesCurrent: an upload with replace_existing in a bucket with
	// versioning off (migration 164), whose promote deletes the version the
	// object read as.
	replacesCurrent bool
}

// ReplacedVersion is the version a replacing upload's promote deleted, its
// key owed to the purge drainer (ADR-0054, stage 5c).
type ReplacedVersion struct {
	TenantID  uuid.UUID
	ObjectID  uuid.UUID
	VersionID uuid.UUID
	// SizeBytes is what its bytes counted in the quota.
	SizeBytes int64
	// StorageKey is the key owed.
	StorageKey string
}

// VersionPromotion is what PromoteVersionInTx did.
type VersionPromotion struct {
	// Changed: the version was promoted by this call.
	Changed bool
	// Replaced is the version the promote deleted, for a replacing upload;
	// nil otherwise.
	Replaced *ReplacedVersion
}

// ReplacedHook runs on the transaction of a promote that replaced a
// version, after its delete: what a version's delete owes besides its key,
// announcing it and the copies a storage migration in flight made of it.
type ReplacedHook func(ctx context.Context, tx pgx.Tx, r ReplacedVersion) error

// SetReplacedHook sets what a replacing promote runs on its transaction.
// Unset, the replace still deletes the version and owes its key, and says
// so in the log.
func (t *Transitioner) SetReplacedHook(h ReplacedHook) { t.replaced = h }

// PromoteVersionInTx confirms the bytes of the PENDING version versionID and
// makes it the object's current version, running onPromoted on the same
// transaction (ADR-0003), only when the promote changed something. A
// version that is not PENDING any more — promoted already, or discarded —
// changes nothing (false). Bytes that break the version's registration are
// ErrContentMismatch; bytes confirmed anywhere but the version's anchor are
// ErrNotAnchored; an object no longer AVAILABLE is ErrObjectNotAvailable,
// and one whose bytes are in another bucket ErrVersionPlacement. The
// version is left PENDING for each.
//
// A version uploaded to replace (replaces_current) deletes the version the
// object read as once it is current, owing that version's key, on the same
// transaction, and runs the ReplacedHook there; a lock still in force on it
// refuses the promote with ErrVersionLocked, and nothing changes.
//
// The bytes the object named until now stay with the version that holds
// their key: a row from before versions had keys, or one written before
// versioning was turned on, first gets a version that holds them, so no key
// is left that no row owns.
func (t *Transitioner) PromoteVersionInTx(
	ctx context.Context,
	versionID uuid.UUID,
	placed *Placement,
	etag string,
	sizeBytes int64,
	checksum, sequencer string,
	source Source,
	onPromoted func(ctx context.Context, tx pgx.Tx) error,
) (VersionPromotion, error) {
	tx, err := t.pool.Begin(ctx)
	if err != nil {
		return VersionPromotion{}, fmt.Errorf("sm: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op once committed

	reg, err := lockVersionRegistration(ctx, tx, versionID)
	if isNoRows(err) {
		return VersionPromotion{}, nil
	}
	if err != nil {
		return VersionPromotion{}, err
	}
	if reg.state != string(StatePending) {
		return VersionPromotion{}, nil
	}
	if err := reg.check(sizeBytes, checksum, sequencer); err != nil {
		return VersionPromotion{}, err
	}
	if err := reg.anchoredAt(placed); err != nil {
		return VersionPromotion{}, err
	}
	if State(reg.objectState) != StateAvailable {
		return VersionPromotion{}, fmt.Errorf("%w: object %s is %s", ErrObjectNotAvailable, reg.objectID, reg.objectState)
	}
	if reg.placementID != reg.anchorBucketID {
		return VersionPromotion{}, fmt.Errorf("%w: version %s", ErrVersionPlacement, versionID)
	}
	if err := keepCurrentBytesOwned(ctx, tx, reg.objectID); err != nil {
		return VersionPromotion{}, err
	}
	var replaced *ReplacedVersion
	if reg.replacesCurrent {
		if replaced, err = currentVersionWithBytes(ctx, tx, reg.objectID); err != nil {
			return VersionPromotion{}, err
		}
	}
	settled := placed != nil && placed.Settled
	if err := makeVersionCurrent(ctx, tx, reg, versionID, etag, sizeBytes, checksum, sequencer, settled); err != nil {
		return VersionPromotion{}, err
	}
	if err := lockByBucketDefault(ctx, tx, reg.objectID, versionID); err != nil {
		return VersionPromotion{}, err
	}
	if replaced != nil {
		if err := t.replace(ctx, tx, replaced); err != nil {
			return VersionPromotion{}, err
		}
	}
	if onPromoted != nil {
		if err := onPromoted(ctx, tx); err != nil {
			return VersionPromotion{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return VersionPromotion{}, fmt.Errorf("sm: commit tx: %w", err)
	}
	recordTransition(ctx, string(source), string(StateAvailable))
	fields := []zap.Field{
		zap.String("object_id", reg.objectID.String()),
		zap.String("version_id", versionID.String()),
		zap.String("source", string(source)),
	}
	if replaced != nil {
		fields = append(fields, zap.String("replaced_version_id", replaced.VersionID.String()))
	}
	logger.FromContext(ctx).Info("object version promoted and made current", fields...)
	return VersionPromotion{Changed: true, Replaced: replaced}, nil
}

// currentVersionWithBytes reads the version holding the object's key, the
// one a replace deletes, under the object's lock: keepCurrentBytesOwned has
// made sure there is one. None, for an object whose key no version holds,
// replaces nothing.
func currentVersionWithBytes(ctx context.Context, exec dbExec, objectID uuid.UUID) (*ReplacedVersion, error) {
	// Versioning turned on since the upload was signed keeps the version: the
	// bucket keeps history now, and the upload adds to it. FOR SHARE holds
	// the flag until the promote commits.
	const versioned = `
        SELECT b.versioning_enabled
          FROM objects o
          JOIN collections c ON c.id = o.collection_id
          JOIN buckets b     ON b.id = c.bucket_id
         WHERE o.id = $1
           FOR SHARE OF b
    `
	var on bool
	if err := exec.QueryRow(ctx, versioned, objectID).Scan(&on); err != nil {
		return nil, fmt.Errorf("sm: read the versioning of the bucket a replace deletes in: %w", err)
	}
	if on {
		logger.FromContext(ctx).Info("versioning was turned on since the replacing upload was signed; keeping the version it would replace",
			zap.String("object_id", objectID.String()))
		return nil, nil
	}
	const q = `
        SELECT v.tenant_id, v.id, COALESCE(v.size_bytes, 0), v.storage_key
          FROM object_versions v
          JOIN objects o ON o.id = v.object_id
         WHERE o.id = $1
           AND v.state = 'AVAILABLE'
           AND NOT v.is_delete_marker
           AND v.storage_key = o.storage_key
    `
	r := ReplacedVersion{ObjectID: objectID}
	err := exec.QueryRow(ctx, q, objectID).Scan(&r.TenantID, &r.VersionID, &r.SizeBytes, &r.StorageKey)
	if isNoRows(err) {
		logger.FromContext(ctx).Warn("a replacing upload found no version holding the object's bytes; replacing none",
			zap.String("object_id", objectID.String()))
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("sm: read the version a replace deletes: %w", err)
	}
	return &r, nil
}

// lockByBucketDefault puts versionID, just promoted, under its bucket's
// default retention (ADR-0013), on the promote's transaction, so a version
// is never AVAILABLE unlocked in a bucket that locks every version, whichever
// path promoted it. A lock already on the version (an explicit retention set
// first) is kept. The bucket is the one the object's collection is bound to,
// as the upload decided its versioning on.
func lockByBucketDefault(ctx context.Context, exec dbExec, objectID, versionID uuid.UUID) error {
	const q = `
        INSERT INTO object_locks (tenant_id, version_id, mode, retain_until, legal_hold)
        SELECT o.tenant_id, $2, b.object_lock_default_mode,
               now() + make_interval(secs => b.object_lock_default_retention_seconds), false
          FROM objects o
          JOIN collections c ON c.id = o.collection_id
          JOIN buckets b     ON b.id = c.bucket_id
         WHERE o.id = $1
           AND b.object_lock_enabled
           AND b.object_lock_default_mode IS NOT NULL
           AND b.object_lock_default_retention_seconds > 0
        ON CONFLICT (version_id) DO NOTHING
    `
	tag, err := exec.Exec(ctx, q, objectID, versionID)
	if err != nil {
		return fmt.Errorf("sm: lock version %s by its bucket's default: %w", versionID, err)
	}
	if tag.RowsAffected() > 0 {
		logger.FromContext(ctx).Info("promoted version locked by its bucket's default retention",
			zap.String("object_id", objectID.String()), zap.String("version_id", versionID.String()))
	}
	return nil
}

// replace deletes r, the version the object read as before a replacing
// promote, owing its key, and runs the ReplacedHook on the same transaction.
// The object has moved off it already. A lock in force refuses it
// (ErrVersionLocked); no governance bypass is taken. The links pinned to r
// are orphaned by its delete (migration 162); those that pinned no version,
// made before the object had one, served the same bytes and are orphaned
// here, on the change, rather than at their next redemption.
func (t *Transitioner) replace(ctx context.Context, tx pgx.Tx, r *ReplacedVersion) error {
	if _, err := deleteVersionOwingKey(ctx, tx, r.ObjectID, r.VersionID, false); err != nil {
		return err
	}
	const orphanUnpinned = `
        UPDATE share_links
           SET orphaned_at = now()
         WHERE object_id = $1 AND version_id IS NULL
           AND orphaned_at IS NULL AND revoked_at IS NULL
    `
	tag, err := tx.Exec(ctx, orphanUnpinned, r.ObjectID)
	if err != nil {
		return fmt.Errorf("sm: orphan the links on the replaced bytes: %w", err)
	}
	logger.FromContext(ctx).Info("a replace deleted the version the object read as",
		zap.String("object_id", r.ObjectID.String()), zap.String("version_id", r.VersionID.String()),
		zap.Int64("unpinned_links_orphaned", tag.RowsAffected()))
	if t.replaced == nil {
		logger.FromContext(ctx).Warn("a replace deleted a version with no hook to announce it",
			zap.String("object_id", r.ObjectID.String()), zap.String("version_id", r.VersionID.String()))
		return nil
	}
	return t.replaced(ctx, tx, *r)
}

// lockVersionRegistration locks the version's object, then the version, for
// the rest of the transaction, and reads what the promote is decided on. The
// object goes first: every path that moves the object's current version
// locks it, so two promotes of one object serialize there.
func lockVersionRegistration(ctx context.Context, exec dbExec, versionID uuid.UUID) (versionRegistration, error) {
	const objectOf = `SELECT object_id FROM object_versions WHERE id = $1`
	const lockObject = `SELECT state, placement_bucket_id FROM objects WHERE id = $1 FOR UPDATE`
	const lockVersion = `
        SELECT v.state, v.size_bytes, v.checksum, sb.name, b.name, v.upload_bucket_id, v.replaces_current
          FROM object_versions v
          LEFT JOIN buckets b           ON b.id = v.upload_bucket_id
          LEFT JOIN storage_backends sb ON sb.id = b.backend_id
         WHERE v.id = $1
         FOR UPDATE OF v
    `
	var r versionRegistration
	if err := exec.QueryRow(ctx, objectOf, versionID).Scan(&r.objectID); err != nil {
		return versionRegistration{}, lockErr(err, "read version's object")
	}
	if err := exec.QueryRow(ctx, lockObject, r.objectID).Scan(&r.objectState, &r.placementID); err != nil {
		return versionRegistration{}, lockErr(err, "lock version's object")
	}
	if err := exec.QueryRow(ctx, lockVersion, versionID).Scan(
		&r.state, &r.size, &r.checksum, &r.anchorBackend, &r.anchorBucket, &r.anchorBucketID, &r.replacesCurrent); err != nil {
		return versionRegistration{}, lockErr(err, "lock version")
	}
	return r, nil
}

// lockErr passes pgx.ErrNoRows through as it is, for isNoRows, and wraps
// anything else with what was being done.
func lockErr(err error, doing string) error {
	if isNoRows(err) {
		return err
	}
	return fmt.Errorf("sm: %s: %w", doing, err)
}

// keepCurrentBytesOwned makes sure a version holds the key the object names
// before the object leaves it. A current version from before versions had
// keys (migration 153) takes it; an object with no version holding it — one
// written before versioning was turned on — gets one, dated when those bytes
// were confirmed, so the history lists it older than the version replacing
// it.
func keepCurrentBytesOwned(ctx context.Context, exec dbExec, objectID uuid.UUID) error {
	const adoptCurrent = `
        UPDATE object_versions v
           SET storage_key = o.storage_key
          FROM objects o
         WHERE o.id = $1
           AND v.id = o.current_version_id
           AND v.storage_key IS NULL
           AND NOT v.is_delete_marker
           AND NOT EXISTS (SELECT 1 FROM object_versions w WHERE w.storage_key = o.storage_key)
    `
	const snapshot = `
        INSERT INTO object_versions (
            id, tenant_id, object_id, is_delete_marker,
            size_bytes, etag, checksum_algorithm, checksum, checksum_part_size_bytes,
            content_type, metadata, tags, storage_key, created_at
        )
        SELECT $2::uuid, o.tenant_id, o.id, false,
               o.size_bytes, o.etag, o.checksum_algorithm, o.checksum, o.checksum_part_size_bytes,
               o.content_type, o.metadata, o.tags, o.storage_key,
               COALESCE(o.committed_at, o.created_at)
          FROM objects o
         WHERE o.id = $1
           AND NOT EXISTS (SELECT 1 FROM object_versions w WHERE w.storage_key = o.storage_key)
    `
	if _, err := exec.Exec(ctx, adoptCurrent, objectID); err != nil {
		return fmt.Errorf("sm: current version takes the object's key: %w", err)
	}
	snapshotID := uuid.NewV7()
	tag, err := exec.Exec(ctx, snapshot, objectID, snapshotID)
	if err != nil {
		return fmt.Errorf("sm: record the object's current bytes as a version: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	// The bytes become a version now, so the bucket's default lock covers
	// them as it covers every version written into the bucket.
	if err := lockByBucketDefault(ctx, exec, objectID, snapshotID); err != nil {
		return err
	}
	logger.FromContext(ctx).Info("recorded the object's current bytes as a version before replacing them",
		zap.String("object_id", objectID.String()), zap.String("version_id", snapshotID.String()))
	return nil
}

// makeVersionCurrent marks the version AVAILABLE with the bytes confirmed,
// then points the object row at it. The order is the trigger's
// (objects_keep_storage_key, migration 155): the object's key may move only
// to the key of an AVAILABLE version it names as current. The object takes
// the version's anchor, which the reconciler settles as it settles any
// promoted object's (ADR-0051); the version's own is cleared.
func makeVersionCurrent(ctx context.Context, exec dbExec, reg versionRegistration, versionID uuid.UUID, etag string, sizeBytes int64, checksum, sequencer string, settled bool) error {
	const promoteVersion = `
        UPDATE object_versions
           SET state = 'AVAILABLE',
               etag = NULLIF($2, ''),
               size_bytes = CASE WHEN $3 > 0 THEN $3 ELSE size_bytes END,
               checksum = COALESCE(NULLIF($4, ''), checksum),
               sequencer = NULLIF($5, ''),
               upload_bucket_id = NULL,
               created_at = now()
         WHERE id = $1
    `
	const pointObject = `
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
               sequencer = v.sequencer,
               committed_at = now(),
               bytes_written_at = clock_timestamp(),
               presign_expires_at = v.presign_expires_at,
               placement_bucket_id = $3::uuid,
               upload_bucket_id = CASE WHEN $4::boolean THEN NULL ELSE $3::uuid END
          FROM object_versions v
         WHERE o.id = $1
           AND v.id = $2
    `
	if _, err := exec.Exec(ctx, promoteVersion, versionID, etag, sizeBytes, checksum, sequencer); err != nil {
		return fmt.Errorf("sm: promote version: %w", err)
	}
	if _, err := exec.Exec(ctx, pointObject, reg.objectID, versionID, reg.anchorBucketID, settled); err != nil {
		return fmt.Errorf("sm: make version current: %w", err)
	}
	return nil
}

// DiscardVersion deletes a PENDING version that will never become AVAILABLE
// — its bytes broke its registration — and logs and counts why. The delete
// owes its key to the purge drainer until its URL has expired (migration
// 155). Idempotent: a version that is gone, or no longer PENDING, is left
// alone.
func (t *Transitioner) DiscardVersion(ctx context.Context, versionID uuid.UUID, reason FailureReason) error {
	const q = `
        DELETE FROM object_versions
         WHERE id = $1 AND state = 'PENDING'
     RETURNING object_id, tenant_id, storage_key, presign_expires_at
    `
	_, err := t.discardVersion(ctx, q, reason, versionID)
	return err
}

// DiscardExpiredVersion is DiscardVersion for a version the reconciler
// scanned as expired (ScanExpiredVersions): deleted only while it is still
// PENDING and its URL is past grace. It reports whether it was discarded.
func (t *Transitioner) DiscardExpiredVersion(ctx context.Context, versionID uuid.UUID, grace time.Duration, reason FailureReason) (bool, error) {
	const q = `
        DELETE FROM object_versions
         WHERE id = $1 AND state = 'PENDING'
           AND presign_expires_at < now() - $2::interval
     RETURNING object_id, tenant_id, storage_key, presign_expires_at
    `
	return t.discardVersion(ctx, q, reason, versionID, grace.String())
}

// discardVersion runs the discard statement q of versionID, its further
// arguments after it, and records what it deleted. It reports whether a row
// was deleted.
func (t *Transitioner) discardVersion(ctx context.Context, q string, reason FailureReason, versionID uuid.UUID, args ...any) (bool, error) {
	var (
		objectID, tenantID uuid.UUID
		storageKey         *string
		urlExpiry          *time.Time
	)
	err := t.pool.QueryRow(ctx, q, append([]any{versionID}, args...)...).Scan(&objectID, &tenantID, &storageKey, &urlExpiry)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("sm: discard version %s: %w", versionID, err)
	}
	recordFailure(ctx, reason)
	fields := []zap.Field{
		zap.String("object_id", objectID.String()),
		zap.String("tenant_id", tenantID.String()),
		zap.String("version_id", versionID.String()),
		zap.String("reason", string(reason)),
	}
	if storageKey != nil {
		fields = append(fields, zap.String("key", *storageKey))
	}
	if urlExpiry != nil {
		fields = append(fields, zap.Time("url_expires_at", *urlExpiry))
	}
	logger.FromContext(ctx).Warn("object version failed and was discarded; the purge drainer deletes its key once its URL has expired", fields...)
	return true, nil
}

// ExpiredVersion is a PENDING version ScanExpiredVersions found past its
// URL's expiry by the grace, with the bucket its URL is signed for — the one
// the reconciler HEADs — and the state the bucket gate decides on there.
type ExpiredVersion struct {
	VersionID      uuid.UUID
	ObjectID       uuid.UUID
	BucketID       pgtype.UUID
	BackendName    string
	BucketName     string
	Enabled        bool
	ReadOnly       bool
	ProvisionState string
}

// ScanExpiredVersions returns up to limit PENDING versions whose URL expired
// more than grace ago, oldest first, leaving out the buckets of deferred and
// the tenants in the trash, as ScanExpiredAnchors does for objects.
func (t *Transitioner) ScanExpiredVersions(ctx context.Context, grace time.Duration, limit int, deferred []pgtype.UUID) ([]ExpiredVersion, error) {
	const q = `
        SELECT v.id, v.object_id, b.id, sb.name, b.name, sb.enabled, sb.read_only, b.provision_state
          FROM object_versions v
          JOIN buckets b           ON b.id = v.upload_bucket_id
          JOIN storage_backends sb ON sb.id = b.backend_id
         WHERE v.state = 'PENDING'
           AND v.presign_expires_at < now() - $1::interval
           AND NOT EXISTS (SELECT 1 FROM tenants t
                            WHERE t.id = v.tenant_id AND t.deleted_at IS NOT NULL)
           AND NOT (b.id = ANY($3::uuid[]))
         ORDER BY v.presign_expires_at
         LIMIT $2
    `
	if deferred == nil {
		deferred = []pgtype.UUID{}
	}
	rows, err := t.pool.Query(ctx, q, grace.String(), limit, deferred)
	if err != nil {
		return nil, fmt.Errorf("sm: scan expired versions: %w", err)
	}
	defer rows.Close()
	var out []ExpiredVersion
	for rows.Next() {
		var v ExpiredVersion
		if err := rows.Scan(&v.VersionID, &v.ObjectID, &v.BucketID, &v.BackendName, &v.BucketName,
			&v.Enabled, &v.ReadOnly, &v.ProvisionState); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
