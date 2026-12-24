package worker

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/pgerr"
)

// PartitionMaintainer keeps RANGE-partitioned tables (the schema baseline (001_initial_schema.sql)
// audit_log, 042 idempotency_keys) healthy: it pre-creates upcoming
// partitions so writes never fall to the DEFAULT catch-all, and DROPs whole
// partitions once their entire range is past the retention cutoff — turning
// retention into DROP PARTITION (zero dead tuples, zero VACUUM) instead of
// the ctid-batched DELETE the *Purger workers do.
//
// The DELETE purgers stay wired as a backstop: they sweep the DEFAULT
// partition (rows whose key landed outside every concrete partition) and any
// stragglers in the still-live boundary partition. DROP handles the bulk.
//
// Correctness without this worker: the DEFAULT partition means inserts never
// fail and the DELETE purgers still bound the tables, so the maintainer is a
// pure optimisation — safe to disable (Interval <= 0 or empty Specs).
type PartitionMaintainer struct {
	DB       PartitionDB
	Specs    []PartitionSpec
	Interval time.Duration
	Logger   *zap.Logger
}

// PartitionDB is the narrow pgx seam the maintainer needs. *pgxpool.Pool
// satisfies it. Kept small so the tick logic unit-tests against a fake.
// Begin backs the DEFAULT-overlap recovery, which relocates rows and ATTACHes
// a partition atomically.
type PartitionDB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Begin(ctx context.Context) (pgx.Tx, error)
}

// PartitionPeriod is the bucket width of a partitioned table.
type PartitionPeriod int

const (
	// PeriodDaily buckets one partition per UTC day (idempotency_keys).
	PeriodDaily PartitionPeriod = iota
	// PeriodMonthly buckets one partition per UTC month (audit_log).
	PeriodMonthly
)

// PartitionSpec describes one partitioned table's maintenance policy.
type PartitionSpec struct {
	// Table is the partitioned parent (e.g. "audit_log").
	Table string
	// Period is the partition bucket width.
	Period PartitionPeriod
	// Retention drops a partition once its whole range is older than
	// now-Retention. 0 means "drop as soon as the bucket is fully in the
	// past" (idempotency_keys: an elapsed day's keys are all expired). A
	// NEGATIVE Retention disables dropping entirely (create-ahead only) —
	// used when the table is kept forever (audit TTL = 0).
	Retention time.Duration
	// Ahead is how many future buckets to keep pre-created (including the
	// current one). Staying ahead keeps writes off the DEFAULT partition.
	Ahead int
	// PartitionKey is the RANGE column the table is partitioned on
	// (audit_log → "at", idempotency_keys → "expires_at"). Only the
	// DEFAULT-overlap recovery needs it — to move the blocking rows out of
	// the DEFAULT partition by range. Empty disables recovery (the failure
	// is logged as before).
	PartitionKey string
}

// truncate returns the start of the bucket containing t (UTC).
func (p PartitionPeriod) truncate(t time.Time) time.Time {
	t = t.UTC()
	if p == PeriodMonthly {
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// advance returns the bucket start n buckets after start.
func (p PartitionPeriod) advance(start time.Time, n int) time.Time {
	if p == PeriodMonthly {
		return start.AddDate(0, n, 0)
	}
	return start.AddDate(0, 0, n)
}

// layout is the suffix format: YYYYMM monthly, YYYYMMDD daily.
func (p PartitionPeriod) layout() string {
	if p == PeriodMonthly {
		return "200601"
	}
	return "20060102"
}

// partitionDef is a concrete partition's name and half-open [From, To) range.
type partitionDef struct {
	name     string
	from, to time.Time
}

// desiredAhead returns the partitions that should exist now: the current
// bucket and Ahead-1 future ones. Pure — no DB.
func (s PartitionSpec) desiredAhead(now time.Time) []partitionDef {
	start := s.Period.truncate(now)
	defs := make([]partitionDef, 0, s.Ahead)
	for i := 0; i < s.Ahead; i++ {
		from := s.Period.advance(start, i)
		to := s.Period.advance(start, i+1)
		defs = append(defs, partitionDef{
			name: fmt.Sprintf("%s_%s", s.Table, from.Format(s.Period.layout())),
			from: from,
			to:   to,
		})
	}
	return defs
}

// shouldDrop reports whether a child partition named `name` is fully past
// retention and safe to DROP. Returns false for the DEFAULT partition and
// any name that does not parse to this spec's bucket layout (defensive: we
// only ever drop partitions we recognise). Pure — no DB.
func (s PartitionSpec) shouldDrop(name string, now time.Time) bool {
	if s.Retention < 0 { // dropping disabled — keep every partition
		return false
	}
	suffix := strings.TrimPrefix(name, s.Table+"_")
	if suffix == name || suffix == "default" {
		return false
	}
	start, err := time.ParseInLocation(s.Period.layout(), suffix, time.UTC)
	if err != nil {
		return false
	}
	upper := s.Period.advance(start, 1)
	cutoff := now.Add(-s.Retention)
	return !upper.After(cutoff) // upper <= cutoff
}

func (m *PartitionMaintainer) Run(ctx context.Context) error {
	if len(m.Specs) == 0 {
		// Nothing to maintain — the DEFAULT partition + DELETE purgers keep
		// the tables correct without us. Exit clean.
		return nil
	}
	if m.Interval <= 0 {
		// Default like the other housekeeping workers rather than disable:
		// partitions must stay provisioned even if the shared interval is
		// unset. Daily is ample — partitions are created buckets ahead.
		m.Interval = 24 * time.Hour
	}
	// Run once on startup so a fresh deploy provisions ahead immediately
	// rather than waiting a full Interval. Its failures are logged; the
	// metrics record ticks only.
	_ = m.tick(ctx)
	return RunTicker(ctx, "partition_maintainer", m.Interval, m.tick)
}

// RunOnce performs a single maintenance sweep (create-ahead + drop-old) and
// returns its first failure. Run calls it on a schedule and once on startup;
// exposed for tests and any on-demand trigger.
func (m *PartitionMaintainer) RunOnce(ctx context.Context) error { return m.tick(ctx) }

// tick maintains every spec, carrying on past a failure, and returns the first
// one.
func (m *PartitionMaintainer) tick(ctx context.Context) error {
	now := time.Now().UTC()
	var first error
	for _, spec := range m.Specs {
		keepFirst(&first, m.ensureAhead(ctx, spec, now))
		keepFirst(&first, m.dropOld(ctx, spec, now))
	}
	return first
}

// ensureAhead creates the current + upcoming partitions. CREATE ... IF NOT
// EXISTS makes it idempotent.
//
// The one failure worth handling is the self-perpetuating one: if the DEFAULT
// partition already holds rows whose key falls in the new range (because a
// write for that bucket landed before its partition existed — a fresh deploy,
// or the maintainer having been down past the create-ahead window), then
// `CREATE TABLE ... PARTITION OF` fails with a check_violation (SQLSTATE 23514)
// and keeps failing every tick until those rows expire. Meanwhile every write
// for that bucket piles into DEFAULT (DELETE-reclaimed, not DROP-reclaimed).
// recoverDefaultOverlap resolves it directly by relocating the blocking rows
// into the partition. Any other error is logged, not fatal — DEFAULT catches
// the write and the DELETE backstop sweeps it — and the first one is returned
// so the tick reports it. A recovered overlap is not a failure.
func (m *PartitionMaintainer) ensureAhead(ctx context.Context, spec PartitionSpec, now time.Time) error {
	var first error
	for _, d := range spec.desiredAhead(now) {
		// Identifiers are derived from trusted Spec.Table + a digit suffix;
		// quote them anyway. Bounds are passed as date literals.
		sql := fmt.Sprintf(
			`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
			pgQuoteIdent(d.name), pgQuoteIdent(spec.Table),
			d.from.Format("2006-01-02"), d.to.Format("2006-01-02"),
		)
		_, err := m.DB.Exec(ctx, sql)
		if err == nil {
			continue
		}
		if isDefaultOverlap(err) && spec.PartitionKey != "" {
			if rErr := m.recoverDefaultOverlap(ctx, spec, d); rErr != nil {
				m.log().Warn("ensure partition: DEFAULT-overlap recovery failed",
					zap.String("table", spec.Table),
					zap.String("partition", d.name),
					zap.Error(rErr))
				keepFirst(&first, rErr)
			} else {
				m.log().Info("ensure partition: recovered by relocating DEFAULT rows",
					zap.String("table", spec.Table),
					zap.String("partition", d.name))
			}
			continue
		}
		m.log().Warn("ensure partition failed",
			zap.String("table", spec.Table),
			zap.String("partition", d.name),
			zap.Error(err))
		keepFirst(&first, err)
	}
	return first
}

// isDefaultOverlap reports whether err is the check_violation Postgres raises
// when CREATE TABLE ... PARTITION OF would strand rows already sitting in the
// parent's DEFAULT partition ("...would be violated by some row").
func isDefaultOverlap(err error) bool {
	return pgerr.Is(err, pgerr.CheckViolation)
}

// recoverDefaultOverlap creates the partition ensureAhead couldn't, by moving
// the DEFAULT rows that block it into place first. Steps, in one transaction so
// a failure leaves DEFAULT untouched:
//
//  1. Build the partition as a STANDALONE table (LIKE parent, with the CHECKs
//     ATTACH requires it to have already) — plain, so it
//     can hold rows before it becomes a partition.
//  2. Relocate the overlapping rows out of DEFAULT into it (DELETE … RETURNING
//     → INSERT).
//  3. ATTACH it — the DEFAULT-overlap scan now passes because the rows are
//     gone, and Postgres builds the parent's indexes on the child.
func (m *PartitionMaintainer) recoverDefaultOverlap(ctx context.Context, spec PartitionSpec, d partitionDef) (err error) {
	tx, err := m.DB.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after a successful commit

	newPart := pgQuoteIdent(d.name)
	parent := pgQuoteIdent(spec.Table)
	def := pgQuoteIdent(spec.Table + "_default")
	key := pgQuoteIdent(spec.PartitionKey)
	lo := d.from.Format("2006-01-02")
	hi := d.to.Format("2006-01-02")

	if _, err := tx.Exec(ctx, fmt.Sprintf(
		`CREATE TABLE IF NOT EXISTS %s (LIKE %s INCLUDING DEFAULTS INCLUDING CONSTRAINTS)`, newPart, parent)); err != nil {
		return fmt.Errorf("create standalone %s: %w", d.name, err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(
		`WITH moved AS (DELETE FROM %s WHERE %s >= $1 AND %s < $2 RETURNING *)
		 INSERT INTO %s SELECT * FROM moved`, def, key, key, newPart), lo, hi); err != nil {
		return fmt.Errorf("relocate DEFAULT rows into %s: %w", d.name, err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(
		`ALTER TABLE %s ATTACH PARTITION %s FOR VALUES FROM ('%s') TO ('%s')`,
		parent, newPart, lo, hi)); err != nil {
		return fmt.Errorf("attach %s: %w", d.name, err)
	}
	return tx.Commit(ctx)
}

// dropOld lists the parent's child partitions and DROPs those fully past
// retention. A failed drop does not stop the others; the first failure is
// returned.
func (m *PartitionMaintainer) dropOld(ctx context.Context, spec PartitionSpec, now time.Time) error {
	rows, err := m.DB.Query(ctx, `
		SELECT c.relname
		FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		JOIN pg_class p ON p.oid = i.inhparent
		WHERE p.relname = $1`, spec.Table)
	if err != nil {
		m.log().Warn("list partitions failed", zap.String("table", spec.Table), zap.Error(err))
		return err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			m.log().Warn("scan partition failed", zap.String("table", spec.Table), zap.Error(err))
			return err
		}
		names = append(names, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		m.log().Warn("iterate partitions failed", zap.String("table", spec.Table), zap.Error(err))
		return err
	}

	var first error
	for _, n := range names {
		if !spec.shouldDrop(n, now) {
			continue
		}
		if _, err := m.DB.Exec(ctx, fmt.Sprintf(`DROP TABLE IF EXISTS %s`, pgQuoteIdent(n))); err != nil {
			m.log().Warn("drop partition failed",
				zap.String("table", spec.Table), zap.String("partition", n), zap.Error(err))
			keepFirst(&first, err)
			continue
		}
		m.log().Info("dropped expired partition",
			zap.String("table", spec.Table), zap.String("partition", n))
	}
	return first
}

func (m *PartitionMaintainer) log() *zap.Logger {
	if m.Logger != nil {
		return m.Logger
	}
	return zap.NewNop()
}

// pgQuoteIdent double-quotes a Postgres identifier, escaping embedded
// quotes. Our identifiers are internal (table const + digit suffix) so this
// is belt-and-suspenders, not the primary defence.
func pgQuoteIdent(id string) string {
	return `"` + strings.ReplaceAll(id, `"`, `""`) + `"`
}
