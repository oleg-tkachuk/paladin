package metrics

import (
	"context"

	"connectrpc.com/connect/v2"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Domain instruments for the operations Paladin exists to perform.
//
// otelconnect already gives RED for every RPC — rate, errors, duration by
// method. That answers "is the service up" but not "is it doing its job":
// a presign that consistently returns PermissionDenied is a healthy-looking
// RPC and a broken product, and a budget that rejects every charge shows up
// as ResourceExhausted with no way to tell an exhausted tenant from a
// misconfigured one.
//
// So these count the decisions, not the calls. Each is deliberately
// low-cardinality: outcomes are bounded enums and tenant_id is the finest
// dimension, for the reason the api_token instruments already document —
// per-object or per-capability labels blow the exporter.
// Bucket boundaries for the duration histograms, in seconds.
//
// The SDK default (0, 5, 10, 25 … 10000) is sized for milliseconds. On a
// histogram in seconds it puts every presign and nearly every storage call in
// the first bucket, so a p95 read off it is an interpolation inside 0–5s — it
// read 4.75s for presigns that take a few milliseconds.
var (
	// requestBucketsSeconds suits one call on a request path: a presign, a
	// storage-backend operation. 1ms to 10s.
	requestBucketsSeconds = []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	// workerRunBucketsSeconds suits a background worker's tick, which ranges
	// from an idle no-op to a sweep over every tenant. 10ms to 10 minutes.
	workerRunBucketsSeconds = []float64{0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60, 120, 300, 600}
)

// newPresignDuration and newStorageCallDuration build the two request-path
// duration histograms. Constructors rather than inline calls so a test builds
// them with the same boundaries init does.
func newPresignDuration(m metric.Meter) (metric.Float64Histogram, error) {
	return m.Float64Histogram(
		"paladin_presign_duration_seconds",
		metric.WithDescription("Presign wall-clock duration, including bucket resolution and the policy decision."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(requestBucketsSeconds...),
	)
}

func newCapabilityCallDuration(m metric.Meter) (metric.Float64Histogram, error) {
	return m.Float64Histogram(
		"paladin_capability_call_duration_seconds",
		metric.WithDescription("Duration of a capability issuer, verifier or revoker call, as limes reports it."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(requestBucketsSeconds...),
	)
}

func newStorageCallDuration(m metric.Meter) (metric.Float64Histogram, error) {
	return m.Float64Histogram(
		"paladin_storage_call_duration_seconds",
		metric.WithDescription(
			"Storage-backend call duration, measured across the whole SDK "+
				"operation — retries included, because the caller waits for those too."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(requestBucketsSeconds...),
	)
}

var (
	meterDomain = otel.Meter("github.com/oleg-tkachuk/paladin/internal/metrics/domain")

	presignIssued  metric.Int64Counter
	presignSeconds metric.Float64Histogram

	capabilityAmount metric.Float64Histogram

	objectLockOps metric.Int64Counter

	// The four below answer "why", where otelconnect's RED answers "what".
	// Each was picked because the RPC-level signal shows the symptom and hides
	// the cause: a degrading object store looks like slow RPCs, a quota wall
	// looks like ResourceExhausted with no way to tell an exhausted tenant from
	// a misconfigured cap, a credential-stuffing run looks like ordinary Login
	// traffic, and an idempotency cache that stopped replaying looks like
	// nothing at all until a duplicate side effect turns up.
	storageCalls   metric.Int64Counter
	storageSeconds metric.Float64Histogram

	quotaDecisions         metric.Int64Counter
	quotaThresholdsReached metric.Int64Counter

	loginAttempts metric.Int64Counter

	idempotencyLookups metric.Int64Counter
	capabilityCalls    metric.Int64Counter
	capabilitySeconds  metric.Float64Histogram

	// objectSideEffectFailures counts the writes an object's transition owes
	// after it committed — a version, a delete marker, quota, a storage
	// cleanup — that failed. The transition stands, so nothing else fails:
	// a version history that never filled showed only as a log line.
	objectSideEffectFailures metric.Int64Counter
)

func init() {
	var err error
	if presignIssued, err = meterDomain.Int64Counter(
		"paladin_presign_total",
		metric.WithDescription(
			"Presign requests by operation (get|put|post|part) and outcome. Paladin never "+
				"proxies bytes, so this is the closest thing to a throughput signal "+
				"the control plane has."),
	); err != nil {
		otel.Handle(err)
	}
	if presignSeconds, err = newPresignDuration(meterDomain); err != nil {
		otel.Handle(err)
	}
	if capabilityCalls, err = meterDomain.Int64Counter(
		"paladin_capability_calls_total",
		metric.WithDescription(
			"Capability issuer, verifier and revoker calls by component, operation, "+
				"outcome (ok|refused|failed) and limes code: a rise in refusals of one code "+
				"is a client problem, any failure the server's."),
	); err != nil {
		otel.Handle(err)
	}
	if capabilitySeconds, err = newCapabilityCallDuration(meterDomain); err != nil {
		otel.Handle(err)
	}
	if capabilityAmount, err = meterDomain.Float64Histogram(
		"paladin_capability_charge_amount",
		metric.WithDescription("Amount per successful charge, in the capability's unit. "+
			"Charge attempts by outcome are limes's own, limes_charge_decisions_total."),
		metric.WithUnit("1"),
	); err != nil {
		otel.Handle(err)
	}
	if objectLockOps, err = meterDomain.Int64Counter(
		"paladin_object_lock_operations_total",
		metric.WithDescription(
			"Object-lock writes by operation (retention|legal_hold), mode and outcome. "+
				"A COMPLIANCE retention cannot be shortened by anyone, so each one is "+
				"an irreversible commitment of storage — worth counting on its own."),
	); err != nil {
		otel.Handle(err)
	}
	if storageCalls, err = meterDomain.Int64Counter(
		"paladin_storage_calls_total",
		metric.WithDescription(
			"Calls to a storage backend by SDK operation and outcome (ok|error). "+
				"Paladin never proxies bytes, so when an object store degrades the "+
				"only thing the RPC layer shows is latency it cannot attribute."),
	); err != nil {
		otel.Handle(err)
	}
	if storageSeconds, err = newStorageCallDuration(meterDomain); err != nil {
		otel.Handle(err)
	}
	if quotaThresholdsReached, err = meterDomain.Int64Counter(
		"paladin_quota_thresholds_reached_total",
		metric.WithDescription(
			"paladin.quota.threshold_reached events recorded, by scope "+
				"(tenant|bucket), cap and threshold percent."),
	); err != nil {
		otel.Handle(err)
	}
	if quotaDecisions, err = meterDomain.Int64Counter(
		"paladin_quota_decisions_total",
		metric.WithDescription(
			"Quota enforcement decisions by scope (tenant|bucket) and outcome "+
				"(allowed|rejected). A tenant at its cap and a tenant with a cap set "+
				"to the wrong number are the same ResourceExhausted to the RPC layer."),
	); err != nil {
		otel.Handle(err)
	}
	if loginAttempts, err = meterDomain.Int64Counter(
		"paladin_login_attempts_total",
		metric.WithDescription(
			"Login attempts by outcome (ok|invalid_credentials|audience_denied|"+
				"invalid_argument|error). The failure RATE is the signal — a "+
				"credential-stuffing run is ordinary Login traffic to otelconnect."),
	); err != nil {
		otel.Handle(err)
	}
	if objectSideEffectFailures, err = meterDomain.Int64Counter(
		ObjectSideEffectFailuresMetric,
		metric.WithDescription(
			"Writes an object's committed transition owed and did not make, by effect "+
				"(version history|delete marker|quota usage|storage cleanup). Any is a "+
				"gap the transition left behind: a version missing from the history, "+
				"quota drifting until the reconciler, bytes left in storage."),
	); err != nil {
		otel.Handle(err)
	}
	if idempotencyLookups, err = meterDomain.Int64Counter(
		"paladin_idempotency_lookups_total",
		metric.WithDescription(
			"Idempotency-key lookups by outcome (replayed|miss|unreplayable|refused|key_reused). "+
				"`unreplayable` means the key WAS cached but the response could not "+
				"be reconstructed, so the handler ran a second time — the one outcome "+
				"here that can produce a duplicate side effect. `key_reused` is a key "+
				"sent again with a different request, refused rather than replayed."),
	); err != nil {
		otel.Handle(err)
	}
}

// The op label of paladin_presign_total: which kind of URL was signed.
const (
	PresignOpGet  = "get"
	PresignOpPut  = "put"
	PresignOpPost = "post" // a browser form upload, the POST policy transport
	PresignOpPart = "part"
)

// PresignOutcomeOK is the outcome label of a presign that produced a URL.
const PresignOutcomeOK = "ok"

// PresignOutcome maps a presign's error to its outcome label: ok, or the
// Connect code of the failure. The code is the right granularity: it separates
// "denied by policy" from "no such object" from "budget exhausted" — three
// different operational problems — without admitting the unbounded set of
// error strings.
func PresignOutcome(err error) string {
	if err == nil {
		return PresignOutcomeOK
	}
	return connect.CodeOf(err).String()
}

// RecordPresign counts one presign and its latency. op is one of the
// PresignOp* constants; outcome is PresignOutcome of the call's error.
func RecordPresign(ctx context.Context, op, outcome string, seconds float64) {
	if presignIssued == nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("op", op),
		attribute.String("outcome", outcome),
	)
	presignIssued.Add(ctx, 1, attrs)
	if presignSeconds != nil {
		presignSeconds.Record(ctx, seconds, attrs)
	}
}

// The outcomes of a capability call, as RecordCapabilityCall counts them.
const (
	CapabilityCallOK      = "ok"
	CapabilityCallRefused = "refused"
	CapabilityCallFailed  = "failed"
)

// RecordCapabilityCall counts one call of a capability component — the
// issuer, the verifier or the revoker — and records its duration. code is
// limes' code of a refusal or failure, empty for none; it is a closed set, so
// it bounds the series.
func RecordCapabilityCall(ctx context.Context, component, operation, outcome, code string, seconds float64) {
	if capabilityCalls == nil {
		return
	}
	attrs := []attribute.KeyValue{
		attribute.String("component", component),
		attribute.String("operation", operation),
		attribute.String("outcome", outcome),
	}
	capabilityCalls.Add(ctx, 1, metric.WithAttributes(append(attrs, attribute.String("code", code))...))
	if capabilitySeconds != nil {
		capabilitySeconds.Record(ctx, seconds, metric.WithAttributes(attrs...))
	}
}

// RecordCapabilityChargeAmount records the amount of a successful charge.
// Charge attempts by outcome, refused ones among them, are limes's own
// (otelmetric's limes.charge.decisions); limes counts only the amounts'
// sum, so the distribution of one charge is Paladin's. A refused charge has
// no amount, and folding zeros in would drag it toward a number nobody spent.
func RecordCapabilityChargeAmount(ctx context.Context, tenantID string, amount float64) {
	if capabilityAmount == nil {
		return
	}
	var attrs []attribute.KeyValue
	if tenantID != "" {
		attrs = append(attrs, attribute.String("tenant_id", tenantID))
	}
	capabilityAmount.Record(ctx, amount, metric.WithAttributes(attrs...))
}

// RecordObjectLock counts an object-lock write. mode is GOVERNANCE,
// COMPLIANCE, or "" for a legal-hold toggle that names no mode.
func RecordObjectLock(ctx context.Context, op, mode, outcome string) {
	if objectLockOps == nil {
		return
	}
	attrs := []attribute.KeyValue{
		attribute.String("op", op),
		attribute.String("outcome", outcome),
	}
	if mode != "" {
		attrs = append(attrs, attribute.String("mode", mode))
	}
	objectLockOps.Add(ctx, 1, metric.WithAttributes(attrs...))
}

// RecordStorageCall counts one storage-backend call and its duration. op is
// the SDK operation name (HeadObject, CreateBucket, …); outcome is ok|error.
//
// backendID is the label an operator actually needs — "which store is slow" —
// and it is empty when the client was built outside the registry (the probe
// path constructs one ad hoc). Omitted rather than defaulted in that case, for
// the same reason tenant_id is: a made-up value in a dashboard is worse than a
// missing one.
func RecordStorageCall(ctx context.Context, backendID, op, outcome string, seconds float64) {
	if storageCalls == nil {
		return
	}
	attrs := []attribute.KeyValue{
		attribute.String("op", op),
		attribute.String("outcome", outcome),
	}
	if backendID != "" {
		attrs = append(attrs, attribute.String("backend_id", backendID))
	}
	storageCalls.Add(ctx, 1, metric.WithAttributes(attrs...))
	if storageSeconds != nil {
		storageSeconds.Record(ctx, seconds, metric.WithAttributes(attrs...))
	}
}

// RecordQuotaDecision counts one enforcement decision. scope is tenant|bucket;
// outcome is allowed|rejected.
//
// Only decisions are counted. A request with no quota row, or one the
// interceptor does not gate, made no decision — counting those as "allowed"
// would bury the real allow/reject ratio under traffic the quota system never
// looked at.
func RecordQuotaDecision(ctx context.Context, tenantID, scope, outcome string) {
	if quotaDecisions == nil {
		return
	}
	attrs := []attribute.KeyValue{
		attribute.String("scope", scope),
		attribute.String("outcome", outcome),
	}
	if tenantID != "" {
		attrs = append(attrs, attribute.String("tenant_id", tenantID))
	}
	quotaDecisions.Add(ctx, 1, metric.WithAttributes(attrs...))
}

// RecordQuotaThresholdReached counts one announced threshold. It names no
// tenant: the event does, and a tenant label would add a series per tenant.
func RecordQuotaThresholdReached(ctx context.Context, scope, quotaCap string, threshold int) {
	if quotaThresholdsReached == nil {
		return
	}
	quotaThresholdsReached.Add(ctx, 1, metric.WithAttributes(
		attribute.String("scope", scope),
		attribute.String("cap", quotaCap),
		attribute.Int("threshold", threshold),
	))
}

// RecordLoginAttempt counts one login by outcome.
//
// Deliberately carries no subject and no tenant. The useful signal is the
// failure rate, and a per-subject label would be both unbounded and a record
// of who is being targeted — which is exactly the data an attacker would like
// out of a metrics endpoint.
func RecordLoginAttempt(ctx context.Context, outcome string) {
	if loginAttempts == nil {
		return
	}
	loginAttempts.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

// ObjectSideEffectFailuresMetric is the counter RecordObjectSideEffectFailure
// adds to, as the PaladinObjectSideEffectsFailing alert queries it.
const ObjectSideEffectFailuresMetric = "paladin_object_side_effect_failures_total"

// RecordObjectSideEffectFailure counts one write an object's committed
// transition owed and did not make. effect names which, from a closed set the
// handlers define; nothing per object or tenant, which the log line carries.
func RecordObjectSideEffectFailure(ctx context.Context, effect string) {
	if objectSideEffectFailures == nil {
		return
	}
	objectSideEffectFailures.Add(ctx, 1, metric.WithAttributes(attribute.String("effect", effect)))
}

// RecordIdempotencyLookup counts one key lookup by outcome:
// replayed|miss|unreplayable|refused|key_reused.
//
// method is the RPC procedure, which is bounded by the service surface — the
// KEY is not, and never becomes a label.
func RecordIdempotencyLookup(ctx context.Context, method, outcome string) {
	if idempotencyLookups == nil {
		return
	}
	attrs := []attribute.KeyValue{attribute.String("outcome", outcome)}
	if method != "" {
		attrs = append(attrs, attribute.String("method", method))
	}
	idempotencyLookups.Add(ctx, 1, metric.WithAttributes(attrs...))
}
