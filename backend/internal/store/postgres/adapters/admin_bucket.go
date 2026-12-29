package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/migstate"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/pgerr"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

type BucketRepoV2 struct {
	q    *sqlc.Queries
	pool *pgxpool.Pool
}

func NewBucketRepoV2(q *sqlc.Queries, pool *pgxpool.Pool) *BucketRepoV2 {
	return &BucketRepoV2{q: q, pool: pool}
}

var _ admindomain.BucketRepository = (*BucketRepoV2)(nil)

// RunInTx runs fn in one transaction — the ADR-0003 seam the bucket handler
// uses to write a lifecycle mutation and its outbox rows atomically.
func (r *BucketRepoV2) RunInTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("bucket: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("bucket: commit tx: %w", err)
	}
	return nil
}

// BackendEnabled reports the enabled state of a storage backend.
// Returns ErrNotFound when the backend id is unknown.
func (r *BucketRepoV2) BackendEnabled(ctx context.Context, backendID string) (bool, error) {
	row, err := r.q.GetStorageBackendV2(ctx, backendID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, admindomain.ErrNotFound
		}
		return false, fmt.Errorf("backend enabled lookup: %w", err)
	}
	return row.Enabled, nil
}

func (r *BucketRepoV2) Create(ctx context.Context, b admindomain.Bucket) error {
	return r.createWith(ctx, r.q, b)
}

// CreateTx runs Create on the caller's tx (ADR-0003).
func (r *BucketRepoV2) CreateTx(ctx context.Context, tx pgx.Tx, b admindomain.Bucket) error {
	return r.createWith(ctx, r.q.WithTx(tx), b)
}

func (r *BucketRepoV2) createWith(ctx context.Context, q *sqlc.Queries, b admindomain.Bucket) error {
	constraints, _ := json.Marshal(b.Constraints)
	if string(constraints) == "null" {
		constraints = []byte("{}")
	}
	state := b.ProvisionState
	if state == "" {
		// Empty input means the caller didn't ask for backend provisioning,
		// so the row is immediately authoritative. The reconciler ignores
		// 'ready' rows.
		state = admindomain.BucketProvisionStateReady
	}
	n, err := q.CreateBucketV2(ctx,
		b.BackendID,
		b.BucketName,
		b.DisplayName,
		b.Region,
		encodeMap(b.Labels),
		pgUUIDOptional(b.OwnerTenantID),
		b.CedarPolicy,
		constraints,
		state,
		b.PublicRead,
		b.PublicBaseURL,
		b.CreatedOnBackend,
	)
	if err != nil {
		// Surface FK + unique violations as typed domain errors so the
		// handler can map them to user-friendly Connect codes instead of
		// leaking raw "buckets_backend_id_fkey (SQLSTATE 23503)" strings.
		switch pgerr.Classify(err) {
		case pgerr.NotNullViolation, pgerr.ForeignKeyViolation:
			// An unknown backend arrives as NOT NULL, not as a foreign key.
			// The INSERT resolves the backend through a subselect —
			// `(SELECT sb.id FROM storage_backends sb WHERE sb.name = $1)` —
			// which yields NULL when the name matches nothing, so the row is
			// rejected by `backend_id NOT NULL` (23502) before any FK is
			// tested. This branch used to match only the FK and carried a
			// comment saying that was "the only realistic source", so the
			// friendly message was unreachable and the caller got
			// `null value in column "backend_id"` as CodeInternal.
			//
			// The FK is kept in the match: it is the shape a direct id write
			// would take, and matching both costs nothing.
			return fmt.Errorf("%w: backend %q is not registered (run BackendService.CreateBackend or declare it in storage.backends)", admindomain.ErrConflict, b.BackendID)
		case pgerr.UniqueViolation:
			// AlreadyExists, not Conflict. Both used to be ErrConflict, which
			// the registry maps to FailedPrecondition — so "this bucket is
			// already there" and "the backend it names is not registered"
			// arrived as the same code, and a client could only tell them
			// apart by reading the prose. They call for opposite responses:
			// one is done, the other needs the backend created first.
			return bucketExists(b)
		}
		return err
	}
	if n == 0 {
		// The query answers a taken (backend, name) with no row rather than
		// the unique violation: see CreateBucketV2.
		return bucketExists(b)
	}
	return nil
}

// bucketExists is the refusal of a create whose (backend, name) is taken.
func bucketExists(b admindomain.Bucket) error {
	return fmt.Errorf("%w: bucket %q already exists in backend %q", admindomain.ErrAlreadyExists, b.BucketName, b.BackendID)
}

// ─── outbox / reconciler ────────────────────────────────────────────────────

func (r *BucketRepoV2) ListPendingProvisions(ctx context.Context, maxAttempts, limit int32) ([]admindomain.BucketProvisionRow, error) {
	if limit <= 0 {
		limit = 25
	}
	if maxAttempts <= 0 {
		maxAttempts = 10
	}
	rows, err := r.q.ListPendingBucketProvisions(ctx, maxAttempts, limit)
	if err != nil {
		return nil, err
	}
	out := make([]admindomain.BucketProvisionRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, admindomain.BucketProvisionRow{
			BackendID:         row.BackendName,
			BucketName:        row.BucketName,
			Region:            row.Region,
			ProvisionState:    row.ProvisionState,
			ProvisionAttempts: row.ProvisionAttempts,
			LastProvisionAt:   timeFrom(row.LastProvisionAt),
			OwnerTenantID:     uuidFrom(row.OwnerTenantID),
			PublicRead:        row.PublicRead,
		})
	}
	return out, nil
}

func (r *BucketRepoV2) MarkProvisionReady(ctx context.Context, backendID, bucketName string) error {
	rows, err := r.q.MarkBucketProvisionReady(ctx, backendID, bucketName)
	if err != nil {
		return err
	}
	if rows == 0 {
		return admindomain.ErrNotFound
	}
	return nil
}

func (r *BucketRepoV2) MarkProvisionFailed(ctx context.Context, backendID, bucketName string, terminal bool, errMsg string) error {
	rows, err := r.q.MarkBucketProvisionFailed(ctx, backendID, bucketName, terminal, errMsg)
	if err != nil {
		return err
	}
	if rows == 0 {
		return admindomain.ErrNotFound
	}
	return nil
}

// ─── outbox / delete path ──────────────────────────────────────────────────

func (r *BucketRepoV2) MarkDeleting(ctx context.Context, backendID, bucketName string, expectedVersion int64) error {
	return r.markDeletingWith(ctx, r.q, backendID, bucketName, expectedVersion)
}

// MarkDeletingTx runs MarkDeleting on the caller's tx (ADR-0003).
func (r *BucketRepoV2) MarkDeletingTx(ctx context.Context, tx pgx.Tx, backendID, bucketName string, expectedVersion int64) error {
	return r.markDeletingWith(ctx, r.q.WithTx(tx), backendID, bucketName, expectedVersion)
}

func (r *BucketRepoV2) markDeletingWith(ctx context.Context, q *sqlc.Queries, backendID, bucketName string, expectedVersion int64) error {
	rows, err := q.MarkBucketDeleting(ctx, backendID, bucketName, expectedVersion)
	if err != nil {
		return err
	}
	if rows == 0 {
		return r.missingOrStale(ctx, q, backendID, bucketName)
	}
	return nil
}

// missingOrStale says why a guarded write touched no row: the bucket is gone,
// or it is there at another resource_version. Both used to come back as a
// version mismatch, so deleting a bucket that does not exist with the version
// check skipped answered ABORTED, which tells a caller to re-read and retry
// what can never succeed. The re-read runs on the write's own queries, so
// inside a tx it sees what the write saw.
func (r *BucketRepoV2) missingOrStale(ctx context.Context, q *sqlc.Queries, backendID, bucketName string) error {
	if _, err := r.getWith(ctx, q, backendID, bucketName); err != nil {
		return err
	}
	return admindomain.ErrVersionMismatch
}

func (r *BucketRepoV2) ListPendingDeletions(ctx context.Context, maxAttempts, limit int32) ([]admindomain.BucketProvisionRow, error) {
	if limit <= 0 {
		limit = 25
	}
	if maxAttempts <= 0 {
		maxAttempts = 10
	}
	rows, err := r.q.ListPendingBucketDeletions(ctx, maxAttempts, limit)
	if err != nil {
		return nil, err
	}
	out := make([]admindomain.BucketProvisionRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, admindomain.BucketProvisionRow{
			BackendID:         row.BackendName,
			BucketName:        row.BucketName,
			Region:            row.Region,
			ProvisionState:    row.ProvisionState,
			ProvisionAttempts: row.ProvisionAttempts,
			LastProvisionAt:   timeFrom(row.LastProvisionAt),
		})
	}
	return out, nil
}

// ListUploadURLDebts pages the keys a bucket marked for deletion still owes
// with writable_until set (ListDeletingBucketUploadURLDebts).
func (r *BucketRepoV2) ListUploadURLDebts(ctx context.Context, backendID, bucketName string, after uuid.UUID, limit int32) ([]admindomain.UploadURLDebt, error) {
	rows, err := r.q.ListDeletingBucketUploadURLDebts(ctx, backendID, bucketName, pgtype.UUID{Bytes: after, Valid: true}, limit)
	if err != nil {
		return nil, err
	}
	out := make([]admindomain.UploadURLDebt, 0, len(rows))
	for _, row := range rows {
		out = append(out, admindomain.UploadURLDebt{
			ID: uuid.UUID(row.ID.Bytes), TenantID: uuid.UUID(row.TenantID.Bytes), StorageKey: row.StorageKey,
		})
	}
	return out, nil
}

func (r *BucketRepoV2) MarkDeletionFailed(ctx context.Context, backendID, bucketName string, terminal bool, errMsg string) error {
	rows, err := r.q.MarkBucketDeletionFailed(ctx, backendID, bucketName, terminal, errMsg)
	if err != nil {
		return err
	}
	if rows == 0 {
		return admindomain.ErrNotFound
	}
	return nil
}

func (r *BucketRepoV2) Get(ctx context.Context, backendID, bucketName string) (admindomain.Bucket, error) {
	return r.getWith(ctx, r.q, backendID, bucketName)
}

// GetTx reads a bucket on the caller's tx so the handler can resolve the
// owner tenant_id (the fan-out target) inside the mutation tx (ADR-0003).
// LockTx row-locks the bucket for the rest of tx.
func (r *BucketRepoV2) LockTx(ctx context.Context, tx pgx.Tx, backendID, bucketName string) error {
	if _, err := r.q.WithTx(tx).LockBucketForDeletion(ctx, backendID, bucketName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return admindomain.ErrNotFound
		}
		return err
	}
	return nil
}

func (r *BucketRepoV2) GetTx(ctx context.Context, tx pgx.Tx, backendID, bucketName string) (admindomain.Bucket, error) {
	return r.getWith(ctx, r.q.WithTx(tx), backendID, bucketName)
}

func (r *BucketRepoV2) getWith(ctx context.Context, q *sqlc.Queries, backendID, bucketName string) (admindomain.Bucket, error) {
	row, err := q.GetBucketV2(ctx, backendID, bucketName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return admindomain.Bucket{}, admindomain.ErrNotFound
		}
		return admindomain.Bucket{}, err
	}
	return bucketFromV2Row(row), nil
}

// bucketBackendField is the filter field naming a bucket's backend, by name
// (cel.PhysicalBucketSchema).
const bucketBackendField = "backend_id"

func (r *BucketRepoV2) List(ctx context.Context, args admindomain.ListBucketsArgs) ([]admindomain.Bucket, string, error) {
	pageSize := pageSizeOrDefault(args.PageSize)
	var backendFilter *string
	if args.BackendID != "" {
		v := args.BackendID
		backendFilter = &v
	}
	// OwnerTenantID is forwarded to sqlc as a pgtype.UUID. The
	// query treats Valid=false as "no tenant filter" so the existing
	// cross-tenant listing path is unchanged. `001_initial_schema.sql`
	// creates an index on buckets(owner_tenant_id) for the
	// filtered case.
	var ownerFilter pgtype.UUID
	if args.OwnerTenantID != nil {
		ownerFilter = pgUUID(*args.OwnerTenantID)
	}
	var usedByFilter pgtype.UUID
	if args.UsedByTenantID != nil {
		usedByFilter = pgUUID(*args.UsedByTenantID)
	}
	// Pushdown: the SQL-expressible conjuncts of the caller's CEL filter
	// narrow the scan. The handler still evaluates the whole expression over
	// the returned page, so a hint that is absent costs a wider read and
	// never a wrong row.
	// One query per disjunct of the filter, merged in (backend, name) order
	// (fanOut).
	rows, err := fanOut(branchHints(cel.PhysicalBucketSchema, args.Filter), pageSize,
		func(pd cel.Pushdown) ([]sqlc.ListBucketsV2Row, error) {
			nameIn, nameLike := pd.StringHint("bucket_id")
			nameExclude := pd.ExcludeHint("bucket_id")
			displayIn, displayLike := pd.StringHint("display_name")
			displayExclude := pd.ExcludeHint("display_name")
			createdGTE, createdLTE := createdBounds(pd)
			// Only the `like` half: the derived `search` field exists for a
			// search box, which emits `contains`. An `==` over a
			// newline-joined concatenation is not something anyone types, so
			// it falls through to the CEL pass — wider read, same answer.
			_, searchLike := pd.StringHint("search")
			// `backend_id` in the filter is the backend's name; its values and
			// exclusions narrow alongside the typed field, which is one backend.
			backendIn, _ := pd.StringHint(bucketBackendField)
			return r.q.ListBucketsV2(ctx, sqlc.ListBucketsV2Params{
				BackendName:        backendFilter,
				OwnerTenantID:      ownerFilter,
				UsedByTenantID:     usedByFilter,
				NameIn:             nameIn,
				NameLike:           nameLike,
				NameExclude:        nameExclude,
				DisplayNameIn:      displayIn,
				DisplayNameLike:    displayLike,
				DisplayNameExclude: displayExclude,
				SearchLike:         searchLike,
				SearchExclude:      pd.ExcludeHint("search"),
				BackendIn:          backendIn,
				BackendExclude:     pd.ExcludeHint(bucketBackendField),
				VersioningEnabled:  pd.BoolHint("versioning_enabled"),
				ObjectLockEnabled:  pd.BoolHint("object_lock_enabled"),
				ReplicationEnabled: pd.BoolHint("replication_enabled"),
				CreatedAtGte:       createdGTE,
				CreatedAtLte:       createdLTE,
				AfterBackendID:     args.AfterBackend,
				AfterName:          args.AfterName,
				PageSize:           pageSize,
			})
		},
		func(a, b sqlc.ListBucketsV2Row) bool {
			return a.BackendName < b.BackendName || (a.BackendName == b.BackendName && a.Name < b.Name)
		},
		func(row sqlc.ListBucketsV2Row) [2]string { return [2]string{row.BackendName, row.Name} },
	)
	if err != nil {
		return nil, "", err
	}
	out := make([]admindomain.Bucket, 0, len(rows))
	for _, row := range rows {
		out = append(out, bucketFromV2RowList(row))
	}
	var next string
	if len(out) == int(pageSize) && len(out) > 0 {
		last := out[len(out)-1]
		next = admindomain.BucketCursor(last.BackendID, last.BucketName)
	}
	return out, next, nil
}

func (r *BucketRepoV2) ListAccessible(ctx context.Context, tenantID uuid.UUID, pageSize int32, afterBackend, afterName string) ([]admindomain.Bucket, string, error) {
	pageSize = pageSizeOrDefault(pageSize)
	rows, err := r.q.ListAccessibleBuckets(ctx, pgUUID(tenantID), afterBackend, afterName, pageSize)
	if err != nil {
		return nil, "", err
	}
	out := make([]admindomain.Bucket, 0, len(rows))
	for _, row := range rows {
		out = append(out, bucketFromV2RowAccessible(row))
	}
	var next string
	if len(out) == int(pageSize) && len(out) > 0 {
		last := out[len(out)-1]
		next = admindomain.BucketCursor(last.BackendID, last.BucketName)
	}
	return out, next, nil
}

func (r *BucketRepoV2) UpdateBasic(ctx context.Context, b admindomain.Bucket, expectedVersion int64, mask []string) error {
	return r.updateBasicWith(ctx, r.q, b, expectedVersion, mask)
}

// UpdateBasicTx runs UpdateBasic on the caller's tx (ADR-0003).
func (r *BucketRepoV2) UpdateBasicTx(ctx context.Context, tx pgx.Tx, b admindomain.Bucket, expectedVersion int64, mask []string) error {
	return r.updateBasicWith(ctx, r.q.WithTx(tx), b, expectedVersion, mask)
}

func (r *BucketRepoV2) updateBasicWith(ctx context.Context, q *sqlc.Queries, b admindomain.Bucket, expectedVersion int64, mask []string) error {
	has := func(f string) bool { return slices.Contains(mask, f) }
	var displayName *string
	var labels []byte
	var ownerID pgtype.UUID
	if has("display_name") {
		v := b.DisplayName
		displayName = &v
	}
	if has("labels") {
		labels = encodeMap(b.Labels)
	}
	if has("owner_tenant_id") {
		ownerID = pgUUIDOptional(b.OwnerTenantID)
	}
	rows, err := q.UpdateBucketBasic(ctx, b.BackendID, b.BucketName, displayName, labels, ownerID, expectedVersion)
	if err != nil {
		return err
	}
	if rows == 0 {
		return r.missingOrStale(ctx, q, b.BackendID, b.BucketName)
	}
	return nil
}

func (r *BucketRepoV2) SetPolicy(ctx context.Context, backendID, bucketName, policy string, expectedVersion int64) error {
	rows, err := r.q.SetBucketPolicy(ctx, backendID, bucketName, policy, expectedVersion)
	if err != nil {
		return err
	}
	if rows == 0 {
		return r.missingOrStale(ctx, r.q, backendID, bucketName)
	}
	return nil
}

func (r *BucketRepoV2) SetLifecycle(ctx context.Context, backendID, bucketName string, rules []admindomain.LifecycleRule, expectedVersion int64) error {
	b, _ := json.Marshal(rules)
	rows, err := r.q.SetBucketLifecycle(ctx, backendID, bucketName, b, expectedVersion)
	if err != nil {
		return err
	}
	if rows == 0 {
		return r.missingOrStale(ctx, r.q, backendID, bucketName)
	}
	return nil
}

func (r *BucketRepoV2) SetObjectLock(ctx context.Context, backendID, bucketName string, lock admindomain.ObjectLockConfig, expectedVersion int64) error {
	retentionSeconds := int64(lock.DefaultRetention.Seconds())
	rows, err := r.q.SetBucketObjectLock(ctx, backendID, bucketName, lock.Enabled, lockModeToSQL(lock.DefaultMode), retentionSeconds, expectedVersion)
	if err != nil {
		return err
	}
	if rows == 0 {
		return r.missingOrStale(ctx, r.q, backendID, bucketName)
	}
	return nil
}

func (r *BucketRepoV2) SetVersioning(ctx context.Context, backendID, bucketName string, v admindomain.BucketVersioning, expectedVersion int64) error {
	rows, err := r.q.SetBucketVersioning(ctx, backendID, bucketName, v.Enabled, v.KeepDeletesForever, expectedVersion)
	if err != nil {
		return err
	}
	if rows == 0 {
		return r.missingOrStale(ctx, r.q, backendID, bucketName)
	}
	return nil
}

func (r *BucketRepoV2) SetReplication(ctx context.Context, backendID, bucketName string, rep admindomain.BucketReplication, expectedVersion int64) error {
	rows, err := r.q.SetBucketReplication(ctx, backendID, bucketName, rep.Enabled, rep.DestinationBucket, rep.Filter, expectedVersion)
	if err != nil {
		return err
	}
	if rows == 0 {
		return r.missingOrStale(ctx, r.q, backendID, bucketName)
	}
	return nil
}

func (r *BucketRepoV2) SetConstraints(ctx context.Context, backendID, bucketName string, c admindomain.BucketConstraints, expectedVersion int64) error {
	b, _ := json.Marshal(c)
	rows, err := r.q.SetBucketConstraints(ctx, backendID, bucketName, b, expectedVersion)
	if err != nil {
		return err
	}
	if rows == 0 {
		return r.missingOrStale(ctx, r.q, backendID, bucketName)
	}
	return nil
}

func (r *BucketRepoV2) CountBucketReferences(ctx context.Context, backendID, bucketName string, registrationOnly bool) ([]admindomain.BucketReference, error) {
	rows, err := r.q.CountBucketReferences(ctx, backendID, bucketName, migstate.HoldsBuckets(), registrationOnly)
	if err != nil {
		return nil, err
	}
	out := make([]admindomain.BucketReference, 0, len(rows))
	for _, row := range rows {
		out = append(out, admindomain.BucketReference{Relation: row.Relation, Count: row.Count, States: row.States})
	}
	return out, nil
}

func (r *BucketRepoV2) Delete(ctx context.Context, backendID, bucketName string, expectedVersion int64) error {
	// One transaction: the debts deleteWith takes go only with the bucket.
	return r.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return r.deleteWith(ctx, r.q.WithTx(tx), backendID, bucketName, expectedVersion)
	})
}

// DeleteTx runs Delete on the caller's tx (ADR-0003).
func (r *BucketRepoV2) DeleteTx(ctx context.Context, tx pgx.Tx, backendID, bucketName string, expectedVersion int64) error {
	return r.deleteWith(ctx, r.q.WithTx(tx), backendID, bucketName, expectedVersion)
}

// deleteWith deletes the bucket's row on q's transaction, with the debts for
// the keys deleted objects' upload URLs could still write in it
// (DropBucketUploadURLDebts): they hold no delete of the bucket. The debts for
// older versions' bytes stay and refuse it by their foreign key, unless the
// bucket is being deleted (migration 169). The caller's
// transaction ends with the delete, so a refused one keeps them.
func (r *BucketRepoV2) deleteWith(ctx context.Context, q *sqlc.Queries, backendID, bucketName string, expectedVersion int64) error {
	dropped, err := q.DropBucketUploadURLDebts(ctx, backendID, bucketName)
	if errors.Is(err, pgx.ErrNoRows) {
		// No such bucket: the delete below says so.
		dropped, err = 0, nil
	}
	if err != nil {
		return fmt.Errorf("drop the bucket's upload URL debts: %w", err)
	}
	rows, err := q.DeleteBucketV2(ctx, backendID, bucketName, expectedVersion)
	if err != nil {
		// The handler counts the RESTRICT relations before it gets here, so
		// reaching this is either a race or a relation the count does not
		// know about. Either way the caller must not be handed
		// `violates foreign key constraint … (SQLSTATE 23503)` as an
		// Internal error, which is exactly what used to happen — the create
		// path above has mapped these since it was written, the delete path
		// never did.
		//
		// pgerr folds 23503 and 23001 into one Kind: Postgres picks between
		// them on how the constraint was declared, and matching only the
		// first is how the tenant path once leaked raw SQL text.
		if pgerr.Is(err, pgerr.ForeignKeyViolation) && pgerr.Table(err) == admindomain.RelationTenantStorageMigration {
			// The guard of a storage migration the worker still drives
			// (migration 137) names the migration's state in its detail: the
			// same refusal as the handler's reference count.
			return pgerr.Withhold(&admindomain.StorageMigrationHoldError{
				Bucket: bucketName, States: []string{pgerr.Detail(err)},
			}, err)
		}
		if pgerr.Is(err, pgerr.ForeignKeyViolation) {
			return restrictRefusal(fmt.Errorf("%w: bucket %q", admindomain.ErrConflict, bucketName), err)
		}
		return err
	}
	if rows == 0 {
		return r.missingOrStale(ctx, q, backendID, bucketName)
	}
	if dropped > 0 {
		logger.FromContext(ctx).Info("the bucket's delete takes the keys deleted objects' upload URLs may still write; what they write is the operator's",
			zap.String("backend", backendID), zap.String("bucket", bucketName), zap.Int64("debts", dropped))
	}
	return nil
}

// ─── Row → domain helpers ──────────────────────────────────────────────────

func bucketFromV2Row(row sqlc.GetBucketV2Row) admindomain.Bucket {
	return withGrantees(row.GrantedTenantIds, decodeBucketRow(
		row.BackendName, row.Name, row.DisplayName, row.Region, row.Labels,
		row.OwnerTenantID, row.CedarPolicy, row.Constraints, row.LifecycleRules,
		row.ObjectLockEnabled, lockModeFromSQL(row.ObjectLockDefaultMode), row.ObjectLockDefaultRetentionSeconds,
		row.VersioningEnabled, row.VersioningKeepDeletesForever,
		row.ReplicationEnabled, row.ReplicationDestination, row.ReplicationFilter,
		row.ProvisionState, row.PublicRead, row.PublicBaseUrl, row.CreatedOnBackend,
		row.ResourceVersion, row.CreatedAt, row.UpdatedAt,
	))
}

func bucketFromV2RowList(row sqlc.ListBucketsV2Row) admindomain.Bucket {
	return withGrantees(row.GrantedTenantIds, decodeBucketRow(
		row.BackendName, row.Name, row.DisplayName, row.Region, row.Labels,
		row.OwnerTenantID, row.CedarPolicy, row.Constraints, row.LifecycleRules,
		row.ObjectLockEnabled, lockModeFromSQL(row.ObjectLockDefaultMode), row.ObjectLockDefaultRetentionSeconds,
		row.VersioningEnabled, row.VersioningKeepDeletesForever,
		row.ReplicationEnabled, row.ReplicationDestination, row.ReplicationFilter,
		row.ProvisionState, row.PublicRead, row.PublicBaseUrl, row.CreatedOnBackend,
		row.ResourceVersion, row.CreatedAt, row.UpdatedAt,
	))
}

func bucketFromV2RowAccessible(row sqlc.ListAccessibleBucketsRow) admindomain.Bucket {
	return withGrantees(row.GrantedTenantIds, decodeBucketRow(
		row.BackendName, row.Name, row.DisplayName, row.Region, row.Labels,
		row.OwnerTenantID, row.CedarPolicy, row.Constraints, row.LifecycleRules,
		row.ObjectLockEnabled, lockModeFromSQL(row.ObjectLockDefaultMode), row.ObjectLockDefaultRetentionSeconds,
		row.VersioningEnabled, row.VersioningKeepDeletesForever,
		row.ReplicationEnabled, row.ReplicationDestination, row.ReplicationFilter,
		row.ProvisionState, row.PublicRead, row.PublicBaseUrl, row.CreatedOnBackend,
		row.ResourceVersion, row.CreatedAt, row.UpdatedAt,
	))
}

// withGrantees sets the tenants a bucket is granted to on b.
func withGrantees(ids []pgtype.UUID, b admindomain.Bucket) admindomain.Bucket {
	b.GrantedTenantIDs = make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		b.GrantedTenantIDs = append(b.GrantedTenantIDs, uuidFrom(id))
	}
	return b
}

func decodeBucketRow(
	backendID, bucketName string,
	displayName, region string,
	labels []byte,
	ownerTenantID pgtype.UUID,
	cedarPolicy string,
	constraints []byte,
	lifecycleRules []byte,
	lockEnabled bool, lockMode string, lockRetentionSeconds int64,
	versioningEnabled, keepDeletesForever bool,
	replicationEnabled bool, replicationDest, replicationFilter string,
	provisionState string,
	publicRead bool, publicBaseURL string, createdOnBackend bool,
	resourceVersion int64,
	createdAt, updatedAt pgtype.Timestamptz,
) admindomain.Bucket {
	var c admindomain.BucketConstraints
	_ = json.Unmarshal(constraints, &c)
	var rules []admindomain.LifecycleRule
	_ = json.Unmarshal(lifecycleRules, &rules)
	return admindomain.Bucket{
		BackendID:      backendID,
		BucketName:     bucketName,
		DisplayName:    displayName,
		Region:         region,
		Labels:         decodeMap(labels),
		OwnerTenantID:  uuidFrom(ownerTenantID),
		CedarPolicy:    cedarPolicy,
		Constraints:    c,
		LifecycleRules: rules,
		ObjectLock: admindomain.ObjectLockConfig{
			Enabled:          lockEnabled,
			DefaultMode:      lockMode,
			DefaultRetention: time.Duration(lockRetentionSeconds) * time.Second,
		},
		Versioning: admindomain.BucketVersioning{
			Enabled:            versioningEnabled,
			KeepDeletesForever: keepDeletesForever,
		},
		Replication: admindomain.BucketReplication{
			Enabled:           replicationEnabled,
			DestinationBucket: replicationDest,
			Filter:            replicationFilter,
		},
		ProvisionState:   provisionState,
		PublicRead:       publicRead,
		PublicBaseURL:    publicBaseURL,
		CreatedOnBackend: createdOnBackend,
		ResourceVersion:  resourceVersion,
		CreatedAt:        timeFrom(createdAt),
		UpdatedAt:        timeFrom(updatedAt),
	}
}

// pgUUIDOptional wraps an optional uuid.UUID into pgtype.UUID, with NULL for Nil.
func pgUUIDOptional(u uuid.UUID) pgtype.UUID {
	if u == uuid.Nil() {
		return pgtype.UUID{Valid: false}
	}
	return pgtype.UUID{Bytes: u, Valid: true}
}

// silence unused imports across go versions
var _ = fmt.Errorf

// object_lock_mode is a Postgres enum now (ADR-0017), and "no default mode" is
// NULL rather than the empty string the domain uses.
func lockModeToSQL(m string) *sqlc.ObjectLockMode {
	if m == "" {
		return nil
	}
	v := sqlc.ObjectLockMode(m)
	return &v
}

func lockModeFromSQL(m *sqlc.ObjectLockMode) string {
	if m == nil {
		return ""
	}
	return string(*m)
}
