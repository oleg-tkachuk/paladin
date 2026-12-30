// Package platformstats computes the cross-tenant census behind the
// console's /stats page.
//
// It is split in two because the underlying tables have two different
// visibility rules (the schema baseline (001_initial_schema.sql)):
//
//   - ControlPlane covers `tenants`, `storage_backends`, `buckets`,
//     `collections` and `users`. The first three are not RLS'd; the last
//     two are, and the admin pod reads them on its own request pool under
//     auth.WithCrossTenantRead (`paladin.cross_tenant`, 002_roles_and_rls.sql).
//
//   - ObjectCensus covers `objects`, which IS RLS'd per tenant. A query
//     on the admin pod's `paladin_app` pool sees only the caller's tenant (or
//     zero rows with no GUC set), so this half runs on the worker pod's
//     BYPASSRLS pool and reaches the console over the worker's ops
//     listener — the same shape as the dispatcher's delivery stats.
//
// Every query here is a single aggregate scan with no user input, so the
// callers need no per-row authorization: the admin RPC's platform-admin
// gate is the whole access-control story.
package platformstats

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oleg-tkachuk/limes"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	capabilitypg "github.com/oleg-tkachuk/paladin/backend/internal/capability/postgres"
)

// ─── Control-plane census (admin pod, RLS-exempt tables) ────────────────────

// ControlPlane is the un-RLS'd half of the census: resource inventory that
// any platform admin may see in full.
type ControlPlane struct {
	Tenants     TenantCensus     `json:"tenants"`
	Backends    BackendCensus    `json:"backends"`
	Buckets     BucketCensus     `json:"buckets"`
	Collections CollectionCensus `json:"collections"`
	Users       UserCensus       `json:"users"`
}

type TenantCensus struct {
	Total   int64 `json:"total"`
	Active  int64 `json:"active"`
	Trashed int64 `json:"trashed"`
	// Layout split counts ACTIVE tenants only — a trashed tenant's layout
	// is not an operational fact about the fleet.
	SharedLayout    int64 `json:"shared_layout"`
	DedicatedLayout int64 `json:"dedicated_layout"`
	// Active tenants with no tenant_default_bindings row: they cannot
	// accept a bare (unqualified) Collection bind.
	WithoutDefaultBinding int64 `json:"without_default_binding"`
}

type BackendCensus struct {
	Total       int64            `json:"total"`
	Enabled     int64            `json:"enabled"`
	Disabled    int64            `json:"disabled"`
	ReadOnly    int64            `json:"read_only"`
	Maintenance int64            `json:"maintenance"`
	ByKind      map[string]int64 `json:"by_kind"`
}

type BucketCensus struct {
	Total            int64            `json:"total"`
	ByProvisionState map[string]int64 `json:"by_provision_state"`
	ByBackend        map[string]int64 `json:"by_backend"`
	// TenantOwned: buckets only their owner binds to; Shared: buckets their
	// owner granted to at least one other tenant (ADR-0032).
	TenantOwned       int64 `json:"tenant_owned"`
	Shared            int64 `json:"shared"`
	VersioningEnabled int64 `json:"versioning_enabled"`
	ObjectLockEnabled int64 `json:"object_lock_enabled"`
	ReplicationOn     int64 `json:"replication_enabled"`
}

type CollectionCensus struct {
	Total     int64            `json:"total"`
	ByBackend map[string]int64 `json:"by_backend"`
	// Unbound = bucket_id IS NULL: registered but never bound to a
	// physical bucket, so uploads through it have nowhere to land.
	Unbound int64 `json:"unbound"`
}

type UserCensus struct {
	Total    int64 `json:"total"`
	Disabled int64 `json:"disabled"`
}

// CollectControlPlane runs the five inventory aggregates. Each is a single
// sequential scan over a small operator-managed table (tens to low
// thousands of rows), so this is cheap enough for a dashboard poll.
func CollectControlPlane(ctx context.Context, pool *pgxpool.Pool) (*ControlPlane, error) {
	out := &ControlPlane{
		Backends:    BackendCensus{ByKind: map[string]int64{}},
		Buckets:     BucketCensus{ByProvisionState: map[string]int64{}, ByBackend: map[string]int64{}},
		Collections: CollectionCensus{ByBackend: map[string]int64{}},
	}

	if err := pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE deleted_at IS NULL),
		       count(*) FILTER (WHERE deleted_at IS NOT NULL),
		       count(*) FILTER (WHERE deleted_at IS NULL AND storage_layout <> 'dedicated'),
		       count(*) FILTER (WHERE deleted_at IS NULL AND storage_layout  = 'dedicated'),
		       count(*) FILTER (WHERE deleted_at IS NULL AND NOT EXISTS (
		           SELECT 1 FROM tenant_default_bindings b WHERE b.tenant_id = t.id))
		FROM tenants t`,
	).Scan(&out.Tenants.Total, &out.Tenants.Active, &out.Tenants.Trashed,
		&out.Tenants.SharedLayout, &out.Tenants.DedicatedLayout,
		&out.Tenants.WithoutDefaultBinding); err != nil {
		return nil, fmt.Errorf("census: tenants: %w", err)
	}

	if err := pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE enabled),
		       count(*) FILTER (WHERE NOT enabled),
		       count(*) FILTER (WHERE read_only),
		       count(*) FILTER (WHERE maintenance)
		FROM storage_backends`,
	).Scan(&out.Backends.Total, &out.Backends.Enabled, &out.Backends.Disabled,
		&out.Backends.ReadOnly, &out.Backends.Maintenance); err != nil {
		return nil, fmt.Errorf("census: backends: %w", err)
	}
	if err := scanCounts(ctx, pool,
		`SELECT kind, count(*) FROM storage_backends GROUP BY kind`,
		out.Backends.ByKind); err != nil {
		return nil, fmt.Errorf("census: backends by kind: %w", err)
	}

	if err := pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE NOT EXISTS (SELECT 1 FROM bucket_grants g WHERE g.bucket_id = b.id)),
		       count(*) FILTER (WHERE EXISTS (SELECT 1 FROM bucket_grants g WHERE g.bucket_id = b.id)),
		       count(*) FILTER (WHERE versioning_enabled),
		       count(*) FILTER (WHERE object_lock_enabled),
		       count(*) FILTER (WHERE replication_enabled)
		FROM buckets b`,
	).Scan(&out.Buckets.Total, &out.Buckets.TenantOwned, &out.Buckets.Shared,
		&out.Buckets.VersioningEnabled, &out.Buckets.ObjectLockEnabled,
		&out.Buckets.ReplicationOn); err != nil {
		return nil, fmt.Errorf("census: buckets: %w", err)
	}
	if err := scanCounts(ctx, pool,
		`SELECT provision_state, count(*) FROM buckets GROUP BY provision_state`,
		out.Buckets.ByProvisionState); err != nil {
		return nil, fmt.Errorf("census: buckets by provision state: %w", err)
	}
	if err := scanCounts(ctx, pool,
		`SELECT sb.name, count(*) FROM buckets b JOIN storage_backends sb ON sb.id = b.backend_id GROUP BY sb.name`,
		out.Buckets.ByBackend); err != nil {
		return nil, fmt.Errorf("census: buckets by backend: %w", err)
	}

	if err := pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE bucket_id IS NULL) FROM collections`,
	).Scan(&out.Collections.Total, &out.Collections.Unbound); err != nil {
		return nil, fmt.Errorf("census: collections: %w", err)
	}
	if err := scanCounts(ctx, pool,
		`SELECT sb.name, count(*) FROM collections c
		   JOIN buckets b ON b.id = c.bucket_id
		   JOIN storage_backends sb ON sb.id = b.backend_id GROUP BY sb.name`,
		out.Collections.ByBackend); err != nil {
		return nil, fmt.Errorf("census: collections by backend: %w", err)
	}

	if err := pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE disabled) FROM users`,
	).Scan(&out.Users.Total, &out.Users.Disabled); err != nil {
		return nil, fmt.Errorf("census: users: %w", err)
	}

	return out, nil
}

// scanCounts fills `into` from a two-column (label, count) aggregate.
func scanCounts(ctx context.Context, pool *pgxpool.Pool, sql string, into map[string]int64) error {
	rows, err := pool.Query(ctx, sql)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var label string
		var n int64
		if err := rows.Scan(&label, &n); err != nil {
			return err
		}
		into[label] = n
	}
	return rows.Err()
}

// ─── RLS'd census (worker pod, BYPASSRLS) ───────────────────────────────────

// maxTenantRows caps one page of the per-tenant breakdown so a fleet with
// thousands of tenants can't balloon the ops payload (and the console
// table). Tenants sort by total object count descending, so the first page
// holds the busiest; TenantsCut reports how many are past the page.
const maxTenantRows = 200

// TenantPage selects one page of the per-tenant object breakdown.
type TenantPage struct {
	// Size is the page size; zero, negative or above maxTenantRows means
	// maxTenantRows.
	Size int
	// After is ObjectCensus.TenantsNext from the previous page. Empty, or a
	// token that does not decode, starts from the first page: a stale token
	// costs the operator a page, not the whole census.
	After string
}

// nearLimitRatio is the fraction of a quota cap at which a row counts as
// "near limit". 0.9 gives an operator roughly one business day of warning
// at typical ingest rates without crying wolf on a half-full tenant.
const nearLimitRatio float64 = 0.9

// RLSCensus is everything the RLS baseline (002_roles_and_rls.sql) puts behind row-level security:
// objects, quotas, capability records, API tokens and event subscriptions.
// All of it is computed on the worker pod's BYPASSRLS pool and shipped as
// one JSON payload over its ops listener — one round-trip, not five.
//
// The worker knows tenant_id only; slug / display name are joined in by
// the admin pod, which can read `tenants`.
type RLSCensus struct {
	Objects       ObjectCensus       `json:"objects"`
	Quotas        QuotaCensus        `json:"quotas"`
	Capabilities  CapabilityCensus   `json:"capabilities"`
	APITokens     APITokenCensus     `json:"api_tokens"`
	Subscriptions SubscriptionCensus `json:"subscriptions"`
	CollectedAt   string             `json:"collected_at"` // RFC3339 UTC
}

// ObjectCensus is object counts and bytes, per tenant and per state.
type ObjectCensus struct {
	States     []StateStat  `json:"states"`
	TotalCount int64        `json:"total_count"`
	TotalBytes int64        `json:"total_bytes"`
	Tenants    []TenantStat `json:"tenants"`
	TenantsCut int64        `json:"tenants_truncated"`
	// TenantsNext is the cursor for the page after Tenants; empty on the
	// last page.
	TenantsNext string `json:"tenants_next_page_token,omitempty"`
}

// StateStat is one (state, count, bytes) triple. `State` carries the
// object_state enum's wire name ("PENDING", "AVAILABLE", "DELETED")
// verbatim, so a new enum member surfaces without a code change.
type StateStat struct {
	State string `json:"state"`
	Count int64  `json:"count"`
	// Bytes sums size_bytes; the column is NULL until an object commits,
	// so PENDING rows contribute 0.
	Bytes int64 `json:"bytes"`
}

type TenantStat struct {
	TenantID   string      `json:"tenant_id"`
	States     []StateStat `json:"states"`
	TotalCount int64       `json:"total_count"`
	TotalBytes int64       `json:"total_bytes"`
}

// CollectRLS computes every RLS'd aggregate in five sequential queries.
// The caller MUST pass a BYPASSRLS pool — on the RLS-scoped runtime pool
// these return only the session tenant's rows (or nothing at all when no
// paladin.tenant_id GUC is set), which would read as "the fleet is empty".
//
// Sequential rather than concurrent on purpose: this runs on the worker's
// least-privilege pool alongside the background jobs, and a dashboard poll
// has no business claiming five connections at once to save a few
// milliseconds.
func CollectRLS(ctx context.Context, pool *pgxpool.Pool, page TenantPage) (*RLSCensus, error) {
	objects, err := collectObjects(ctx, pool, page)
	if err != nil {
		return nil, err
	}
	out := &RLSCensus{Objects: *objects}
	if err := collectQuotas(ctx, pool, &out.Quotas); err != nil {
		return nil, err
	}
	if err := collectCapabilities(ctx, pool, &out.Capabilities); err != nil {
		return nil, err
	}
	if err := collectAPITokens(ctx, pool, &out.APITokens); err != nil {
		return nil, err
	}
	if err := collectSubscriptions(ctx, pool, &out.Subscriptions); err != nil {
		return nil, err
	}
	return out, nil
}

// collectObjects folds one GROUP BY over (tenant_id, state) into the
// global rollup plus the per-tenant rows.
func collectObjects(ctx context.Context, pool *pgxpool.Pool, page TenantPage) (*ObjectCensus, error) {
	rows, err := pool.Query(ctx, `
		SELECT tenant_id::text, state::text,
		       count(*), COALESCE(sum(size_bytes), 0)
		FROM objects
		GROUP BY tenant_id, state`)
	if err != nil {
		return nil, fmt.Errorf("object census: %w", err)
	}
	defer rows.Close()

	byTenant := map[string]*TenantStat{}
	global := map[string]*StateStat{}
	out := &ObjectCensus{States: []StateStat{}, Tenants: []TenantStat{}}

	for rows.Next() {
		var tenantID, state string
		var count, bytes int64
		if err := rows.Scan(&tenantID, &state, &count, &bytes); err != nil {
			return nil, fmt.Errorf("object census: scan: %w", err)
		}
		t, ok := byTenant[tenantID]
		if !ok {
			t = &TenantStat{TenantID: tenantID}
			byTenant[tenantID] = t
		}
		t.States = append(t.States, StateStat{State: state, Count: count, Bytes: bytes})
		t.TotalCount += count
		t.TotalBytes += bytes

		g, ok := global[state]
		if !ok {
			g = &StateStat{State: state}
			global[state] = g
		}
		g.Count += count
		g.Bytes += bytes

		out.TotalCount += count
		out.TotalBytes += bytes
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("object census: rows: %w", err)
	}

	for _, s := range global {
		out.States = append(out.States, *s)
	}
	sortStates(out.States)

	tenants := make([]TenantStat, 0, len(byTenant))
	for _, t := range byTenant {
		sortStates(t.States)
		tenants = append(tenants, *t)
	}
	sortTenants(tenants)
	out.Tenants, out.TenantsNext, out.TenantsCut = pageTenants(tenants, page)
	return out, nil
}

// ─── Quotas ─────────────────────────────────────────────────────────────────

// QuotaCensus counts quota rows and how close they are to their caps.
//
// A caveat the console repeats to the operator: `usage_*` here is a
// periodically-reconciled snapshot, not a live measurement. The upload
// path increments the columns best-effort (object/multipart handlers'
// touchQuota swallows write errors so a blip cannot undo a state
// transition) and worker.QuotaReconciler recomputes them from live objects
// every worker.jobs.quota_reconcile.interval. So they converge on the
// truth but can trail it by up to one interval, and they only cover
// tenants that actually have a quota row — quotas are opt-in. Where they
// disagree with ObjectCensus, ObjectCensus is the ground truth: it counts
// rows at read time. Both are reported so the lag stays visible instead of
// being silently averaged away.
type QuotaCensus struct {
	Total int64 `json:"total"`
	// Scope split: tenant-scoped rows live in `quotas`, bucket-scoped rows in
	// `bucket_quotas` (044_bucket_quotas.sql).
	TenantScoped int64 `json:"tenant_scoped"`
	BucketScoped int64 `json:"bucket_scoped"`
	// Rows with at least one non-zero cap. A row with every cap at 0 is
	// usage tracking only — nothing is enforced against it.
	WithLimits int64 `json:"with_limits"`
	// AtLimit / NearLimit consider all four caps and count a row once:
	// at/over any set cap wins over near any set cap.
	AtLimit   int64 `json:"at_limit"`
	NearLimit int64 `json:"near_limit"`
	// Accounting counters summed over TENANT-scoped rows only — summing
	// bucket-scoped rows too would double-count the same bytes.
	UsageObjectCount int64 `json:"usage_object_count"`
	UsageTotalBytes  int64 `json:"usage_total_bytes"`
}

// quotaAtLimitSQL and quotaNearLimitSQL are a quota row's two warning states,
// written once so the census FILTERs and the per-tenant drill-down
// (CollectSignalTenants) count the same rows. A NULL cap is no cap, hence
// the IS NOT NULL guard on every term; a cap of 0 allows nothing, so a row
// with one is at its limit from the start.
const quotaAtLimitSQL = `(
	 (max_total_bytes IS NOT NULL AND usage_total_bytes    >= max_total_bytes)
	OR (max_object_count IS NOT NULL AND usage_object_count   >= max_object_count)
	OR (max_bytes_per_day IS NOT NULL AND usage_bytes_today    >= max_bytes_per_day)
	OR (max_objects_per_day IS NOT NULL AND usage_objects_today  >= max_objects_per_day))`

// quotaNearLimitSQL takes nearLimitRatio as $1. The ::float8 casts are
// load-bearing: without them Postgres infers $1 from the bigint operand,
// rounds 0.9 to 1, and "near limit" silently becomes "at limit". A row at its
// limit is near it too; "near limit" as reported excludes those.
const quotaNearLimitSQL = `(
	 (max_total_bytes IS NOT NULL AND usage_total_bytes    >= max_total_bytes     * $1::float8)
	OR (max_object_count IS NOT NULL AND usage_object_count   >= max_object_count    * $1::float8)
	OR (max_bytes_per_day IS NOT NULL AND usage_bytes_today    >= max_bytes_per_day   * $1::float8)
	OR (max_objects_per_day IS NOT NULL AND usage_objects_today  >= max_objects_per_day * $1::float8))`

// Quota scopes as allQuotaRowsSQL labels them.
const (
	quotaScopeTenant = "tenant"
	quotaScopeBucket = "bucket"
)

// allQuotaRowsSQL is every quota row of both scopes as one relation, with the
// tenant each belongs to: a tenant quota's own tenant, or the owner of a
// bucket quota's bucket — every bucket has one (ADR-0032). The census and the
// drill-down both read it, so their counts agree.
const allQuotaRowsSQL = `(
	SELECT '` + quotaScopeTenant + `' AS scope, tenant_id AS owner_tenant_id,
	       max_total_bytes, max_object_count, max_bytes_per_day, max_objects_per_day,
	       usage_total_bytes, usage_object_count, usage_bytes_today, usage_objects_today
	  FROM quotas
	UNION ALL
	SELECT '` + quotaScopeBucket + `', b.owner_tenant_id,
	       bq.max_total_bytes, bq.max_object_count, bq.max_bytes_per_day, bq.max_objects_per_day,
	       bq.usage_total_bytes, bq.usage_object_count, bq.usage_bytes_today, bq.usage_objects_today
	  FROM bucket_quotas bq
	  JOIN buckets b ON b.id = bq.bucket_id
) AS all_quotas`

func collectQuotas(ctx context.Context, pool *pgxpool.Pool, out *QuotaCensus) error {
	const atLimit, nearLimit = quotaAtLimitSQL, quotaNearLimitSQL
	const isTenant = `scope = '` + quotaScopeTenant + `'`
	err := pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE `+isTenant+`),
		       count(*) FILTER (WHERE scope = '`+quotaScopeBucket+`'),
		       count(*) FILTER (WHERE max_total_bytes IS NOT NULL OR max_object_count IS NOT NULL
		                           OR max_bytes_per_day IS NOT NULL OR max_objects_per_day IS NOT NULL),
		       count(*) FILTER (WHERE `+atLimit+`),
		       count(*) FILTER (WHERE `+nearLimit+` AND NOT `+atLimit+`),
		       COALESCE(sum(usage_object_count) FILTER (WHERE `+isTenant+`), 0),
		       COALESCE(sum(usage_total_bytes)  FILTER (WHERE `+isTenant+`), 0)
		FROM `+allQuotaRowsSQL, nearLimitRatio,
	).Scan(&out.Total, &out.TenantScoped, &out.BucketScoped, &out.WithLimits,
		&out.AtLimit, &out.NearLimit, &out.UsageObjectCount, &out.UsageTotalBytes)
	if err != nil {
		return fmt.Errorf("census: quotas: %w", err)
	}
	return nil
}

// ─── Capabilities ───────────────────────────────────────────────────────────

// CapabilityCensus counts issued capability tokens by disposition, as
// limes.RecordCensus counts them: Active / Expired / Revoked are mutually
// exclusive and sum to Total. A revoked record — or one below a revoked
// ancestor, which the verifier refuses as well — wins over expiry (an
// operator who revoked a token wants to see it counted as revoked, not
// quietly reclassified when it lapses), and expiry wins over active.
type CapabilityCensus struct {
	Total   int64 `json:"total"`
	Active  int64 `json:"active"`
	Expired int64 `json:"expired"`
	Revoked int64 `json:"revoked"`
	// Delegated rows have a parent capability (attenuated re-issue).
	Delegated int64 `json:"delegated"`
	// Active rows expiring within capabilityExpiringWindow — the set an
	// agent runtime is about to lose unless something re-issues.
	ExpiringSoon int64 `json:"expiring_soon"`
	// principal type → count, over ACTIVE rows only. A census of expired
	// tokens by kind is archaeology, not an operational signal.
	ByPrincipalKind map[string]int64 `json:"by_principal_kind"`
}

// capabilityExpiringWindow is how far ahead "expiring soon" looks for a
// capability. Capabilities are short-lived by design (minutes to hours),
// so a day of warning covers any realistic re-issue loop.
const capabilityExpiringWindow = 24 * time.Hour

// capabilityCensus is pgstore's census of capability records over pool,
// read across every tenant and writing none.
func capabilityCensus(ctx context.Context, pool *pgxpool.Pool) (context.Context, limes.RecordCensus, error) {
	census, err := capabilitypg.NewCensus(pool)
	if err != nil {
		return nil, nil, fmt.Errorf("census: capabilities: %w", err)
	}
	return auth.WithCrossTenantRead(ctx), census, nil
}

// countRecords reads every page of req's counts, through limes's walk, which
// also refuses a page handing back a cursor it already read.
func countRecords(ctx context.Context, census limes.RecordCensus, req limes.CountRecordsRequest) ([]limes.RecordCount, error) {
	var out []limes.RecordCount
	req.AllTenants = true
	req.ExpiringWithin = capabilityExpiringWindow
	req.Limit = limes.MaxListLimit
	for c, err := range limes.AllPages(ctx, req.Cursor, func(ctx context.Context, cursor string) (limes.Page[limes.RecordCount], error) {
		page := req
		page.Cursor = cursor
		return census.CountRecords(ctx, page)
	}) {
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func collectCapabilities(ctx context.Context, pool *pgxpool.Pool, out *CapabilityCensus) error {
	ctx, census, err := capabilityCensus(ctx, pool)
	if err != nil {
		return err
	}
	counts, err := countRecords(ctx, census, limes.CountRecordsRequest{ByPrincipalType: true})
	if err != nil {
		return fmt.Errorf("census: capabilities: %w", err)
	}
	*out = foldCapabilities(counts)
	return nil
}

// foldCapabilities sums counts by principal type into the census, keeping
// each type's active records.
func foldCapabilities(counts []limes.RecordCount) CapabilityCensus {
	out := CapabilityCensus{ByPrincipalKind: map[string]int64{}}
	for _, c := range counts {
		out.Total += c.Total
		out.Active += c.Active
		out.Expired += c.Expired
		out.Revoked += c.Revoked
		out.Delegated += c.Delegated
		out.ExpiringSoon += c.ExpiringSoon
		if c.Active > 0 {
			out.ByPrincipalKind[string(c.PrincipalType)] += c.Active
		}
	}
	return out
}

// ─── API tokens (M2M) ───────────────────────────────────────────────────────

// APITokenCensus counts hashed-bearer M2M tokens by disposition. Same
// exclusive Active / Expired / Revoked contract as CapabilityCensus, here
// off the row's own revoked_at column.
type APITokenCensus struct {
	Total   int64 `json:"total"`
	Active  int64 `json:"active"`
	Expired int64 `json:"expired"`
	Revoked int64 `json:"revoked"`
	// Active tokens expiring within apiTokenExpiringWindow. These are
	// long-lived credentials wired into external systems, so the warning
	// window is a week rather than a day — someone has to go rotate them.
	ExpiringSoon int64 `json:"expiring_soon"`
	// Active tokens that have never authenticated a request. Either
	// provisioning is incomplete or the credential is abandoned; both are
	// worth an operator's attention, and an unused token is pure risk.
	NeverUsed int64 `json:"never_used"`
}

const apiTokenExpiringWindow = "7 days"

// apiTokenExpiringSQL is an active api_tokens row inside the warning window;
// shared with the per-tenant drill-down.
const apiTokenExpiringSQL = `(revoked_at IS NULL AND expires_at > now()
	AND expires_at <= now() + interval '` + apiTokenExpiringWindow + `')`

// neverUsedSQL is an active api_tokens row no request has used;
// shared with the per-tenant drill-down.
const neverUsedSQL = `(revoked_at IS NULL AND expires_at > now()
	AND last_used_at IS NULL)`

func collectAPITokens(ctx context.Context, pool *pgxpool.Pool, out *APITokenCensus) error {
	err := pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE revoked_at IS NULL AND expires_at >  now()),
		       count(*) FILTER (WHERE revoked_at IS NULL AND expires_at <= now()),
		       count(*) FILTER (WHERE revoked_at IS NOT NULL),
		       count(*) FILTER (WHERE `+apiTokenExpiringSQL+`),
		       count(*) FILTER (WHERE `+neverUsedSQL+`)
		FROM api_tokens`,
	).Scan(&out.Total, &out.Active, &out.Expired, &out.Revoked,
		&out.ExpiringSoon, &out.NeverUsed)
	if err != nil {
		return fmt.Errorf("census: api tokens: %w", err)
	}
	return nil
}

// ─── Event subscriptions ────────────────────────────────────────────────────

// SubscriptionCensus counts event subscriptions and their sink mix. The
// dispatcher's own delivery backlog is a separate view — see
// admin SystemService.GetDispatcherStats — because it lives on a different
// pod's pool; this is the subscription inventory, not the queue depth.
type SubscriptionCensus struct {
	Total    int64 `json:"total"`
	Enabled  int64 `json:"enabled"`
	Disabled int64 `json:"disabled"`
	// Subscriptions carrying a CEL filter. An unfiltered subscription
	// receives every event its tenant produces — usually intended, but
	// the ratio is a useful sanity check against a runaway fan-out.
	WithFilter int64 `json:"with_filter"`
	// sink_kind → count, over ENABLED rows.
	BySinkKind map[string]int64 `json:"by_sink_kind"`
}

// subscriptionDisabledSQL is an event_subscriptions row that delivers
// nothing; shared with the per-tenant drill-down.
const subscriptionDisabledSQL = `disabled`

func collectSubscriptions(ctx context.Context, pool *pgxpool.Pool, out *SubscriptionCensus) error {
	out.BySinkKind = map[string]int64{}
	err := pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE NOT disabled),
		       count(*) FILTER (WHERE `+subscriptionDisabledSQL+`),
		       count(*) FILTER (WHERE cel_filter <> '')
		FROM event_subscriptions`,
	).Scan(&out.Total, &out.Enabled, &out.Disabled, &out.WithFilter)
	if err != nil {
		return fmt.Errorf("census: subscriptions: %w", err)
	}
	if err := scanCounts(ctx, pool,
		`SELECT sink_kind, count(*) FROM event_subscriptions
		  WHERE NOT disabled GROUP BY sink_kind`, out.BySinkKind); err != nil {
		return fmt.Errorf("census: subscriptions by sink kind: %w", err)
	}
	return nil
}

// stateOrder pins the object lifecycle order so the console renders the
// same column sequence every poll. States outside the list (a future
// enum member) sort after these, alphabetically.
var stateOrder = map[string]int{
	"PENDING":   0,
	"AVAILABLE": 1,
	"DELETED":   2,
}

func sortStates(s []StateStat) {
	sort.Slice(s, func(i, j int) bool {
		oi, oki := stateOrder[s[i].State]
		oj, okj := stateOrder[s[j].State]
		if oki != okj {
			return oki
		}
		if oki && oi != oj {
			return oi < oj
		}
		return s[i].State < s[j].State
	})
}

// sortTenants ranks by object count descending — the cap at maxTenantRows
// then drops the smallest tenants, which is what an operator scanning for
// hot spots wants kept. Ties break on tenant_id so the order is stable
// across polls.
func sortTenants(t []TenantStat) {
	sort.Slice(t, func(i, j int) bool {
		return tenantBefore(t[i].TotalCount, t[i].TenantID, t[j].TotalCount, t[j].TenantID)
	})
}

// The worker's census endpoint reads a TenantPage from these query
// parameters, and the admin pod writes them.
const (
	tenantPageSizeParam  = "tenants_page_size"
	tenantPageAfterParam = "tenants_page_token"
)

// Query encodes the page for the worker's census endpoint.
func (p TenantPage) Query() url.Values {
	q := url.Values{}
	if p.Size > 0 {
		q.Set(tenantPageSizeParam, strconv.Itoa(p.Size))
	}
	if p.After != "" {
		q.Set(tenantPageAfterParam, p.After)
	}
	return q
}

// TenantPageFromQuery reads the page Query wrote. A size that does not parse
// is the default size, as pageTenants treats any size out of range.
func TenantPageFromQuery(q url.Values) TenantPage {
	size, _ := strconv.Atoi(q.Get(tenantPageSizeParam))
	return TenantPage{Size: size, After: q.Get(tenantPageAfterParam)}
}

// tenantBefore is the one ordering sortTenants ranks by and pageTenants
// resumes from.
func tenantBefore(countA int64, idA string, countB int64, idB string) bool {
	if countA != countB {
		return countA > countB
	}
	return idA < idB
}

// pageTenants cuts one page out of tenants, which sortTenants has ordered.
// It returns the page, the cursor for the next one (empty on the last), and
// how many tenants follow the page.
//
// The cursor names the last row's (count, tenant_id) rather than an offset,
// so a tenant appearing or vanishing earlier in the ranking does not shift
// the next page by one. Counts are live, so a tenant whose count moves across
// the cursor between requests can still repeat or be skipped.
func pageTenants(tenants []TenantStat, page TenantPage) ([]TenantStat, string, int64) {
	return pageRanked(tenants, func(t TenantStat) (int64, string) { return t.TotalCount, t.TenantID }, page)
}

// pageRanked is pageTenants over any per-tenant row: rank reads the row's
// (count, tenant_id), and rows must already be in tenantBefore order.
func pageRanked[T any](rows []T, rank func(T) (int64, string), page TenantPage) ([]T, string, int64) {
	size := page.Size
	if size <= 0 || size > maxTenantRows {
		size = maxTenantRows
	}
	start := 0
	if count, id, ok := decodeTenantCursor(page.After); ok {
		start = sort.Search(len(rows), func(i int) bool {
			c, rid := rank(rows[i])
			return tenantBefore(count, id, c, rid)
		})
	}
	end := min(start+size, len(rows))
	out := rows[start:end]
	rest := int64(len(rows) - end)
	if rest == 0 || len(out) == 0 {
		return out, "", rest
	}
	count, id := rank(out[len(out)-1])
	return out, encodeTenantCursor(count, id), rest
}

// tenantCursorSep joins a cursor's count and tenant_id. A tenant id is a
// UUID, so it never contains one.
const tenantCursorSep = "/"

func encodeTenantCursor(count int64, tenantID string) string {
	raw := strconv.FormatInt(count, 10) + tenantCursorSep + tenantID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeTenantCursor(token string) (int64, string, bool) {
	if token == "" {
		return 0, "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, "", false
	}
	countText, id, found := strings.Cut(string(raw), tenantCursorSep)
	if !found {
		return 0, "", false
	}
	count, err := strconv.ParseInt(countText, 10, 64)
	if err != nil {
		return 0, "", false
	}
	return count, id, true
}
