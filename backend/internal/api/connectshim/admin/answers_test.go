package admin

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/audith"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/backendh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/billingh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/bucketh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/collectionh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/policyh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/systemh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/tenanth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/shimtest"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/health"
	"github.com/oleg-tkachuk/paladin/backend/internal/platformstats"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/replay"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// ansID identifies what the answering doubles return.
var ansID = uuid.MustParse("99999999-9999-4999-8999-999999999999")

const nextPage = "next-page"

type answeringAudit struct{ failingAudit }

func (answeringAudit) ExportAuditLog(context.Context, string) (*audith.ExportAuditLogResult, error) {
	return &audith.ExportAuditLogResult{Entries: []admindomain.AuditEntry{{EntryID: ansID}}}, nil
}
func (answeringAudit) GetAuditLogEntry(context.Context, uuid.UUID) (*admindomain.AuditEntry, error) {
	return &admindomain.AuditEntry{EntryID: ansID}, nil
}
func (answeringAudit) ListAuditLog(context.Context, admindomain.ListAuditArgs, string) ([]admindomain.AuditEntry, string, error) {
	return []admindomain.AuditEntry{{EntryID: ansID}}, nextPage, nil
}

type answeringBackend struct{}

func (answeringBackend) backend() (*admindomain.StorageBackend, error) {
	return &admindomain.StorageBackend{BackendID: "answered-backend"}, nil
}
func (a answeringBackend) CreateBackend(context.Context, admindomain.StorageBackend) (*admindomain.StorageBackend, error) {
	return a.backend()
}
func (answeringBackend) DeleteBackend(context.Context, string, int64) error { return nil }
func (a answeringBackend) GetBackend(context.Context, string) (*admindomain.StorageBackend, error) {
	return a.backend()
}
func (answeringBackend) ListBackends(context.Context, int32, string, string) ([]admindomain.StorageBackend, string, error) {
	return []admindomain.StorageBackend{{BackendID: "answered-backend"}}, nextPage, nil
}
func (a answeringBackend) RotateCredentials(context.Context, string, string, time.Duration) (*admindomain.StorageBackend, error) {
	return a.backend()
}
func (a answeringBackend) SetBackendEnabled(context.Context, string, bool, int64) (*admindomain.StorageBackend, error) {
	return a.backend()
}
func (a answeringBackend) SetBackendMaintenance(context.Context, string, bool, int64) (*admindomain.StorageBackend, error) {
	return a.backend()
}
func (a answeringBackend) SetBackendReadOnly(context.Context, string, bool, int64) (*admindomain.StorageBackend, error) {
	return a.backend()
}
func (answeringBackend) TestBackend(context.Context, string) (*backendh.TestBackendOutput, error) {
	return &backendh.TestBackendOutput{ErrorMessage: "connection refused", LatencyMs: 17}, nil
}
func (a answeringBackend) UpdateBackend(context.Context, admindomain.StorageBackend, int64, []string) (*admindomain.StorageBackend, error) {
	return a.backend()
}

type answeringBilling struct{}

func (answeringBilling) GetTenantSummary(context.Context, uuid.UUID, time.Time, time.Time) (*billingh.Summary, error) {
	return &billingh.Summary{UnitCode: "EUR", ChargeCount: 7, TopActors: []billingh.TopEntry{{Label: "top-actor"}}}, nil
}
func (answeringBilling) series() billingh.TimeSeries {
	return billingh.TimeSeries{UnitCode: "EUR", Buckets: []billingh.TimeBucket{{Start: time.Now(), ChargeCount: 7}}}
}
func (a answeringBilling) GetTenantTimeSeries(context.Context, uuid.UUID, time.Time, time.Time, string) (*billingh.TimeSeries, error) {
	s := a.series()
	return &s, nil
}
func (a answeringBilling) GetPlatformTimeSeries(context.Context, time.Time, time.Time, string) (*billingh.TimeSeries, error) {
	s := a.series()
	return &s, nil
}
func (answeringBilling) ListTenantSpend(context.Context, time.Time, time.Time, int) ([]billingh.TenantSpend, bool, error) {
	return []billingh.TenantSpend{{TenantID: ansID, UnitCode: "EUR"}}, false, nil
}
func (a answeringBilling) ListTenantTimeSeries(context.Context, []uuid.UUID, time.Time, time.Time, string) ([]billingh.TenantSeries, error) {
	return []billingh.TenantSeries{{TenantID: ansID, Series: a.series()}}, nil
}
func (answeringBilling) Currency(context.Context) (string, error) { return "EUR", nil }

type answeringBucket struct{}

func (answeringBucket) bucket() (*admindomain.Bucket, error) {
	return &admindomain.Bucket{BackendID: "primary", BucketName: "answered-bucket"}, nil
}
func (answeringBucket) buckets() ([]admindomain.Bucket, string, error) {
	return []admindomain.Bucket{{BackendID: "primary", BucketName: "answered-bucket"}}, nextPage, nil
}
func (a answeringBucket) CreateBucket(context.Context, bucketh.CreateBucketInput) (*admindomain.Bucket, error) {
	return a.bucket()
}
func (answeringBucket) DeleteBucket(context.Context, bucketh.DeleteBucketInput) error { return nil }
func (a answeringBucket) GetBucket(context.Context, string, string) (*admindomain.Bucket, error) {
	return a.bucket()
}
func (a answeringBucket) ListAccessibleBuckets(context.Context, uuid.UUID, int32, string, string) ([]admindomain.Bucket, string, error) {
	return a.buckets()
}
func (a answeringBucket) ListBuckets(context.Context, admindomain.ListBucketsArgs) ([]admindomain.Bucket, string, error) {
	return a.buckets()
}
func (a answeringBucket) SetLifecycleRules(context.Context, string, string, []admindomain.LifecycleRule, int64) (*admindomain.Bucket, error) {
	return a.bucket()
}
func (a answeringBucket) SetObjectLock(context.Context, string, string, admindomain.ObjectLockConfig, int64) (*admindomain.Bucket, error) {
	return a.bucket()
}
func (a answeringBucket) SetPolicy(context.Context, string, string, string, int64) (*admindomain.Bucket, error) {
	return a.bucket()
}
func (a answeringBucket) SetReplication(context.Context, string, string, admindomain.BucketReplication, int64) (*admindomain.Bucket, error) {
	return a.bucket()
}
func (a answeringBucket) SetVersioning(context.Context, string, string, admindomain.BucketVersioning, int64) (*admindomain.Bucket, error) {
	return a.bucket()
}
func (a answeringBucket) UpdateBucket(context.Context, bucketh.UpdateBucketInput) (*admindomain.Bucket, error) {
	return a.bucket()
}

// GrantBucket answers the grant it was asked for.
func (answeringBucket) GrantBucket(_ context.Context, _, _ string, tenantID uuid.UUID) (admindomain.BucketGrant, error) {
	return admindomain.BucketGrant{TenantID: tenantID, GrantedBy: "granter", GrantedAt: time.Now()}, nil
}
func (answeringBucket) RevokeBucketGrant(context.Context, string, string, uuid.UUID) error {
	return nil
}
func (answeringBucket) ListBucketGrants(context.Context, string, string) ([]admindomain.BucketGrant, error) {
	return []admindomain.BucketGrant{{TenantID: ansID, GrantedBy: "granter"}, {TenantID: reqTenant}}, nil
}
func (answeringBucket) ListFailedReplicas(context.Context, admindomain.ListFailedReplicasArgs, string) ([]admindomain.FailedReplica, *admindomain.ReplicaLocation, error) {
	return []admindomain.FailedReplica{{ReplicaLocation: admindomain.ReplicaLocation{TenantID: ansID, Key: "failed-key"}}}, nil, nil
}
func (answeringBucket) RedriveReplica(context.Context, string, string, admindomain.ReplicaLocation) (int64, error) {
	return 1, nil
}
func (answeringBucket) RedriveFailedReplicas(context.Context, string, string) (int64, error) {
	return 23, nil
}

type answeringCollection struct{}

func (answeringCollection) collection() (*collectionh.Collection, error) {
	return &collectionh.Collection{TenantID: reqTenant, Collection: "answered-collection"}, nil
}
func (a answeringCollection) BindCollectionToBucket(context.Context, uuid.UUID, string, string, int64) (*collectionh.Collection, error) {
	return a.collection()
}
func (a answeringCollection) CreateCollection(context.Context, collectionh.CreateCollectionArgs) (*collectionh.Collection, error) {
	return a.collection()
}
func (answeringCollection) DeleteCollection(context.Context, uuid.UUID, string, int64) error {
	return nil
}
func (a answeringCollection) GetCollection(context.Context, uuid.UUID, string) (*collectionh.Collection, error) {
	return a.collection()
}
func (answeringCollection) ListCollections(context.Context, collectionh.ListCollectionsArgs) ([]collectionh.Collection, string, error) {
	return []collectionh.Collection{{TenantID: reqTenant, Collection: "answered-collection"}}, nextPage, nil
}
func (a answeringCollection) UpdateCollection(context.Context, collectionh.UpdateCollectionArgs) (*collectionh.Collection, error) {
	return a.collection()
}

type answeringEventSubscription struct{}

func (answeringEventSubscription) subscription() (*admindomain.EventSubscription, error) {
	return &admindomain.EventSubscription{SubscriptionID: ansID, TenantID: reqTenant, SinkKind: "http"}, nil
}
func (a answeringEventSubscription) Create(context.Context, admindomain.EventSubscription) (*admindomain.EventSubscription, error) {
	return a.subscription()
}
func (answeringEventSubscription) Delete(context.Context, uuid.UUID, uuid.UUID, int64) error {
	return nil
}
func (a answeringEventSubscription) Get(context.Context, uuid.UUID, uuid.UUID) (*admindomain.EventSubscription, error) {
	return a.subscription()
}
func (answeringEventSubscription) List(context.Context, admindomain.ListEventSubscriptionsArgs) ([]admindomain.EventSubscription, string, error) {
	return []admindomain.EventSubscription{{SubscriptionID: ansID, TenantID: reqTenant, SinkKind: "http"}}, nextPage, nil
}
func (answeringEventSubscription) TestSubscription(context.Context, uuid.UUID, uuid.UUID) error {
	return nil
}
func (answeringEventSubscription) RedriveFailedDeliveries(context.Context, uuid.UUID, uuid.UUID) (int64, error) {
	return 23, nil
}
func (a answeringEventSubscription) Update(context.Context, uuid.UUID, admindomain.EventSubscription, int64, []string) (*admindomain.EventSubscription, error) {
	return a.subscription()
}

type answeringOperation struct{ failingOperation }

func (answeringOperation) CancelOperation(context.Context, uuid.UUID) error { return nil }
func (answeringOperation) GetOperation(context.Context, uuid.UUID) (*operationh.Operation, error) {
	return &operationh.Operation{OperationID: ansID, TenantID: reqTenant}, nil
}
func (answeringOperation) DismissOperations(context.Context, []uuid.UUID) (int64, error) {
	return 23, nil
}
func (answeringOperation) ListOperations(context.Context, operationh.ListInput) ([]operationh.Operation, string, error) {
	return []operationh.Operation{{OperationID: ansID, TenantID: reqTenant}}, nextPage, nil
}

type answeringPolicy struct{}

func (answeringPolicy) GetEffectivePolicy(context.Context, string, uuid.UUID) (*policyh.EffectivePolicyOutput, error) {
	return &policyh.EffectivePolicyOutput{
		MergedCedarPolicy: "merged-policy",
		Layers:            []policyh.PolicyLayer{{Source: "tenant-layer", CedarPolicy: "layer-policy"}},
	}, nil
}
func (answeringPolicy) SimulateAuthz(context.Context, policyh.SimulateAuthzInput) (*policyh.SimulateAuthzOutput, error) {
	return &policyh.SimulateAuthzOutput{Allowed: true, Explanation: "because"}, nil
}
func (answeringPolicy) ValidatePolicy(context.Context, string) (*policyh.ValidateOutput, error) {
	return &policyh.ValidateOutput{Diagnostics: []policyh.Diagnostic{{Severity: "error", Message: "unexpected token"}}}, nil
}
func (answeringPolicy) ListPolicyVersions(context.Context, string, int32, string) (policyh.VersionsPage, error) {
	return policyh.VersionsPage{Versions: []policyh.Version{{Version: 23, CedarPolicy: "old-policy"}}, NextPageToken: nextPage}, nil
}

func (answeringPolicy) ReplayPolicy(context.Context, policyh.ReplayInput) (*policyh.ReplayOutput, error) {
	return &policyh.ReplayOutput{Report: replay.Report{
		Changes:  []replay.Change{{TenantID: reqTenant, Principal: "nightly-export", Calls: 4242}},
		Coverage: replay.Coverage{InputsReplayed: 23},
	}}, nil
}

type answeringQuota struct{}

func (answeringQuota) quota() (*admindomain.Quota, error) {
	return &admindomain.Quota{QuotaID: ansID, TenantID: reqTenant, UsageTotalBytes: 4242}, nil
}
func (a answeringQuota) GetBucketQuota(context.Context, string, string) (*admindomain.Quota, error) {
	return a.quota()
}
func (a answeringQuota) GetTenantQuota(context.Context, uuid.UUID) (*admindomain.Quota, error) {
	return a.quota()
}
func (answeringQuota) ResetUsage(context.Context, uuid.UUID) error { return nil }
func (a answeringQuota) SetQuota(context.Context, admindomain.Quota, []string) (*admindomain.Quota, error) {
	return a.quota()
}

type answeringSystem struct{}

func (answeringSystem) DispatcherStats(context.Context) (*worker.DeliveryStats, bool, error) {
	return &worker.DeliveryStats{Failed: 23, Subscriptions: []worker.SubscriptionDelivStat{{SubscriptionID: ansID.String(), LastError: "sink down"}}}, true, nil
}
func (answeringSystem) MarshalRedacted(context.Context) (string, string, string, error) {
	return "config-yaml", "defaults-yaml", "/etc/paladin.yaml", nil
}
func (answeringSystem) PlatformStats(context.Context, platformstats.TenantPage) (*systemh.PlatformStatsResult, error) {
	return &systemh.PlatformStatsResult{
		ControlPlane: &platformstats.ControlPlane{Users: platformstats.UserCensus{Total: 4242}},
		RLSAvailable: true,
		RLS: &platformstats.RLSCensus{Objects: platformstats.ObjectCensus{
			States:  []platformstats.StateStat{{State: "AVAILABLE", Count: 5}},
			Tenants: []platformstats.TenantStat{{TenantID: ansID.String()}},
		}},
		TenantNames: map[string]systemh.TenantName{ansID.String(): {Slug: "acme"}},
	}, nil
}
func (answeringSystem) PlatformStatsTenants(context.Context, platformstats.Signal, platformstats.TenantPage) (*systemh.SignalTenantsResult, error) {
	return &systemh.SignalTenantsResult{
		Tenants:     &platformstats.SignalTenants{Tenants: []platformstats.TenantCount{{TenantID: ansID.String(), Count: 23}}},
		TenantNames: map[string]systemh.TenantName{ansID.String(): {Slug: "acme"}},
	}, nil
}
func (answeringSystem) PlatformHealth(context.Context) []health.Snapshot {
	return []health.Snapshot{{Role: "worker", CheckedAt: time.Now()}}
}

type answeringTenant struct{}

func (answeringTenant) tenant() (*tenanth.Tenant, error) {
	return &tenanth.Tenant{TenantID: reqTenant, Slug: "answered-tenant"}, nil
}
func (answeringTenant) migration() (*tenanth.StorageMigration, error) {
	return &tenanth.StorageMigration{TenantID: reqTenant, TargetBucketName: "answered-target"}, nil
}
func (answeringTenant) binding() (*tenanth.DefaultBinding, error) {
	return &tenanth.DefaultBinding{TenantID: reqTenant, BackendName: "primary", BucketName: "answered-bucket"}, nil
}
func (answeringTenant) ClearDefaultBinding(context.Context, uuid.UUID) error { return nil }
func (a answeringTenant) CreateTenant(context.Context, tenanth.CreateTenantArgs) (*tenanth.Tenant, error) {
	return a.tenant()
}
func (answeringTenant) DeleteTenant(context.Context, uuid.UUID, int64) error { return nil }
func (a answeringTenant) GetDefaultBinding(context.Context, uuid.UUID) (*tenanth.DefaultBinding, error) {
	return a.binding()
}
func (a answeringTenant) GetTenant(context.Context, uuid.UUID) (*tenanth.Tenant, error) {
	return a.tenant()
}
func (a answeringTenant) GetTenantBySlug(context.Context, string) (*tenanth.Tenant, error) {
	return a.tenant()
}
func (a answeringTenant) GetTenantStorageMigration(context.Context, uuid.UUID) (*tenanth.StorageMigration, error) {
	return a.migration()
}
func (a answeringTenant) CancelTenantStorageMigration(context.Context, uuid.UUID, int64) (*tenanth.StorageMigration, error) {
	return a.migration()
}
func (answeringTenant) ListTenants(context.Context, tenanth.ListTenantsArgs, string) ([]tenanth.Tenant, string, error) {
	return []tenanth.Tenant{{TenantID: reqTenant, Slug: "answered-tenant"}}, nextPage, nil
}
func (a answeringTenant) MigrateTenantStorageLayout(context.Context, uuid.UUID, string, int64) (*tenanth.StorageMigration, error) {
	return a.migration()
}
func (answeringTenant) PurgeTenant(context.Context, uuid.UUID) error { return nil }
func (answeringTenant) PreviewPurgeTenant(context.Context, uuid.UUID) (*tenanth.PurgePreview, error) {
	return &tenanth.PurgePreview{CapabilityCount: 4242}, nil
}
func (answeringTenant) ListRetiredTenantSlugs(context.Context, int32, string) (tenanth.RetiredSlugPage, error) {
	return tenanth.RetiredSlugPage{Slugs: []tenanth.RetiredSlug{{Slug: "retired-slug"}}, NextToken: nextPage}, nil
}
func (answeringTenant) ReleaseTenantSlug(context.Context, string) error { return nil }
func (a answeringTenant) RestoreTenant(context.Context, uuid.UUID) (*tenanth.Tenant, error) {
	return a.tenant()
}
func (a answeringTenant) SetDefaultBinding(context.Context, uuid.UUID, string) (*tenanth.DefaultBinding, error) {
	return a.binding()
}
func (a answeringTenant) UpdateTenant(context.Context, tenanth.UpdateTenantArgs) (*tenanth.Tenant, error) {
	return a.tenant()
}

func TestAdminShimsCarryTheHandlersAnswer(t *testing.T) {
	ctx := auth.WithPrincipal(t.Context(), &auth.Principal{Subject: "tester", TenantID: reqTenant})
	requests := adminRequests()
	id := ansID.String()
	backend := []string{"answered-backend"}
	bucket := []string{"storageBackends/primary/buckets/answered-bucket"}
	collection := []string{"answered-collection"}
	tenant := []string{"answered-tenant"}
	migration := []string{"answered-target"}
	for name, tc := range map[string]struct {
		server  any
		answers shimtest.Answers
	}{
		"Audit": {&AuditServer{H: answeringAudit{}}, shimtest.Answers{
			"ListAuditLog":     {id, nextPage},
			"GetAuditLogEntry": {id},
			"ExportAuditLog":   {ansID.String()},
		}},
		"Backend": {&BackendServer{H: answeringBackend{}}, shimtest.Answers{
			"CreateBackend":         backend,
			"GetBackend":            backend,
			"ListBackends":          {"answered-backend", nextPage},
			"UpdateBackend":         backend,
			"DeleteBackend":         nil,
			"RotateCredentials":     backend,
			"TestBackend":           {"connection refused", "17"},
			"SetBackendEnabled":     backend,
			"SetBackendReadOnly":    backend,
			"SetBackendMaintenance": backend,
		}},
		"Billing": {&BillingServer{H: answeringBilling{}, Tenants: &fakeNames{names: map[uuid.UUID]tenanth.Name{ansID: {Slug: "acme"}}}}, shimtest.Answers{
			"GetTenantSummary":      {"EUR", "top-actor"},
			"GetTenantTimeSeries":   {"EUR", "7"},
			"GetPlatformTimeSeries": {"EUR", "7"},
			"ListTenantTimeSeries":  {id, "EUR"},
			"ListTenantSpend":       {id, "acme", "EUR"},
			"GetBillingSettings":    {"EUR"},
		}},
		"Bucket": {&BucketServer{H: answeringBucket{}}, shimtest.Answers{
			"CreateBucket":          bucket,
			"GetBucket":             bucket,
			"ListBuckets":           {bucket[0], nextPage},
			"ListAccessibleBuckets": {bucket[0], nextPage},
			"UpdateBucket":          bucket,
			"DeleteBucket":          nil,
			"SetBucketPolicy":       bucket,
			"SetLifecycleRules":     bucket,
			"SetObjectLock":         bucket,
			"SetVersioning":         bucket,
			"SetReplication":        bucket,
			"ListFailedReplicas":    {id, "failed-key"},
			"RedriveReplicas":       {"23"},
			"GrantBucket":           {"storageBackends/primary/buckets/b1", reqTenant.String(), "granter"},
			"RevokeBucketGrant":     nil,
			"ListBucketGrants":      {"storageBackends/primary/buckets/b1", id, reqTenant.String(), "granter"},
		}},
		"Collection": {&CollectionServer{H: answeringCollection{}, bindings: failingBindings{}}, shimtest.Answers{
			"CreateCollection":       collection,
			"GetCollection":          collection,
			"ListCollections":        {"answered-collection", nextPage},
			"UpdateCollection":       collection,
			"DeleteCollection":       nil,
			"SetCollectionPolicy":    collection,
			"BindCollectionToBucket": collection,
		}},
		"EventSubscription": {&EventSubscriptionServer{H: answeringEventSubscription{}, Tenants: failingTenant{}}, shimtest.Answers{
			"CreateSubscription":      {id},
			"GetSubscription":         {id},
			"ListSubscriptions":       {id, nextPage},
			"UpdateSubscription":      {id},
			"DeleteSubscription":      nil,
			"TestSubscription":        {"true"},
			"RedriveFailedDeliveries": {"23"},
		}},
		"Operation": {&OperationServer{H: answeringOperation{}}, shimtest.Answers{
			"GetOperation":      {"operations/" + id},
			"ListOperations":    {"operations/" + id, nextPage},
			"CancelOperation":   {"operations/" + id},
			"DismissOperations": {"23"},
		}},
		"Policy": {&PolicyServer{H: answeringPolicy{}}, shimtest.Answers{
			"Validate":           {"unexpected token"},
			"SimulateAuthz":      {"true", "because"},
			"GetEffectivePolicy": {"merged-policy", "tenant-layer", "layer-policy"},
			"ListPolicyVersions": {"23", "old-policy", nextPage},
			"ReplayPolicy":       {"nightly-export", "4242", "23"},
		}},
		"Quota": {&QuotaServer{H: answeringQuota{}}, shimtest.Answers{
			"GetQuota":   {"4242"},
			"SetQuota":   {"4242"},
			"ResetUsage": {"4242"},
		}},
		"System": {&SystemServer{H: answeringSystem{}}, shimtest.Answers{
			"GetConfig":                {"config-yaml", "defaults-yaml", "/etc/paladin.yaml"},
			"GetDispatcherStats":       {id, "23", "sink down"},
			"GetPlatformStats":         {"4242", id, "acme", "AVAILABLE"},
			"GetPlatformHealth":        {"worker"},
			"ListPlatformStatsTenants": {id, "acme", "23"},
		}},
		"Tenant": {&TenantServer{H: answeringTenant{}}, shimtest.Answers{
			"CreateTenant":                 tenant,
			"GetTenant":                    tenant,
			"UpdateTenant":                 tenant,
			"DeleteTenant":                 nil,
			"ListTenants":                  {"answered-tenant", nextPage},
			"SetInheritedPolicy":           tenant,
			"RestoreTenant":                tenant,
			"PurgeTenant":                  nil,
			"PreviewPurgeTenant":           {"4242"},
			"MigrateTenantStorageLayout":   migration,
			"GetTenantStorageMigration":    migration,
			"CancelTenantStorageMigration": migration,
			"GetTenantDefaultBinding":      bucket,
			"SetTenantDefaultBinding":      bucket,
			"ClearTenantDefaultBinding":    nil,
			"ListRetiredTenantSlugs":       {"retired-slug", nextPage},
			"ReleaseTenantSlug":            nil,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			shimtest.CarriesAnswers(ctx, t, tc.server, requests[name], tc.answers)
		})
	}
}
