package worker

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	celpkg "cel.dev/cel-go/cel"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// NoncurrentExpiry is what a noncurrent_expiration rule needs to delete an
// object's older versions (ADR-0054, stage 4c): the delete the API's
// DeleteObjectVersion runs, owing the copies a storage migration in flight
// left in its other bucket and announcing paladin.object.version_deleted on
// the delete's transaction, then crediting the bytes to the quota.
type NoncurrentExpiry struct {
	Versions        ExpirableVersionSource
	Deleter         VersionDeleter
	MigrationCopies MigrationCopyOwer
	Events          EventProducer
	// Quota is optional: the quota reconciler corrects a credit not given.
	Quota VersionQuota
}

// ExpirableVersionSource lists, page by page, the versions under (tenant,
// collection) that stopped being current by cutoff, past the keepNewest
// most recent noncurrent ones of their object, and not locked.
type ExpirableVersionSource interface {
	IterateExpirableVersions(ctx context.Context, tenantID uuid.UUID, collection string, cutoff time.Time, keepNewest uint32, cb func(ExpirableVersion) error) error
}

// ExpirableVersion is one version a noncurrent expiration may delete, with
// its object as the rule's match reads it.
type ExpirableVersion struct {
	Object    LifecycleObjectRow
	VersionID uuid.UUID
	SizeBytes int64
}

// VersionDeleter is the state machine's version delete;
// *statemachine.Transitioner satisfies it.
type VersionDeleter interface {
	DeleteVersionInTx(ctx context.Context, objectID, versionID uuid.UUID, expectedRV int64, bypassGovernance bool,
		checkReplacement func(ctx context.Context, storageKey string) error,
		onDeleted func(ctx context.Context, tx pgx.Tx, d statemachine.VersionDeletion) error) (statemachine.VersionDeletion, error)
}

// MigrationCopyOwer owes, on the delete's transaction, the copies of the
// keys it owed that a storage migration in flight holds in its other bucket.
type MigrationCopyOwer interface {
	OweMigrationCopiesTx(ctx context.Context, tx pgx.Tx, tenantID, objectID uuid.UUID) error
}

// VersionQuota credits a deleted version's bytes.
type VersionQuota interface {
	OnVersionDeleted(ctx context.Context, tenantID, objectID uuid.UUID, sizeBytes int64) error
}

// versionDeleteSourceLifecycle is the source a lifecycle expiry's
// version_deleted event names, telling it apart from DeleteObjectVersion's.
const versionDeleteSourceLifecycle = "lifecycle"

// errVersionBecameCurrent refuses the delete of a version that is the one
// its object reads as by the time the delete runs: a noncurrent expiration
// never moves an object to another version.
var errVersionBecameCurrent = errors.New("the version is current again")

// errNoNoncurrentExpiry is a noncurrent_expiration rule on a worker wired
// with nothing to delete versions through.
var errNoNoncurrentExpiry = errors.New("noncurrent_expiration set but no version expiry wired")

// Log keys of the noncurrent expiry's lines.
const (
	logKeyVersionID = "version_id"
	logKeyCutoff    = "cutoff"
)

// noncurrentExpirer is a compiled noncurrent_expiration rule.
type noncurrentExpirer struct {
	id         string
	cutoff     time.Time
	keepNewest uint32
	// match, when non-nil, gates the expiry on the object; nil matches all.
	match celpkg.Program
}

// hasObjectRules reports whether any rule acts on objects themselves, which
// the bucket gate decides as a metadata write.
func hasObjectRules(rules []admindomain.LifecycleRule) bool {
	for _, r := range rules {
		if r.NoncurrentExpiration == nil {
			return true
		}
	}
	return false
}

// hasNoncurrentRules reports whether any rule deletes versions, which the
// bucket gate decides as a write of bytes, as DeleteObjectVersion is.
func hasNoncurrentRules(rules []admindomain.LifecycleRule) bool {
	for _, r := range rules {
		if r.NoncurrentExpiration != nil {
			return true
		}
	}
	return false
}

// buildNoncurrentExpirers compiles the enabled noncurrent_expiration rules,
// skipping one whose match does not compile, as buildExpirers does, and
// returning the first rule skipped so the tick reports it.
func buildNoncurrentExpirers(rules []admindomain.LifecycleRule, now time.Time, eval *cel.Evaluator, logger *zap.Logger) ([]noncurrentExpirer, error) {
	var (
		out   []noncurrentExpirer
		first error
	)
	for _, r := range rules {
		n := r.NoncurrentExpiration
		if n == nil || !r.Enabled || n.After <= 0 {
			continue
		}
		var prog celpkg.Program
		if r.Match != "" {
			if eval == nil {
				logger.Error("rule has match but no CEL evaluator wired (configuration error)",
					zap.String(logKeyRule, r.ID))
				keepFirst(&first, fmt.Errorf("lifecycle rule %s: %w", r.ID, errNoEvaluator))
				continue
			}
			compiled, err := eval.Compile(cel.ObjectSchema, r.Match)
			if err != nil {
				logger.Error("malformed CEL match — rule will not run; fix at write time via SetLifecycleRules",
					zap.String(logKeyRule, r.ID), zap.String("match", r.Match), zap.Error(err))
				keepFirst(&first, fmt.Errorf("lifecycle rule %s: %w", r.ID, err))
				continue
			}
			prog = compiled
		}
		out = append(out, noncurrentExpirer{id: r.ID, cutoff: now.Add(-n.After), keepNewest: n.KeepNewest, match: prog})
	}
	return out, first
}

// processNoncurrent deletes the versions every noncurrent_expiration rule of
// b expires, collection by collection, and returns the first failure it
// logged. A version skipped — locked, made current again, its object changed
// since the read — is logged and left for the next tick, and fails nothing.
func (w *LifecycleWorker) processNoncurrent(ctx context.Context, b admindomain.Bucket) error {
	expirers, first := buildNoncurrentExpirers(b.LifecycleRules, w.Now(), w.CELEvaluator, w.log())
	if len(expirers) == 0 {
		return first
	}
	n := w.Noncurrent
	if n == nil || n.Versions == nil || n.Deleter == nil || n.MigrationCopies == nil || n.Events == nil {
		w.log().Error("bucket has a noncurrent_expiration rule but no version expiry is wired (configuration error)",
			zap.String(logKeyBackend, b.BackendID), zap.String(logKeyBucket, b.BucketName))
		keepFirst(&first, errNoNoncurrentExpiry)
		return first
	}
	bindings, err := w.Buckets.ListCollectionBindings(ctx, b.BackendID, b.BucketName)
	if err != nil {
		w.log().Warn("failed to list collection bindings",
			zap.String(logKeyBackend, b.BackendID), zap.String(logKeyBucket, b.BucketName), zap.Error(err))
		keepFirst(&first, err)
		return first
	}
	for _, bind := range bindings {
		for _, e := range expirers {
			if ctx.Err() != nil {
				return first
			}
			log := w.log().With(
				zap.String(logKeyTenant, bind.TenantID.String()),
				zap.String(logKeyCollection, bind.Collection),
				zap.String(logKeyBackend, b.BackendID),
				zap.String(logKeyBucket, b.BucketName),
				zap.String(logKeyRule, e.id),
			)
			err := n.Versions.IterateExpirableVersions(ctx, bind.TenantID, bind.Collection, e.cutoff, e.keepNewest,
				func(v ExpirableVersion) error {
					keepFirst(&first, w.expireVersion(ctx, log, b, bind, e, v))
					return nil
				})
			if err != nil {
				log.Warn("failed to list expirable versions", zap.Time(logKeyCutoff, e.cutoff), zap.Error(err))
				keepFirst(&first, err)
			}
		}
	}
	return first
}

// expireVersion deletes one version the rule e expires, if its object
// matches, and returns a failure the tick reports; a skip returns nil.
func (w *LifecycleWorker) expireVersion(ctx context.Context, log *zap.Logger, b admindomain.Bucket, bind CollectionBinding, e noncurrentExpirer, v ExpirableVersion) error {
	fields := []zap.Field{
		zap.String(logKeyObjectID, v.Object.ObjectID.String()),
		zap.String(logKeyKey, v.Object.Key),
		zap.String(logKeyVersionID, v.VersionID.String()),
	}
	if e.match != nil {
		ok, err := cel.Match(e.match, lifecycleRowToCELVars(v.Object))
		if err != nil {
			log.Warn("failed to evaluate match", append(fields, zap.Error(err))...)
			return err
		}
		if !ok {
			return nil
		}
	}
	n := w.Noncurrent
	_, err := n.Deleter.DeleteVersionInTx(ctx, v.Object.ObjectID, v.VersionID, v.Object.ResourceVersion, false,
		func(context.Context, string) error { return errVersionBecameCurrent },
		func(ctx context.Context, tx pgx.Tx, _ statemachine.VersionDeletion) error {
			if err := n.MigrationCopies.OweMigrationCopiesTx(ctx, tx, bind.TenantID, v.Object.ObjectID); err != nil {
				return err
			}
			return n.Events.RecordTx(ctx, tx, bind.TenantID.String(), versionExpiredEvent(b, bind, v, w.Now()))
		})
	if skip := versionExpirySkip(err); skip != "" {
		log.Info("noncurrent version left for a later tick", append(fields, zap.String("reason", skip), zap.Error(err))...)
		return nil
	}
	if err != nil {
		log.Warn("failed to expire noncurrent version", append(fields, zap.Error(err))...)
		return err
	}
	log.Info("expired noncurrent version", fields...)
	if n.Quota != nil {
		if err := n.Quota.OnVersionDeleted(ctx, bind.TenantID, v.Object.ObjectID, v.SizeBytes); err != nil {
			log.Warn("failed to credit an expired version's bytes; the quota reconciler corrects it",
				append(fields, zap.Error(err))...)
		}
	}
	return nil
}

// versionExpirySkip names why a refused delete is a version to leave for a
// later tick rather than a failure, or "" when it is not one.
func versionExpirySkip(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, statemachine.ErrVersionLocked):
		return "locked"
	case errors.Is(err, errVersionBecameCurrent):
		return "current again"
	case errors.Is(err, statemachine.ErrConflict):
		return "object changed since the read"
	case errors.Is(err, statemachine.ErrVersionNotFound):
		return "version already gone"
	case errors.Is(err, statemachine.ErrObjectNotAvailable), errors.Is(err, statemachine.ErrNotFound):
		return "object no longer available"
	}
	return ""
}

// versionExpiredEvent is the paladin.object.version_deleted a lifecycle
// expiry announces: what DeleteObjectVersion's says, with its source.
func versionExpiredEvent(b admindomain.Bucket, bind CollectionBinding, v ExpirableVersion, at time.Time) Event {
	return Event{
		Type:     eventtype.ObjectVersionDeleted,
		At:       at.UTC(),
		TenantID: bind.TenantID.String(),
		ResourceName: fmt.Sprintf("storageBackends/%s/buckets/%s/tenants/%s/collections/%s/objects-by-key/%s",
			b.BackendID, b.BucketName, bind.TenantID, bind.Collection, v.Object.Key),
		Payload: map[string]any{
			eventtype.PayloadTenantID:   bind.TenantID.String(),
			eventtype.PayloadCollection: bind.Collection,
			eventtype.PayloadKey:        v.Object.Key,
			eventtype.PayloadObjectID:   v.Object.ObjectID.String(),
			eventtype.PayloadVersionID:  v.VersionID.String(),
			eventtype.PayloadSource:     versionDeleteSourceLifecycle,
		},
	}
}
