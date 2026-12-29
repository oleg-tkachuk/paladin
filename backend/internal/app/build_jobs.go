package app

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/batchh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth/oauth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/decisionlog"
	"github.com/oleg-tkachuk/paladin/backend/internal/ratecount/pgsync"
	"github.com/oleg-tkachuk/paladin/backend/internal/safecast"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/s3adapter"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker/operations"
	"go.uber.org/zap"
)

// BuildBackgroundJobs assembles the worker fan that the `serve worker`
// subcommand runs. Each entry is a long-lived goroutine satisfying the
// BackgroundJob shape; the caller wraps each with a Lease so only one
// pod runs the job at a time.
//
// Reconciler is conditionally appended depending on cfg.Worker.Jobs.Reconciler;
// the same pattern applies to lifecycle, replication, and audit-log purger.
// Empty slice in dev when no housekeeping is configured.
func BuildBackgroundJobs(deps *SharedDeps) []BackgroundJob {
	cfg := deps.Cfg
	l := deps.Logger

	// Background jobs are cross-tenant and run with no request principal, so they
	// must NOT read/write through the RLS-scoped runtime pool (paladin_app): with no
	// paladin.tenant_id GUC set, RLS on objects / multipart_uploads / event_deliveries
	// / api_tokens (the schema baseline (001_initial_schema.sql)) returns zero rows and every reaper silently
	// no-ops. Bind them to the BYPASSRLS reaper pool (serve_worker opens it from
	// ReaperDSN / MigrateDSN). deps.ReaperPool is nil only in the un-wired
	// fallback → degrade to deps.Pool (RLS-gated, as before; serve_worker warns).
	reaperPool := deps.Pool
	if deps.ReaperPool != nil {
		reaperPool = deps.ReaperPool
	}
	reaperQ := sqlc.New(reaperPool)

	// Object state transitions for the same fan, on the same pool and for the
	// same reason. deps.SM is bound to the RLS-scoped runtime pool, so a job
	// that transitions objects through it reads zero rows and silently does
	// nothing — the hazard above, reached through the state machine rather
	// than a repo. ReconcilerV2 sat in exactly that state: lease healthy, tick
	// every 30s, ScanPendingExpired returning nothing while pending-expired
	// objects piled up for weeks. Nothing logged it, because finding nothing
	// is its success path.
	smReaper := statemachine.New(reaperPool)

	// partitionPool is the DDL-capable pool for PartitionMaintainer (the only
	// background job that runs CREATE/ATTACH/DROP PARTITION). It needs the
	// migrate role's table ownership, which the least-privilege reaper role
	// lacks — so prefer deps.PartitionPool, degrading to the reaper pool (dev
	// parity, where both are the same paladin_migrate BYPASSRLS pool).
	partitionPool := reaperPool
	if deps.PartitionPool != nil {
		partitionPool = deps.PartitionPool
	}

	out := []BackgroundJob{
		&worker.RefreshTokenPurger{
			Repo:     adapters.NewRefreshTokenRepo(reaperQ),
			Interval: cfg.Worker.Jobs.RefreshTokenReap.Interval,
			Logger:   l.Named("refresh-purger"),
		},
	}

	if cfg.Worker.Jobs.Lifecycle.Enabled {
		lifecycleObjects := adapters.NewLifecycleObjectIter(reaperQ)
		out = append(out, &worker.LifecycleWorker{
			Buckets:      adapters.NewLifecycleSource(reaperQ),
			Objects:      lifecycleObjects,
			SoftDeleter:  smReaper,
			Events:       worker.NewEventRecorder(l.Named("lifecycle-events")),
			CELEvaluator: deps.CELEval,
			Noncurrent: &worker.NoncurrentExpiry{
				Versions:        lifecycleObjects,
				Deleter:         smReaper,
				MigrationCopies: adapters.NewObjectRepo(reaperQ, reaperPool),
				Events:          worker.NewEventRecorder(l.Named("lifecycle-events")),
				Quota:           adapters.NewQuotaRepoV2(reaperQ, reaperPool),
			},
			Interval: cfg.Worker.Jobs.Lifecycle.Interval,
			Logger:   l.Named("lifecycle"),
		})
	}

	// Replication worker — copies each replicated bucket's due objects to its
	// destination bucket, on the same backend or another (ADR-0050). Routed:
	// the router resolves both sides' backends per copy. The replica store
	// is the per-object state the object triggers queue writes on.
	if cfg.Worker.Jobs.Replication.Enabled {
		out = append(out, &worker.ReplicationWorker{
			Buckets:      adapters.NewLifecycleSource(reaperQ),
			Replicas:     adapters.NewReplicaRepo(reaperQ),
			Replicator:   NewStorageReplicator(deps.Registry),
			CELEvaluator: deps.CELEval,
			Interval:     cfg.Worker.Jobs.Replication.Interval,
			Logger:       l.Named("replication"),
		})
	}

	if cfg.Worker.Jobs.Reconciler.Interval > 0 {
		// The producer-only recorder the ingest uses: with storage ingest
		// off, the reconciler is the only producer of paladin.object.uploaded
		// for an explicit-mode upload, and of the version_deleted of a
		// replacing upload it promotes (ADR-0054, stage 5c).
		reconcilerEvents := worker.NewEventRecorder(l.Named("reconciler-events"))
		smReaper.SetReplacedHook(worker.AnnounceReplacedVersion(reconcilerEvents))
		// Reuse the SharedDeps S3 client; same default backend as listeners.
		out = append(out, worker.NewReconcilerV2(
			smReaper,
			adapters.NewReconcilerProbe(reaperQ, s3adapter.NewObjectRouter(deps.Registry)),
			worker.ReconcilerV2Config{
				PollInterval:    cfg.Worker.Jobs.Reconciler.Interval,
				PendingGraceTTL: cfg.Worker.Jobs.Reconciler.MinObjectAge,
				SettleGrace:     cfg.Worker.Jobs.Reconciler.WriteSettleGrace,
				BatchSize:       cfg.Worker.Jobs.Reconciler.BatchSize,
				Events:          reconcilerEvents,
			},
			l.Named("reconciler"),
		))
		// Bucket-provision outbox worker — drives the second half of
		// CreateBucket(provision_on_backend=true). Routed by backend id: each
		// pending row names its backend, and a dedicated bucket may live on a
		// non-default backend, so the reconciler must provision on the row's
		// own backend rather than the default client (prerequisite for the
		// per-tenant dedicated-bucket layout, ADR-0015 Phase 1).
		bucketRec := worker.NewBucketReconciler(
			adapters.NewBucketRepoV2(reaperQ, reaperPool),
			s3adapter.NewProvisionerRouter(deps.Registry),
			s3adapter.NewObjectRouter(deps.Registry),
			worker.BucketReconcilerConfig{
				Interval:  cfg.Worker.Jobs.Reconciler.Interval,
				BatchSize: safecast.Int32(cfg.Worker.Jobs.Reconciler.BatchSize),
			},
			l.Named("bucket-reconciler"),
		)
		// On the terminal row removal the reconciler records
		// paladin.bucket.deleted on the same tx (ADR-0003); the dispatcher
		// pod fans it out (ADR-0044).
		bucketRec.SetEventProducer(worker.NewEventRecorder(l.Named("bucket-reconciler-events")))
		out = append(out, bucketRec)
	}

	if cfg.Worker.Jobs.Housekeeping.AuditLogTTL > 0 {
		out = append(out, &worker.AuditLogPurger{
			// Purger only calls PurgeOlderThan (autocommit) — no
			// InsertWithOutbox — so no pool is needed here.
			Purger:   adapters.NewAuditRepoV2(reaperQ, nil),
			TTL:      cfg.Worker.Jobs.Housekeeping.AuditLogTTL,
			Interval: cfg.Worker.Jobs.Housekeeping.Interval,
			Logger:   l.Named("audit-purger"),
		})
	}
	if cfg.Worker.Jobs.Housekeeping.EventDeliveriesTTL > 0 {
		out = append(out, &worker.EventDeliveryPurger{
			Repo:     adapters.NewEventDeliveryRepo(reaperQ),
			TTL:      cfg.Worker.Jobs.Housekeeping.EventDeliveriesTTL,
			Interval: cfg.Worker.Jobs.Housekeeping.Interval,
			Logger:   l.Named("event-delivery-purger"),
		})
	}
	if cfg.Worker.Jobs.Housekeeping.OperationsTTL > 0 {
		out = append(out, &worker.OperationsReaper{
			Repo:     adapters.NewOperationRepo(reaperQ, reaperPool),
			Erasures: adapters.NewObjectRepo(reaperQ, reaperPool),
			TTL:      cfg.Worker.Jobs.Housekeeping.OperationsTTL,
			Interval: cfg.Worker.Jobs.Housekeeping.Interval,
			Logger:   l.Named("operations-reaper"),
		})
	}

	// Decision-log purger — on whether or not the feature is, so turning it
	// off does not keep what was recorded.
	decisionRetention := cfg.AuthzDecisionLog.Retention
	if decisionRetention > 0 {
		out = append(out, &worker.DecisionLogPurger{
			Purger:    decisionlog.NewStore(reaperPool),
			Retention: decisionRetention,
			Interval:  cfg.Worker.Jobs.Housekeeping.Interval,
			Logger:    l.Named("decision-log-purger"),
		})
	} else {
		decisionRetention = -1 // no retention configured: never drop
	}

	// Rate-limit bucket sweeper — always on, for the same reason the
	// idempotency purger is: the limits write a row per active tenant or token
	// per minute whatever else is toggled, and read back only the last two.
	out = append(out, &worker.RateLimitBucketSweeper{
		Store:    pgsync.NewSweeper(reaperPool),
		Interval: cfg.Worker.Jobs.Housekeeping.Interval,
		Logger:   l.Named("rate-limit-sweeper"),
	})

	// Slug-reservation expirer — always registered, so a deploy with no
	// admin.tenants.slug_reservation_period says once at start that retired
	// slugs are kept until released.
	out = append(out, &worker.SlugReservationExpirer{
		Store:    adapters.NewRetiredSlugExpirer(reaperQ),
		Period:   cfg.Admin.Tenants.SlugReservationPeriod,
		Interval: cfg.Worker.Jobs.Housekeeping.Interval,
		Logger:   l.Named("slug-reservation-expirer"),
	})

	// Trash-retention gauge — always on: admin.tenants.trash_retention is
	// required to be positive, and a lapse nobody measures is one nobody
	// learns of until they open the Trash page.
	out = append(out, &worker.TrashRetentionGauge{
		Store:     adapters.NewTrashRetentionCounter(reaperQ),
		Retention: cfg.Admin.Tenants.TrashRetention,
		Interval:  cfg.Worker.Jobs.Housekeeping.Interval,
		Logger:    l.Named("trash-retention-gauge"),
	})

	// Idempotency-key purger — always on (the table grows on every
	// idempotent Create regardless of other housekeeping toggles). Rows
	// self-expire via expires_at; this reclaims them so the unique index
	// stays lean.
	out = append(out, &worker.IdempotencyKeyPurger{
		Purger:   reaperQ,
		Interval: cfg.Worker.Jobs.Housekeeping.Interval,
		Logger:   l.Named("idempotency-purger"),
	})

	// Partition maintainer — pre-creates upcoming partitions and DROPs whole
	// partitions past retention for the RANGE-partitioned tables (the schema
	// baseline, 001: audit_log monthly, idempotency_keys daily; 166: the
	// decision log, daily). This is the
	// DROP-PARTITION payoff; the *Purger DELETEs above stay as the backstop
	// for the DEFAULT partition. Runs on partitionPool (the DDL-capable migrate
	// role) — its CREATE/ATTACH/DROP PARTITION need table ownership the reaper
	// role lacks. Its DEFAULT-overlap recovery also relocates rows, so BYPASSRLS
	// is required to see every tenant's rows.
	//
	// audit_log retention follows AuditLogTTL: a negative Retention disables
	// dropping (TTL=0 means keep forever) while still keeping partitions
	// pre-created ahead. idempotency_keys uses Retention=0 — an elapsed day's
	// keys are all expired, so its partition is safe to drop immediately.
	auditRetention := cfg.Worker.Jobs.Housekeeping.AuditLogTTL
	if auditRetention <= 0 {
		auditRetention = -1 // keep-forever: create-ahead, never drop
	}
	out = append(out, &worker.PartitionMaintainer{
		DB: partitionPool,
		Specs: []worker.PartitionSpec{
			{Table: "audit_log", Period: worker.PeriodMonthly, Retention: auditRetention, Ahead: 3, PartitionKey: "at"},
			{Table: "idempotency_keys", Period: worker.PeriodDaily, Retention: 0, Ahead: 8, PartitionKey: "expires_at"},
			{Table: "authz_decision_groups", Period: worker.PeriodDaily, Retention: decisionRetention, Ahead: 8, PartitionKey: "hour"},
			{Table: "authz_decision_inputs", Period: worker.PeriodDaily, Retention: decisionRetention, Ahead: 8, PartitionKey: "first_at"},
			{Table: "authz_recorder_coverage", Period: worker.PeriodDaily, Retention: decisionRetention, Ahead: 8, PartitionKey: "hour"},
		},
		Interval: cfg.Worker.Jobs.Housekeeping.Interval,
		Logger:   l.Named("partition-maintainer"),
	})

	// Abandoned-multipart reaper — aborts S3 multipart sessions whose
	// client never Completed/Aborted (otherwise part bytes are billed
	// forever). 0 disables it.
	if cfg.Worker.Jobs.Housekeeping.MultipartTTL > 0 {
		// Pays the abort debt the trigger records when a cascade — from an
		// object's permanent delete or a tenant's hard delete — removes a
		// session row without anyone telling S3. Runs alongside the reaper,
		// which handles the other half: sessions the client simply abandoned.
		out = append(out, &worker.MultipartAbortDrainer{
			Pool:       reaperPool,
			Q:          reaperQ,
			Storage:    s3adapter.NewMultipartRouter(deps.Registry),
			Interval:   cfg.Worker.Jobs.PurgeDrain.Interval,
			BatchSize:  safecast.Int32(cfg.Worker.Jobs.PurgeDrain.BatchSize),
			MaxBackoff: cfg.Worker.Jobs.PurgeDrain.MaxBackoff,
			Logger:     l.Named("multipart-abort-drainer"),
		})

		out = append(out, &worker.MultipartReaper{
			Q:        reaperQ,
			Sessions: adapters.NewMultipartRepo(reaperQ, reaperPool),
			// Routed: ListStaleMultipartUploads returns each session's backend,
			// so the abort targets the object's own backend.
			Storage:   s3adapter.NewMultipartRouter(deps.Registry),
			TTL:       cfg.Worker.Jobs.Housekeeping.MultipartTTL,
			Interval:  cfg.Worker.Jobs.Housekeeping.Interval,
			BatchSize: cfg.Worker.Jobs.Housekeeping.HardDeleteBatchSize,
			Logger:    l.Named("multipart-reaper"),
		})
	}

	// Lifecycle hard-deleter — closes the loop on soft-delete by
	// reclaiming the S3 bytes after the cooling-off window. 0 keeps
	// rows DELETED forever (audit-friendly, dev default); a non-zero
	// duration enables the cascade. Routed: ListHardDeletable returns each
	// object's backend, so the DELETE reclaims bytes on the object's own
	// backend rather than the default.
	// purgeEvents records the events of the two byte-reclaiming workers on
	// their own transactions; the dispatcher pod fans them out (ADR-0044).
	purgeEvents := worker.NewEventRecorder(l.Named("purge-events"))

	if cfg.Worker.Jobs.Housekeeping.HardDeleteAfter > 0 {
		out = append(out, &worker.LifecycleHardDeleter{
			Q:         reaperQ,
			Pool:      reaperPool,
			Storage:   s3adapter.NewObjectRouter(deps.Registry),
			Events:    purgeEvents,
			TTL:       cfg.Worker.Jobs.Housekeeping.HardDeleteAfter,
			Interval:  cfg.Worker.Jobs.Housekeeping.Interval,
			BatchSize: cfg.Worker.Jobs.Housekeeping.HardDeleteBatchSize,
			Logger:    l.Named("hard-deleter"),
		})
	}

	// Purge drainer — the retry half of the byte-reclaim outbox. Unlike the
	// hard-deleter above this is NOT gated on a cooling-off window: the debt
	// it drains describes objects whose row is already gone, so there is
	// nothing left to restore and no reason to wait.
	if cfg.Worker.Jobs.PurgeDrain.Interval > 0 {
		out = append(out, &worker.PurgeDrainer{
			Pool:       reaperPool,
			Q:          reaperQ,
			Storage:    s3adapter.NewObjectRouter(deps.Registry),
			Events:     purgeEvents,
			Interval:   cfg.Worker.Jobs.PurgeDrain.Interval,
			BatchSize:  safecast.Int32(cfg.Worker.Jobs.PurgeDrain.BatchSize),
			MaxBackoff: cfg.Worker.Jobs.PurgeDrain.MaxBackoff,
			// The key a deleted row's upload URL could write is owed until
			// that URL can land no more, as the reconciler's settle waits.
			WriteSettleGrace: cfg.Worker.Jobs.Reconciler.WriteSettleGrace,
			Logger:           l.Named("purge-drainer"),
		})
	}

	// Capability revocation purger — only when the capability subsystem
	// is wired (deps.Capability != nil) AND the worker config carries a
	// non-zero interval. Keeps the denylist bounded; verifier correctness
	// is unaffected (an expired token can never verify, so dropping its
	// revocation row is safe).
	if deps.Capability != nil && cfg.Worker.Jobs.Capability.Interval > 0 {
		// Assigned only when set: a nil *ReplayCache in the interface
		// field would read as wired and panic on the first tick.
		var replay worker.ReplayPurger
		if deps.Capability.Replay != nil {
			replay = deps.Capability.Replay
		}
		// Likewise the ledger, only when its old charges are to go.
		var ledger worker.ChargePurger
		if cfg.Worker.Jobs.Capability.PurgeCharges {
			ledger = deps.Capability.Ledger
		}
		out = append(out, &worker.CapabilityPurger{
			Store:            deps.Capability.Store,
			Usage:            deps.Capability.Usage,
			Replay:           replay,
			Interval:         cfg.Worker.Jobs.Capability.Interval,
			ExpiredFor:       cfg.Worker.Jobs.Capability.ExpiredFor,
			Ledger:           ledger,
			ChargesOlderThan: cfg.Worker.Jobs.Capability.ChargesOlderThan,
			Logger:           l.Named("capability-purger"),
		})
	}

	// API-token purger — same shape as capability purger. Bounds the
	// api_tokens table size; expired rows can never satisfy the time
	// gate so dropping them is safe.
	if deps.APIToken != nil && cfg.Worker.Jobs.APIToken.Interval > 0 {
		out = append(out, &worker.APITokenPurger{
			Store:      deps.APIToken.Store,
			Interval:   cfg.Worker.Jobs.APIToken.Interval,
			ExpiredFor: cfg.Worker.Jobs.APIToken.ExpiredFor,
			Logger:     l.Named("api-token-purger"),
		})
	}

	// OAuth client reaper — removes idle self-registered clients. Only on the
	// reaper pool, never the degraded fallback above: on a tenant-scoped
	// connection refresh_tokens hides every other tenant's grants, and the
	// clients holding them would be reaped with them.
	if cfg.Worker.Jobs.OAuthClientReap.Interval > 0 && deps.ReaperPool != nil {
		out = append(out, &worker.OAuthClientReaper{
			Store:           oauth.NewPgxStore(deps.ReaperPool),
			Interval:        cfg.Worker.Jobs.OAuthClientReap.Interval,
			MaxAge:          cfg.Worker.Jobs.OAuthClientReap.MaxAge,
			ExpiredCodesFor: cfg.Worker.Jobs.OAuthClientReap.ExpiredCodesFor,
			Logger:          l.Named("oauth-client-reaper"),
		})
	}

	// Quota reconciler — recomputes quotas.usage_* from live objects and
	// rolls the per-day counters at the UTC day boundary. The upload path
	// only ever increments those columns (best-effort, never decremented
	// on delete) and middleware.QuotaSoftCheck rejects uploads against
	// them, so without this job a tenant that deletes its objects stays
	// counted and eventually cannot write. Runs on the BYPASSRLS pool
	// because both `quotas` and `objects` are RLS'd — on the runtime pool
	// the reconcile statement would match zero rows and quietly no-op,
	// which is exactly the failure it is here to prevent.
	if cfg.Worker.Jobs.QuotaReconcile.Interval > 0 {
		out = append(out, &worker.QuotaReconciler{
			Store:    adapters.NewQuotaReconcileRepo(reaperPool),
			Interval: cfg.Worker.Jobs.QuotaReconcile.Interval,
			Logger:   l.Named("quota-reconciler"),
		})
	}

	// Quota alerts — announces a cap whose usage reached a threshold. On the
	// BYPASSRLS pool, as the reconciler above: it reads every tenant's quota.
	if cfg.Worker.Jobs.QuotaAlerts.Interval > 0 {
		out = append(out, &worker.QuotaAlerter{
			Store:      adapters.NewQuotaAlertRepo(reaperPool),
			Events:     worker.NewEventRecorder(l.Named("quota-alert-events")),
			Interval:   cfg.Worker.Jobs.QuotaAlerts.Interval,
			Thresholds: cfg.Worker.Jobs.QuotaAlerts.Thresholds,
			Logger:     l.Named("quota-alerter"),
		})
	}

	// Operations runner — dequeues PENDING rows from the operations
	// table and dispatches to per-type Executors. Without this every
	// BatchXxx RPC stages a row that never reaches a terminal state.
	// Disabled by setting interval to 0.
	if cfg.Worker.Jobs.Operations.Interval > 0 {
		opRepo := adapters.NewOperationRepo(reaperQ, reaperPool)
		// The executors act for one tenant — the runner scopes each one's
		// context to its operation's — so they read and write through the app
		// pool, where row-level security binds them to that tenant. Only the
		// runner and the reclaimer, which claim and reclaim across tenants,
		// keep the reaper pool. On the reaper pool an executor's writes by
		// object id alone were held to the tenant by nothing but the lookup
		// that produced the ids.
		appQ := sqlc.New(deps.Pool)
		appObjects := adapters.NewObjectRepo(appQ, deps.Pool)
		// Each object a batch changes is announced on its own transaction, as
		// the single-object RPCs announce theirs.
		batchEvents := worker.NewEventRecorder(l.Named("batch-events"))
		executors := map[string]operations.Executor{
			batchh.OpBatchDelete: &operations.BatchDeleteExecutor{
				Objects:     deps.Repos.Object,
				Transitions: deps.SM,
				// The hard-delete path, shared with the DeleteObject RPC. The
				// handler is built with no policy engine and no CEL filter on
				// purpose: out here there is no principal to authorize, and
				// the executor reaches it only through the narrow
				// operations.PermanentDeleter interface, which exposes
				// nothing that would need one. Events are wired because a
				// permanent delete emits paladin.object.deleted and
				// paladin.object.purged, and silence would be a regression
				// against the RPC path.
				Permanent: newPermanentDeleter(deps, appQ, deps.Pool, deps.SM, l),
				Erasures:  appObjects,
				Events:    batchEvents,
				Logger:    l.Named("batch-delete"),
			},
			batchh.OpBatchCopy: &operations.BatchCopyExecutor{
				Objects: deps.Repos.Object,
				// Routed: BatchCopy resolves (backend, bucket) per collection
				// and builds Locations carrying BackendID, so the router
				// dispatches each copy to the right backend.
				Storage:     s3adapter.NewObjectRouter(deps.Registry),
				Transitions: deps.SM,
				PendingTTL:  cfg.Limits.Presign.PutTTL,
				Limits:      cfg.Limits.UploadLimits(),
				Pending:     appObjects,
				Operations:  adapters.NewOperationRepo(appQ, deps.Pool),
				Events:      batchEvents,
				Logger:      l.Named("batch-copy"),
			},
			batchh.OpBatchUpdateTags: &operations.BatchUpdateTagsExecutor{
				Objects: deps.Repos.Object,
				Events:  batchEvents,
				Logger:  l.Named("batch-update-tags"),
			},
			batchh.OpBatchRestoreObjects: &operations.BatchRestoreExecutor{
				Objects:     deps.Repos.Object,
				Transitions: deps.SM,
				Events:      batchEvents,
				Logger:      l.Named("batch-restore"),
			},
		}
		out = append(out, &operations.Runner{
			Repo:      opRepo,
			Executors: executors,
			Interval:  cfg.Worker.Jobs.Operations.Interval,
			Logger:    l.Named("operations-runner"),
			// Heartbeat so StaleOperationReclaimer can tell a long batch from a
			// worker that died holding one.
			Toucher: opRepo,
		})

		// Reclaim operations abandoned by a worker that stopped between the
		// claim and the terminal write. Runs alongside the runner rather than
		// with the other housekeeping jobs because it is part of the queue's
		// own correctness, not retention.
		out = append(out, &worker.StaleOperationReclaimer{
			Repo:       opRepo,
			Interval:   cfg.Worker.Jobs.Housekeeping.Interval,
			StaleAfter: cfg.Worker.Jobs.Operations.StaleAfter,
			Logger:     l.Named("stale-operation-reclaimer"),
		})
	}

	// The storage migration (ADR-0015, ADR-0051). Always registered — it is
	// idle unless a tenant_storage_migrations row is active (the admin
	// MigrateTenantStorageLayout RPC creates one), so it needs no config
	// toggle.
	migCopier := storageCopier{s: deps.Storage.Object}
	out = append(out, &worker.StorageMigrationWorker{
		Repo:    adapters.NewStorageMigrationRepo(reaperQ, reaperPool),
		Copier:  migCopier,
		Deleter: migCopier, // the cleanup of the source copies
		Header:  migCopier, // a move's size check
		// A move compares the source's ETag with the row's, and the copy's
		// digest with the source's.
		Identity: migCopier,
		// No URL outlives max_ttl: a regenerated or part URL for the bucket
		// being emptied expires by its write deadline, max_ttl after the
		// first pass.
		WriteWindow:         cfg.Limits.Presign.MaxTTL,
		SourceCopyRetention: cfg.Worker.Jobs.StorageMigration.SourceCopyRetention,
		// A rolled-back migration keeps passing as long after it failed as a
		// completed one keeps its source before the cleanup: the bound both
		// give a request that read a binding before the switch.
		RollbackSettleWindow: cfg.Worker.Jobs.StorageMigration.SourceCopyRetention,
		Logger:               l.Named("storage-migration"),
	})

	return out
}

// newPermanentDeleter builds the object handler the BatchDelete executor uses
// for hard deletes. It is deliberately partial: no policy engine and no CEL
// filter, because the worker has no principal to authorize and the executor
// only ever reaches it through operations.PermanentDeleter, whose single
// method needs neither. The event producer is real — a permanent delete emits
// paladin.object.deleted inside the removal transaction and
// paladin.object.purged once the bytes are reclaimed, and a batch that went
// quiet where the RPC speaks would be a regression, not a shortcut.
func newPermanentDeleter(
	deps *SharedDeps,
	q *sqlc.Queries,
	pool *pgxpool.Pool,
	sm *statemachine.Transitioner,
	l *zap.Logger,
) *objecth.Handler {
	h := objecth.NewHandler(
		deps.Repos.Object,
		s3adapter.NewObjectRouter(deps.Registry),
		nil, // policy: nothing to authorize without a caller
		nil, // filter: PermanentDelete does not list
		sm,
		objecth.PresignConfig{},
	)
	h.SetEventProducer(worker.NewEventRecorder(l.Named("batch-delete-events")))
	h.SetLogger(l.Named("batch-delete"))
	return h
}
