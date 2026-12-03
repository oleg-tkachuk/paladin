package adapters

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/features"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/pgerr"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

type BackendRepoV2 struct {
	q    *sqlc.Queries
	pool *pgxpool.Pool // ADR-0003 tx seam (RunInTx + *Tx mutations)
}

func NewBackendRepoV2(q *sqlc.Queries, pool *pgxpool.Pool) *BackendRepoV2 {
	return &BackendRepoV2{q: q, pool: pool}
}

var _ admindomain.BackendRepository = (*BackendRepoV2)(nil)

// RunInTx runs fn inside one transaction on the repo's pool — the ADR-0003
// seam so a mutation and its event record commit (or roll back) atomically.
func (r *BackendRepoV2) RunInTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RotateCredentialsTx runs the grace-window dual-write on the caller's tx (see
// RotateCredentials). graceSeconds=0 clears the previous-credential window.
func (r *BackendRepoV2) RotateCredentialsTx(ctx context.Context, tx pgx.Tx, backendID, secretRef string, graceSeconds int64) error {
	ref := secretRef
	rows, err := r.q.WithTx(tx).RotateStorageBackendCredentials(ctx, backendID, ref, graceSeconds)
	if err != nil {
		return fmt.Errorf("rotate credentials: %w", err)
	}
	if rows == 0 {
		return admindomain.ErrNotFound
	}
	return nil
}

// GetTx reads a backend on the caller's tx — used to read the post-rotation
// row back for the event payload inside the same transaction.
func (r *BackendRepoV2) GetTx(ctx context.Context, tx pgx.Tx, backendID string) (admindomain.StorageBackend, error) {
	row, err := r.q.WithTx(tx).GetStorageBackendV2(ctx, backendID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return admindomain.StorageBackend{}, admindomain.ErrNotFound
		}
		return admindomain.StorageBackend{}, fmt.Errorf("get backend: %w", err)
	}
	return backendFromGetRow(row), nil
}

// attachFeatures fills each backend's recorded feature probe results with one
// query for the whole page.
func (r *BackendRepoV2) attachFeatures(ctx context.Context, backends []admindomain.StorageBackend) error {
	if len(backends) == 0 {
		return nil
	}
	names := make([]string, len(backends))
	for i, b := range backends {
		names[i] = b.BackendID
	}
	rows, err := r.q.ListStorageBackendFeatures(ctx, names)
	if err != nil {
		return fmt.Errorf("list backend features: %w", err)
	}
	byBackend := make(map[string][]features.Result, len(backends))
	for _, row := range rows {
		byBackend[row.BackendName] = append(byBackend[row.BackendName], features.Result{
			Feature:   features.Feature(row.Feature),
			Support:   features.Support(row.Support),
			Message:   row.Message,
			CheckedAt: timeFrom(row.CheckedAt),
		})
	}
	for i := range backends {
		backends[i].Features = byBackend[backends[i].BackendID]
	}
	return nil
}

// SetFeatures replaces a backend's recorded feature probe results in one
// transaction, so a reader sees one probe's results or the previous one's,
// never a mix (ADR-0026).
func (r *BackendRepoV2) SetFeatures(ctx context.Context, backendID string, results []features.Result) error {
	return r.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if err := q.DeleteStorageBackendFeatures(ctx, backendID); err != nil {
			return fmt.Errorf("clear backend features: %w", err)
		}
		for _, res := range results {
			if err := q.InsertStorageBackendFeature(ctx, string(res.Feature), string(res.Support),
				res.Message, pgTS(res.CheckedAt), backendID); err != nil {
				return fmt.Errorf("record backend feature %s: %w", res.Feature, err)
			}
		}
		return nil
	})
}

// Create inserts a new backend. A name already in use is a duplicate, not an
// invitation to overwrite: this used to route through Upsert, which made the
// Create RPC a blind overwrite of every field — including blanking the ones the
// caller omitted — while UpdateBackend right next to it demands a
// resource_version and says in the proto that it offers no bypass.
func (r *BackendRepoV2) Create(ctx context.Context, b admindomain.StorageBackend) error {
	if err := r.q.CreateStorageBackendV2(ctx,
		b.BackendID,
		b.Kind,
		b.Endpoint,
		b.Region,
		b.Events.Enabled,
		b.Events.Target,
		b.DisplayName,
		b.PublicEndpoint,
		b.ForcePathStyle,
		b.CredentialsSecretRef,
		b.SSE.Type,
		b.SSE.KeyID,
		b.Events.QueueURL,
		b.Events.PollInterval.Milliseconds(),
		b.CedarPolicy,
		b.Provider,
	); err != nil {
		if pgerr.Is(err, pgerr.UniqueViolation) {
			return fmt.Errorf("%w: storage backend %q already exists",
				admindomain.ErrAlreadyExists, b.BackendID)
		}
		return err
	}
	return nil
}

func (r *BackendRepoV2) Upsert(ctx context.Context, b admindomain.StorageBackend) error {
	return r.q.UpsertStorageBackendV2(ctx,
		b.BackendID,
		b.Kind,
		b.Endpoint,
		b.Region,
		b.Events.Enabled,
		b.Events.Target,
		b.DisplayName,
		b.PublicEndpoint,
		b.ForcePathStyle,
		b.CredentialsSecretRef,
		b.SSE.Type,
		b.SSE.KeyID,
		b.Events.QueueURL,
		b.Events.PollInterval.Milliseconds(),
		b.CedarPolicy,
		b.Provider,
	)
}

func (r *BackendRepoV2) Get(ctx context.Context, backendID string) (admindomain.StorageBackend, error) {
	row, err := r.q.GetStorageBackendV2(ctx, backendID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return admindomain.StorageBackend{}, admindomain.ErrNotFound
		}
		return admindomain.StorageBackend{}, fmt.Errorf("get backend: %w", err)
	}
	out := []admindomain.StorageBackend{backendFromGetRow(row)}
	if err := r.attachFeatures(ctx, out); err != nil {
		return admindomain.StorageBackend{}, err
	}
	return out[0], nil
}

// backendFromGetRow maps a GetStorageBackendV2 row to the domain type. Shared
// by Get and GetTx so the two never drift.
func backendFromGetRow(row sqlc.GetStorageBackendV2Row) admindomain.StorageBackend {
	return admindomain.StorageBackend{
		BackendID:            row.Name,
		DisplayName:          row.DisplayName,
		Kind:                 row.Kind,
		Provider:             row.Provider,
		Endpoint:             row.Endpoint,
		PublicEndpoint:       row.PublicEndpoint,
		Region:               row.Region,
		ForcePathStyle:       row.ForcePathStyle,
		CredentialsSecretRef: row.CredentialsSecretRef,
		SSE: admindomain.ServerSideEncryption{
			Type:  row.SseType,
			KeyID: row.SseKeyID,
		},
		Events: admindomain.EventSourceConfig{
			Enabled:      row.EventsEnabled,
			Target:       row.EventsTarget,
			QueueURL:     row.EventsQueueUrl,
			PollInterval: time.Duration(row.EventsPollIntervalMs) * time.Millisecond,
		},
		CedarPolicy:                   row.CedarPolicy,
		Enabled:                       row.Enabled,
		ReadOnly:                      row.ReadOnly,
		Maintenance:                   row.Maintenance,
		HealthStatus:                  string(row.HealthStatus),
		HealthMessage:                 row.HealthMessage,
		HealthCheckedAt:               timeFrom(row.HealthCheckedAt),
		PreviousCredentialsSecretRef:  row.PreviousCredentialsSecretRef,
		PreviousCredentialsValidUntil: timeFrom(row.PreviousCredentialsValidUntil),
		ResourceVersion:               row.ResourceVersion,
		CreatedAt:                     timeFrom(row.CreatedAt),
		UpdatedAt:                     timeFrom(row.UpdatedAt),
	}
}

// backendFromListRow is backendFromGetRow over the list query's row type. The
// two queries select the same columns into two sqlc structs, so the mapping
// is duplicated rather than shared; TestBackendRowMappersAgree holds them to
// the same output.
//
// This used to be a struct literal inlined in List, and it had drifted:
// maintenance, health_status, health_message and health_checked_at were
// selected by the query and dropped by the mapper, so every backend in a
// listing reported itself as not in maintenance with no health ever recorded,
// while a Get on the same backend reported the truth. An operator scanning
// the console for the backend they had just drained saw nothing marked.
func backendFromListRow(row sqlc.ListStorageBackendsRow) admindomain.StorageBackend {
	return admindomain.StorageBackend{
		BackendID:            row.Name,
		DisplayName:          row.DisplayName,
		Kind:                 row.Kind,
		Provider:             row.Provider,
		Endpoint:             row.Endpoint,
		PublicEndpoint:       row.PublicEndpoint,
		Region:               row.Region,
		ForcePathStyle:       row.ForcePathStyle,
		CredentialsSecretRef: row.CredentialsSecretRef,
		SSE: admindomain.ServerSideEncryption{
			Type:  row.SseType,
			KeyID: row.SseKeyID,
		},
		Events: admindomain.EventSourceConfig{
			Enabled:      row.EventsEnabled,
			Target:       row.EventsTarget,
			QueueURL:     row.EventsQueueUrl,
			PollInterval: time.Duration(row.EventsPollIntervalMs) * time.Millisecond,
		},
		CedarPolicy:                   row.CedarPolicy,
		Enabled:                       row.Enabled,
		ReadOnly:                      row.ReadOnly,
		Maintenance:                   row.Maintenance,
		HealthStatus:                  string(row.HealthStatus),
		HealthMessage:                 row.HealthMessage,
		HealthCheckedAt:               timeFrom(row.HealthCheckedAt),
		PreviousCredentialsSecretRef:  row.PreviousCredentialsSecretRef,
		PreviousCredentialsValidUntil: timeFrom(row.PreviousCredentialsValidUntil),
		ResourceVersion:               row.ResourceVersion,
		CreatedAt:                     timeFrom(row.CreatedAt),
		UpdatedAt:                     timeFrom(row.UpdatedAt),
	}
}

func (r *BackendRepoV2) List(ctx context.Context, pageSize int32, afterID, filter string) ([]admindomain.StorageBackend, string, error) {
	pageSize = pageSizeOrDefault(pageSize)
	// Empty string ⇒ NULL cursor ⇒ "from the beginning". The SQL
	// guards `id > $1 OR $1 IS NULL` (canonical IS-NULL-OR pattern;
	// matches the rule applied to every cursor query in this
	// package). Passing `&""` would compare against an empty string
	// and silently exclude rows whose id sorts at or before empty,
	// so the sentinel is `nil`, not an empty pointer.
	var afterPtr *string
	if afterID != "" {
		afterPtr = &afterID
	}
	// The filter's SQL-expressible conjuncts narrow the scan, one query per
	// disjunct merged in name order (fanOut); the handler's CEL pass over the
	// returned page stays authoritative.
	rows, err := fanOut(branchHints(cel.StorageBackendSchema, filter), pageSize,
		func(pd cel.Pushdown) ([]sqlc.ListStorageBackendsRow, error) {
			nameIn, nameLike := pd.StringHint("backend_id")
			nameExclude := pd.ExcludeHint("backend_id")
			displayIn, displayLike := pd.StringHint("display_name")
			displayExclude := pd.ExcludeHint("display_name")
			providerIn, _ := pd.StringHint("provider")
			providerExclude := pd.ExcludeHint("provider")
			regionIn, _ := pd.StringHint("region")
			regionExclude := pd.ExcludeHint("region")
			createdGTE, createdLTE := createdBounds(pd)
			// Only the `like` half — the derived field exists for a search
			// box, which emits `contains`. See admin_bucket.go.
			_, searchLike := pd.StringHint("search")
			searchExclude := pd.ExcludeHint("search")
			return r.q.ListStorageBackends(ctx, afterPtr,
				nameIn, nameLike, nameExclude, displayIn, displayLike, displayExclude, searchLike, searchExclude,
				providerIn, providerExclude, regionIn, regionExclude,
				pd.BoolHint("enabled"), pd.BoolHint("read_only"), pd.BoolHint("maintenance"),
				createdGTE, createdLTE,
				pageSize)
		},
		func(a, b sqlc.ListStorageBackendsRow) bool { return a.Name < b.Name },
		func(row sqlc.ListStorageBackendsRow) string { return row.Name },
	)
	if err != nil {
		return nil, "", err
	}
	out := make([]admindomain.StorageBackend, 0, len(rows))
	for _, row := range rows {
		out = append(out, backendFromListRow(row))
	}
	if err := r.attachFeatures(ctx, out); err != nil {
		return nil, "", err
	}
	var next string
	if len(out) == int(pageSize) && len(out) > 0 {
		next = out[len(out)-1].BackendID
	}
	return out, next, nil
}

func (r *BackendRepoV2) Update(ctx context.Context, b admindomain.StorageBackend, expectedVersion int64, mask []string) error {
	has := func(field string) bool { return slices.Contains(mask, field) }
	sse := has(admindomain.StorageBackendPathSSE)
	events := has(admindomain.StorageBackendPathEvents)
	rows, err := r.q.UpdateStorageBackend(ctx,
		masked(has(admindomain.StorageBackendPathDisplayName), b.DisplayName),
		masked(has(admindomain.StorageBackendPathEndpoint), b.Endpoint),
		masked(has(admindomain.StorageBackendPathPublicEndpoint), b.PublicEndpoint),
		masked(has(admindomain.StorageBackendPathRegion), b.Region),
		masked(has(admindomain.StorageBackendPathForcePathStyle), b.ForcePathStyle),
		masked(has(admindomain.StorageBackendPathCredentialsSecretRef), b.CredentialsSecretRef),
		masked(sse, b.SSE.Type),
		masked(sse, b.SSE.KeyID),
		masked(events, b.Events.Enabled),
		masked(events, b.Events.Target),
		masked(events, b.Events.QueueURL),
		masked(events, b.Events.PollInterval.Milliseconds()),
		masked(has(admindomain.StorageBackendPathCedarPolicy), b.CedarPolicy),
		b.BackendID, expectedVersion,
	)
	if err != nil {
		return fmt.Errorf("update backend: %w", err)
	}
	return r.guarded(ctx, b.BackendID, rows)
}

// masked is v when the update mask names its field, and nil — which the
// UPDATE's COALESCE reads as "keep the column" — when it does not.
func masked[T any](inMask bool, v T) *T {
	if !inMask {
		return nil
	}
	return &v
}

// guarded says why a guarded backend write touched no row: the backend is not
// registered (ErrNotFound), or it is there at another resource_version
// (ErrVersionMismatch). Update and Delete used to answer a version mismatch
// for both, which tells a caller to re-read and retry what can never succeed.
// A failed probe is returned as itself, not guessed at.
func (r *BackendRepoV2) guarded(ctx context.Context, backendID string, rows int64) error {
	if rows > 0 {
		return nil
	}
	if _, err := r.Get(ctx, backendID); err != nil {
		return err
	}
	return admindomain.ErrVersionMismatch
}

// SetEnabled flips the backend's enable/disable state under OCC. Returns
// ErrNotFound when the id is absent and ErrVersionMismatch when the
// resource_version no longer matches (0 rows affected).
func (r *BackendRepoV2) SetEnabled(ctx context.Context, backendID string, enabled bool, expectedVersion int64) error {
	rows, err := r.q.SetStorageBackendEnabled(ctx, enabled, backendID, expectedVersion)
	if err != nil {
		return fmt.Errorf("set backend enabled: %w", err)
	}
	return r.guarded(ctx, backendID, rows)
}

// SetReadOnly flips the backend's drain (read-only) state under OCC
// (the schema baseline (001_initial_schema.sql)). Same NotFound / VersionMismatch disambiguation as
// SetEnabled.
func (r *BackendRepoV2) SetReadOnly(ctx context.Context, backendID string, readOnly bool, expectedVersion int64) error {
	rows, err := r.q.SetStorageBackendReadOnly(ctx, readOnly, backendID, expectedVersion)
	if err != nil {
		return fmt.Errorf("set backend read_only: %w", err)
	}
	return r.guarded(ctx, backendID, rows)
}

// SetMaintenance flips the operator-set maintenance flag under OCC
// (the schema baseline (001_initial_schema.sql)). Same NotFound / VersionMismatch disambiguation as
// SetEnabled / SetReadOnly.
func (r *BackendRepoV2) SetMaintenance(ctx context.Context, backendID string, maintenance bool, expectedVersion int64) error {
	rows, err := r.q.SetStorageBackendMaintenance(ctx, maintenance, backendID, expectedVersion)
	if err != nil {
		return fmt.Errorf("set backend maintenance: %w", err)
	}
	return r.guarded(ctx, backendID, rows)
}

// SetHealth upserts the derived health state (the schema baseline (001_initial_schema.sql)). No OCC and no
// resource_version churn — it writes the separate storage_backend_health
// table. The FK is ON DELETE CASCADE, so a probe racing a backend delete
// simply no-ops (or the row is cleaned up); a missing backend surfaces as an
// FK violation, which the caller (TestBackend, best-effort) swallows.
func (r *BackendRepoV2) SetHealth(ctx context.Context, backendName, status, message string, checkedAt time.Time) error {
	if err := r.q.UpsertStorageBackendHealth(ctx,
		sqlc.BackendHealthStatus(status), &message, pgTS(checkedAt), backendName); err != nil {
		return fmt.Errorf("set backend health: %w", err)
	}
	return nil
}

func (r *BackendRepoV2) RotateCredentials(ctx context.Context, backendID, secretRef string, graceSeconds int64) error {
	rows, err := r.q.RotateStorageBackendCredentials(ctx, backendID, secretRef, graceSeconds)
	if err != nil {
		return err
	}
	if rows == 0 {
		return admindomain.ErrNotFound
	}
	return nil
}

// Delete removes the backend registration.
//
// The bucket count is not a bypassable pre-check: buckets.backend_id is
// ON DELETE RESTRICT, so the database refuses a backend that still has any.
// The count runs first purely to say how many, and which backend, in a
// sentence an operator can act on — the foreign key's own answer arrives as a
// SQLSTATE. There used to be a `force` flag documented as overriding this; it
// could not, and only turned the clear refusal into an opaque one.
func (r *BackendRepoV2) Delete(ctx context.Context, backendID string, expectedVersion int64) error {
	count, err := r.q.CountBucketsForBackend(ctx, backendID)
	if err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("%w: %d buckets still reference backend %q; delete them first", admindomain.ErrConflict, count, backendID)
	}
	rows, err := r.q.DeleteStorageBackend(ctx, backendID, expectedVersion)
	if err != nil {
		// buckets.backend_id is ON DELETE RESTRICT, so the database refuses
		// this whatever `force` says — force only skips the friendly count
		// above. Unmapped, that refusal reached the operator as a raw
		// SQLSTATE under CodeInternal: a 500 for the system working exactly
		// as designed. Same defect the tenant path had, same fix.
		if pgerr.Is(err, pgerr.ForeignKeyViolation) {
			return fmt.Errorf("%w: buckets still reference backend %q; delete them first (force does not override the foreign key)",
				admindomain.ErrConflict, backendID)
		}
		return err
	}
	return r.guarded(ctx, backendID, rows)
}
