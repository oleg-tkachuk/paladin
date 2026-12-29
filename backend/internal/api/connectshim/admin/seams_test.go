package admin

import (
	"errors"
	"testing"
	"uuid"

	"context"
	"time"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/audith"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/backendh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/billingh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/bucketh"
	objectkey "github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/collectionh"
	policyh "github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/policyh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/systemh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/tenanth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/health"
	"github.com/oleg-tkachuk/paladin/backend/internal/platformstats"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
)

// The property, for every handler-backed server in this package: a handler
// failure must reach the caller AS a failure, wrapping the original.
//
// A shim that swallowed one and returned a zero value answers the console
// with 200 and an empty body — "this tenant has no buckets", "the backend
// has no credentials", "there is no audit trail". Each reads exactly like
// the truth, and the operator acts on it.
//
// None of these branches were held before the seams landed: standing up a
// real handler needs a database, so only the slow gate reached them, and a
// mutation run over this package scored 4%.

var errBoom = errors.New("backend unavailable")

type failingAudit struct{}

func (failingAudit) ExportAuditLog(context.Context, string, string) (*audith.ExportAuditLogResult, error) {
	return nil, errBoom
}
func (failingAudit) GetAuditLogEntry(context.Context, uuid.UUID) (*admindomain.AuditEntry, error) {
	return nil, errBoom
}
func (failingAudit) ListAuditLog(context.Context, admindomain.ListAuditArgs, string) ([]admindomain.AuditEntry, string, error) {
	return nil, "", errBoom
}

func (failingAudit) CountAuditFacets(context.Context, admindomain.ListAuditArgs, string) ([]admindomain.AuditFacetCount, error) {
	return nil, errBoom
}

type failingBackend struct{}

func (failingBackend) CreateBackend(context.Context, admindomain.StorageBackend) (*admindomain.StorageBackend, error) {
	return nil, errBoom
}
func (failingBackend) DeleteBackend(context.Context, string, int64) error {
	return errBoom
}
func (failingBackend) GetBackend(context.Context, string) (*admindomain.StorageBackend, error) {
	return nil, errBoom
}
func (failingBackend) ListBackends(context.Context, int32, string, string) ([]admindomain.StorageBackend, string, error) {
	return nil, "", errBoom
}
func (failingBackend) RotateCredentials(context.Context, string, string, time.Duration) (*admindomain.StorageBackend, error) {
	return nil, errBoom
}
func (failingBackend) SetBackendEnabled(context.Context, string, bool, int64) (*admindomain.StorageBackend, error) {
	return nil, errBoom
}
func (failingBackend) SetBackendMaintenance(context.Context, string, bool, int64) (*admindomain.StorageBackend, error) {
	return nil, errBoom
}
func (failingBackend) SetBackendReadOnly(context.Context, string, bool, int64) (*admindomain.StorageBackend, error) {
	return nil, errBoom
}
func (failingBackend) TestBackend(context.Context, string) (*backendh.TestBackendOutput, error) {
	return nil, errBoom
}
func (failingBackend) UpdateBackend(context.Context, admindomain.StorageBackend, int64, []string) (*admindomain.StorageBackend, error) {
	return nil, errBoom
}

type failingBilling struct{}

func (failingBilling) GetTenantSummary(context.Context, uuid.UUID, time.Time, time.Time) (*billingh.Summary, error) {
	return nil, errBoom
}
func (failingBilling) GetTenantTimeSeries(context.Context, uuid.UUID, time.Time, time.Time, string) (*billingh.TimeSeries, error) {
	return nil, errBoom
}
func (failingBilling) GetPlatformTimeSeries(context.Context, time.Time, time.Time, string) (*billingh.TimeSeries, error) {
	return nil, errBoom
}
func (failingBilling) ListTenantSpend(context.Context, time.Time, time.Time, int) ([]billingh.TenantSpend, bool, error) {
	return nil, false, errBoom
}
func (failingBilling) ListTenantTimeSeries(context.Context, []uuid.UUID, time.Time, time.Time, string) ([]billingh.TenantSeries, error) {
	return nil, errBoom
}
func (failingBilling) Currency(context.Context) (string, error) {
	return "", errBoom
}

type failingBucket struct{}

func (failingBucket) CreateBucket(context.Context, bucketh.CreateBucketInput) (*admindomain.Bucket, error) {
	return nil, errBoom
}
func (failingBucket) DeleteBucket(context.Context, bucketh.DeleteBucketInput) error {
	return errBoom
}
func (failingBucket) GetBucket(context.Context, string, string) (*admindomain.Bucket, error) {
	return nil, errBoom
}
func (failingBucket) ListAccessibleBuckets(context.Context, uuid.UUID, int32, string, string) ([]admindomain.Bucket, string, error) {
	return nil, "", errBoom
}
func (failingBucket) ListBuckets(context.Context, admindomain.ListBucketsArgs) ([]admindomain.Bucket, string, error) {
	return nil, "", errBoom
}
func (failingBucket) SetLifecycleRules(context.Context, string, string, []admindomain.LifecycleRule, int64) (*admindomain.Bucket, error) {
	return nil, errBoom
}
func (failingBucket) SetObjectLock(context.Context, string, string, admindomain.ObjectLockConfig, int64) (*admindomain.Bucket, error) {
	return nil, errBoom
}
func (failingBucket) SetPolicy(context.Context, string, string, string, int64) (*admindomain.Bucket, error) {
	return nil, errBoom
}
func (failingBucket) SetReplication(context.Context, string, string, admindomain.BucketReplication, int64) (*admindomain.Bucket, error) {
	return nil, errBoom
}
func (failingBucket) SetVersioning(context.Context, string, string, admindomain.BucketVersioning, int64) (*admindomain.Bucket, error) {
	return nil, errBoom
}
func (failingBucket) UpdateBucket(context.Context, bucketh.UpdateBucketInput) (*admindomain.Bucket, error) {
	return nil, errBoom
}
func (failingBucket) GrantBucket(context.Context, string, string, uuid.UUID) (admindomain.BucketGrant, error) {
	return admindomain.BucketGrant{}, errBoom
}
func (failingBucket) RevokeBucketGrant(context.Context, string, string, uuid.UUID) error {
	return errBoom
}
func (failingBucket) ListBucketGrants(context.Context, string, string) ([]admindomain.BucketGrant, error) {
	return nil, errBoom
}
func (failingBucket) ListFailedReplicas(context.Context, admindomain.ListFailedReplicasArgs, string) ([]admindomain.FailedReplica, *admindomain.ReplicaLocation, error) {
	return nil, nil, errBoom
}
func (failingBucket) RedriveReplica(context.Context, string, string, admindomain.ReplicaLocation) (int64, error) {
	return 0, errBoom
}
func (failingBucket) RedriveFailedReplicas(context.Context, string, string) (int64, error) {
	return 0, errBoom
}

type failingCollection struct{}

func (failingCollection) BindCollectionToBucket(context.Context, uuid.UUID, string, string, int64) (*objectkey.Collection, error) {
	return nil, errBoom
}
func (failingCollection) CreateCollection(context.Context, objectkey.CreateCollectionArgs) (*objectkey.Collection, error) {
	return nil, errBoom
}
func (failingCollection) DeleteCollection(context.Context, uuid.UUID, string, int64) error {
	return errBoom
}
func (failingCollection) GetCollection(context.Context, uuid.UUID, string) (*objectkey.Collection, error) {
	return nil, errBoom
}
func (failingCollection) ListCollections(context.Context, objectkey.ListCollectionsArgs) ([]objectkey.Collection, string, error) {
	return nil, "", errBoom
}
func (failingCollection) UpdateCollection(context.Context, objectkey.UpdateCollectionArgs) (*objectkey.Collection, error) {
	return nil, errBoom
}

type failingEventSubscription struct{}

func (failingEventSubscription) Create(context.Context, admindomain.EventSubscription) (*admindomain.EventSubscription, error) {
	return nil, errBoom
}
func (failingEventSubscription) Delete(context.Context, uuid.UUID, uuid.UUID, int64) error {
	return errBoom
}
func (failingEventSubscription) Get(context.Context, uuid.UUID, uuid.UUID) (*admindomain.EventSubscription, error) {
	return nil, errBoom
}
func (failingEventSubscription) List(context.Context, admindomain.ListEventSubscriptionsArgs) ([]admindomain.EventSubscription, string, error) {
	return nil, "", errBoom
}
func (failingEventSubscription) TestSubscription(context.Context, uuid.UUID, uuid.UUID) error {
	return errBoom
}
func (failingEventSubscription) RedriveFailedDeliveries(context.Context, uuid.UUID, uuid.UUID) (int64, error) {
	return 0, errBoom
}
func (failingEventSubscription) Update(context.Context, uuid.UUID, admindomain.EventSubscription, int64, []string) (*admindomain.EventSubscription, error) {
	return nil, errBoom
}

type failingOperation struct{}

func (failingOperation) CancelOperation(context.Context, uuid.UUID) error {
	return errBoom
}
func (failingOperation) GetOperation(context.Context, uuid.UUID) (*operationh.Operation, error) {
	return nil, errBoom
}
func (failingOperation) DismissOperations(context.Context, []uuid.UUID) (int64, error) {
	return 0, errBoom
}
func (failingOperation) ListOperations(context.Context, operationh.ListInput) ([]operationh.Operation, string, error) {
	return nil, "", errBoom
}

func (failingOperation) CountOperationFacets(context.Context, operationh.ListInput) ([]operationh.FacetCount, error) {
	return nil, errBoom
}

type failingPolicy struct{}

func (failingPolicy) GetEffectivePolicy(context.Context, string, uuid.UUID) (*policyh.EffectivePolicyOutput, error) {
	return nil, errBoom
}
func (failingPolicy) SimulateAuthz(context.Context, policyh.SimulateAuthzInput) (*policyh.SimulateAuthzOutput, error) {
	return nil, errBoom
}
func (failingPolicy) ValidatePolicy(context.Context, string) (*policyh.ValidateOutput, error) {
	return nil, errBoom
}

func (failingPolicy) ListPolicyVersions(context.Context, string, int32, string) (policyh.VersionsPage, error) {
	return policyh.VersionsPage{}, errBoom
}

func (failingPolicy) ReplayPolicy(context.Context, policyh.ReplayInput) (*policyh.ReplayOutput, error) {
	return nil, errBoom
}

type failingQuota struct{}

func (failingQuota) GetBucketQuota(context.Context, string, string) (*admindomain.Quota, error) {
	return nil, errBoom
}
func (failingQuota) GetTenantQuota(context.Context, uuid.UUID) (*admindomain.Quota, error) {
	return nil, errBoom
}
func (failingQuota) ResetUsage(context.Context, uuid.UUID) error {
	return errBoom
}
func (failingQuota) SetQuota(context.Context, admindomain.Quota, []string) (*admindomain.Quota, error) {
	return nil, errBoom
}

type failingSystem struct{}

func (failingSystem) DispatcherStats(context.Context) (*worker.DeliveryStats, bool, error) {
	return nil, false, errBoom
}
func (failingSystem) MarshalRedacted(context.Context) (string, string, string, error) {
	return "", "", "", errBoom
}
func (failingSystem) PlatformStats(context.Context, platformstats.TenantPage) (*systemh.PlatformStatsResult, error) {
	return nil, errBoom
}
func (failingSystem) PlatformStatsTenants(context.Context, platformstats.Signal, platformstats.TenantPage) (*systemh.SignalTenantsResult, error) {
	return nil, errBoom
}

func (failingSystem) PlatformHealth(context.Context) []health.Snapshot { return nil }

type failingTenant struct{}

func (failingTenant) ClearDefaultBinding(context.Context, uuid.UUID) error {
	return errBoom
}
func (failingTenant) CreateTenant(context.Context, tenanth.CreateTenantArgs) (*tenanth.Tenant, error) {
	return nil, errBoom
}
func (failingTenant) DeleteTenant(context.Context, uuid.UUID, int64) error {
	return errBoom
}
func (failingTenant) GetDefaultBinding(context.Context, uuid.UUID) (*tenanth.DefaultBinding, error) {
	return nil, errBoom
}
func (failingTenant) GetTenant(context.Context, uuid.UUID) (*tenanth.Tenant, error) {
	return nil, errBoom
}
func (failingTenant) GetTenantBySlug(context.Context, string) (*tenanth.Tenant, error) {
	return nil, errBoom
}
func (failingTenant) GetTenantStorageMigration(context.Context, uuid.UUID) (*tenanth.StorageMigration, error) {
	return nil, errBoom
}
func (failingTenant) CancelTenantStorageMigration(context.Context, uuid.UUID, int64) (*tenanth.StorageMigration, error) {
	return nil, errBoom
}
func (failingTenant) ListTenants(context.Context, tenanth.ListTenantsArgs, string) ([]tenanth.Tenant, string, error) {
	return nil, "", errBoom
}
func (failingTenant) MigrateTenantStorageLayout(context.Context, uuid.UUID, string, int64) (*tenanth.StorageMigration, error) {
	return nil, errBoom
}
func (failingTenant) PurgeTenant(context.Context, uuid.UUID) error {
	return errBoom
}
func (failingTenant) PreviewPurgeTenant(context.Context, uuid.UUID) (*tenanth.PurgePreview, error) {
	return nil, errBoom
}
func (failingTenant) ListRetiredTenantSlugs(context.Context, int32, string) (tenanth.RetiredSlugPage, error) {
	return tenanth.RetiredSlugPage{}, errBoom
}
func (failingTenant) ReleaseTenantSlug(context.Context, string) error {
	return errBoom
}
func (failingTenant) RestoreTenant(context.Context, uuid.UUID) (*tenanth.Tenant, error) {
	return nil, errBoom
}
func (failingTenant) SetDefaultBinding(context.Context, uuid.UUID, string) (*tenanth.DefaultBinding, error) {
	return nil, errBoom
}
func (failingTenant) UpdateTenant(context.Context, tenanth.UpdateTenantArgs) (*tenanth.Tenant, error) {
	return nil, errBoom
}

// The doubles have to satisfy the same interfaces the servers hold, or the
// table below would be testing something the production wiring never uses.
var (
	_ auditHandler             = failingAudit{}
	_ backendHandler           = failingBackend{}
	_ billingHandler           = failingBilling{}
	_ bucketHandler            = failingBucket{}
	_ collectionHandler        = failingCollection{}
	_ eventSubscriptionHandler = failingEventSubscription{}
	_ operationHandler         = failingOperation{}
	_ policyHandler            = failingPolicy{}
	_ quotaHandler             = failingQuota{}
	_ systemHandler            = failingSystem{}
	_ tenantHandler            = failingTenant{}
)

// CreateCollection consults the tenant's default binding when the request
// names no bucket. Production always wires one (build_listeners_admin.go
// passes repos.Tenant), so a nil field is a test artefact, not a reachable
// state — but the lookup can fail, and that branch is worth holding too.
type failingBindings struct{}

func (failingBindings) GetDefaultBinding(context.Context, uuid.UUID) (tenanth.DefaultBinding, error) {
	return tenanth.DefaultBinding{}, errBoom
}

var _ defaultBindingSource = failingBindings{}

func TestEveryAdminShimPropagatesHandlerErrors(t *testing.T) {
	ctx := context.Background()
	tenantID := uuid.New()
	tenantName := "tenants/" + tenantID.String()
	bucketName := "storageBackends/primary/buckets/b1"
	collName := tenantName + "/collections/c1"
	subName := tenantName + "/eventSubscriptions/" + uuid.New().String()
	opName := "operations/" + uuid.New().String()
	okPolicy := "permit(principal, action, resource);"

	auditSrv := &AuditServer{H: failingAudit{}}
	backendSrv := &BackendServer{H: failingBackend{}}
	billingSrv := &BillingServer{H: failingBilling{}}
	bucketSrv := &BucketServer{H: failingBucket{}}
	collSrv := &CollectionServer{H: failingCollection{}, bindings: failingBindings{}}
	subSrv := &EventSubscriptionServer{H: failingEventSubscription{}, Tenants: failingTenant{}}
	opSrv := &OperationServer{H: failingOperation{}}
	policySrv := &PolicyServer{H: failingPolicy{}}
	quotaSrv := &QuotaServer{H: failingQuota{}}
	sysSrv := &SystemServer{H: failingSystem{}}
	tenantSrv := &TenantServer{H: failingTenant{}}

	cases := []struct {
		name string
		call func() error
	}{
		{"Audit.ListAuditLog", func() error {
			_, err := auditSrv.ListAuditLog(ctx, &pb.ListAuditLogRequest{})
			return err
		}},
		{"Audit.GetAuditLogEntry", func() error {
			_, err := auditSrv.GetAuditLogEntry(ctx, &pb.GetAuditLogEntryRequest{
				EntryId: uuid.New().String(),
			})
			return err
		}},
		{"Audit.ExportAuditLog", func() error {
			_, err := auditSrv.ExportAuditLog(ctx, &pb.ExportAuditLogRequest{
				Destination: "s3://bucket/prefix",
			})
			return err
		}},

		{"Backend.ListBackends", func() error {
			_, err := backendSrv.ListBackends(ctx, &pb.ListBackendsRequest{})
			return err
		}},
		{"Backend.GetBackend", func() error {
			_, err := backendSrv.GetBackend(ctx, &pb.GetBackendRequest{
				Name: "storageBackends/primary",
			})
			return err
		}},
		{"Backend.CreateBackend", func() error {
			_, err := backendSrv.CreateBackend(ctx, &pb.CreateBackendRequest{
				BackendId: "primary",
				Backend:   &pb.StorageBackend{Provider: "s3", Endpoint: "https://s3.example"},
			})
			return err
		}},
		{"Backend.UpdateBackend", func() error {
			_, err := backendSrv.UpdateBackend(ctx, &pb.UpdateBackendRequest{
				Name: "storageBackends/primary", ResourceVersion: "1",
				Backend: &pb.StorageBackend{},
			})
			return err
		}},
		{"Backend.DeleteBackend", func() error {
			_, err := backendSrv.DeleteBackend(ctx, &pb.DeleteBackendRequest{
				Name: "storageBackends/primary", ResourceVersion: "1",
			})
			return err
		}},
		{"Backend.TestBackend", func() error {
			_, err := backendSrv.TestBackend(ctx, &pb.TestBackendRequest{
				Name: "storageBackends/primary",
			})
			return err
		}},
		{"Backend.RotateCredentials", func() error {
			_, err := backendSrv.RotateCredentials(ctx, &pb.RotateCredentialsRequest{
				Name: "storageBackends/primary",
			})
			return err
		}},
		{"Backend.SetBackendEnabled", func() error {
			_, err := backendSrv.SetBackendEnabled(ctx, &pb.SetBackendEnabledRequest{
				Name: "storageBackends/primary", Enabled: true, ResourceVersion: "1",
			})
			return err
		}},
		{"Backend.SetBackendReadOnly", func() error {
			_, err := backendSrv.SetBackendReadOnly(ctx, &pb.SetBackendReadOnlyRequest{
				Name: "storageBackends/primary", ReadOnly: true, ResourceVersion: "1",
			})
			return err
		}},
		{"Backend.SetBackendMaintenance", func() error {
			_, err := backendSrv.SetBackendMaintenance(ctx, &pb.SetBackendMaintenanceRequest{
				Name: "storageBackends/primary", Maintenance: true, ResourceVersion: "1",
			})
			return err
		}},

		{"Billing.GetTenantSummary", func() error {
			_, err := billingSrv.GetTenantSummary(ctx, &pb.GetTenantSummaryRequest{
				TenantId: tenantID.String(),
			})
			return err
		}},
		{"Billing.GetTenantTimeSeries", func() error {
			_, err := billingSrv.GetTenantTimeSeries(ctx, &pb.GetTenantTimeSeriesRequest{
				TenantId: tenantID.String(),
			})
			return err
		}},
		{"Billing.ListTenantTimeSeries", func() error {
			_, err := billingSrv.ListTenantTimeSeries(ctx, &pb.ListTenantTimeSeriesRequest{TenantIds: []string{uuid.New().String()}})
			return err
		}},
		{"Billing.GetPlatformTimeSeries", func() error {
			_, err := billingSrv.GetPlatformTimeSeries(ctx, &pb.GetPlatformTimeSeriesRequest{})
			return err
		}},
		{"Billing.ListTenantSpend", func() error {
			_, err := billingSrv.ListTenantSpend(ctx, &pb.ListTenantSpendRequest{})
			return err
		}},
		{"Billing.GetBillingSettings", func() error {
			_, err := billingSrv.GetBillingSettings(ctx, &pb.GetBillingSettingsRequest{})
			return err
		}},

		{"Bucket.ListBuckets", func() error {
			_, err := bucketSrv.ListBuckets(ctx, &pb.ListBucketsRequest{
				Parent: "storageBackends/primary",
			})
			return err
		}},
		{"Bucket.ListAccessibleBuckets", func() error {
			_, err := bucketSrv.ListAccessibleBuckets(ctx, &pb.ListAccessibleBucketsRequest{
				Tenant: tenantName,
			})
			return err
		}},
		{"Bucket.GetBucket", func() error {
			_, err := bucketSrv.GetBucket(ctx, &pb.GetBucketRequest{Name: bucketName})
			return err
		}},
		{"Bucket.CreateBucket", func() error {
			_, err := bucketSrv.CreateBucket(ctx, &pb.CreateBucketRequest{
				Parent: "storageBackends/primary", BucketId: "b1", Bucket: &pb.Bucket{},
			})
			return err
		}},
		{"Bucket.UpdateBucket", func() error {
			_, err := bucketSrv.UpdateBucket(ctx, &pb.UpdateBucketRequest{
				Name: bucketName, ResourceVersion: "1", Bucket: &pb.Bucket{},
			})
			return err
		}},
		{"Bucket.DeleteBucket", func() error {
			_, err := bucketSrv.DeleteBucket(ctx, &pb.DeleteBucketRequest{Name: bucketName, ResourceVersion: "1"})
			return err
		}},
		{"Bucket.SetVersioning", func() error {
			_, err := bucketSrv.SetVersioning(ctx, &pb.SetVersioningRequest{
				Name: bucketName, Versioning: &pb.BucketVersioning{Enabled: true}, ResourceVersion: "1",
			})
			return err
		}},
		{"Bucket.SetObjectLock", func() error {
			_, err := bucketSrv.SetObjectLock(ctx, &pb.SetObjectLockRequest{Name: bucketName, ResourceVersion: "1"})
			return err
		}},
		{"Bucket.SetLifecycleRules", func() error {
			_, err := bucketSrv.SetLifecycleRules(ctx, &pb.SetLifecycleRulesRequest{Name: bucketName, ResourceVersion: "1"})
			return err
		}},
		{"Bucket.SetReplication", func() error {
			_, err := bucketSrv.SetReplication(ctx, &pb.SetReplicationRequest{Name: bucketName, ResourceVersion: "1"})
			return err
		}},
		{"Bucket.SetBucketPolicy", func() error {
			_, err := bucketSrv.SetBucketPolicy(ctx, &pb.SetBucketPolicyRequest{
				Name: bucketName, CedarPolicy: okPolicy, ResourceVersion: "1",
			})
			return err
		}},

		{"Collection.ListCollections", func() error {
			_, err := collSrv.ListCollections(ctx, &pb.ListCollectionsRequest{Parent: tenantName})
			return err
		}},
		{"Collection.GetCollection", func() error {
			_, err := collSrv.GetCollection(ctx, &pb.GetCollectionRequest{Name: collName})
			return err
		}},
		{"Collection.CreateCollection", func() error {
			_, err := collSrv.CreateCollection(ctx, &pb.CreateCollectionRequest{
				Parent: tenantName, Collection: "c1",
				CollectionResource: &pb.Collection{CedarPolicy: okPolicy, Bucket: bucketName},
			})
			return err
		}},
		{"Collection.UpdateCollection", func() error {
			_, err := collSrv.UpdateCollection(ctx, &pb.UpdateCollectionRequest{
				Name: collName, ResourceVersion: "1",
				CollectionResource: &pb.Collection{CedarPolicy: okPolicy},
			})
			return err
		}},
		{"Collection.DeleteCollection", func() error {
			_, err := collSrv.DeleteCollection(ctx, &pb.DeleteCollectionRequest{Name: collName, ResourceVersion: "1"})
			return err
		}},
		{"Collection.SetCollectionPolicy", func() error {
			_, err := collSrv.SetCollectionPolicy(ctx, &pb.SetCollectionPolicyRequest{
				Name: collName, CedarPolicy: okPolicy, ResourceVersion: "1",
			})
			return err
		}},
		{"Collection.BindCollectionToBucket", func() error {
			_, err := collSrv.BindCollectionToBucket(ctx, &pb.BindCollectionToBucketRequest{
				Name: collName, Bucket: bucketName, ResourceVersion: "1",
			})
			return err
		}},

		{"EventSubscription.ListSubscriptions", func() error {
			_, err := subSrv.ListSubscriptions(ctx, &pb.ListSubscriptionsRequest{Parent: tenantName})
			return err
		}},
		{"EventSubscription.GetSubscription", func() error {
			_, err := subSrv.GetSubscription(ctx, &pb.GetSubscriptionRequest{Name: subName})
			return err
		}},
		{"EventSubscription.CreateSubscription", func() error {
			_, err := subSrv.CreateSubscription(ctx, &pb.CreateSubscriptionRequest{
				Parent: tenantName,
				Subscription: &pb.EventSubscription{
					Sink: &pb.EventSink{},
				},
			})
			return err
		}},
		{"EventSubscription.UpdateSubscription", func() error {
			_, err := subSrv.UpdateSubscription(ctx, &pb.UpdateSubscriptionRequest{
				Name: subName, ResourceVersion: "1",
				Subscription: &pb.EventSubscription{Sink: &pb.EventSink{}},
			})
			return err
		}},
		{"EventSubscription.DeleteSubscription", func() error {
			_, err := subSrv.DeleteSubscription(ctx, &pb.DeleteSubscriptionRequest{Name: subName, ResourceVersion: "1"})
			return err
		}},
		{"EventSubscription.RedriveFailedDeliveries", func() error {
			_, err := subSrv.RedriveFailedDeliveries(ctx, &pb.RedriveFailedDeliveriesRequest{Name: subName})
			return err
		}},
		{"EventSubscription.TestSubscription", func() error {
			_, err := subSrv.TestSubscription(ctx, &pb.TestSubscriptionRequest{Name: subName})
			return err
		}},

		{"Operation.ListOperations", func() error {
			_, err := opSrv.ListOperations(ctx, &pb.ListOperationsRequest{})
			return err
		}},
		{"Operation.GetOperation", func() error {
			_, err := opSrv.GetOperation(ctx, &pb.GetOperationRequest{Name: opName})
			return err
		}},
		{"Operation.CancelOperation", func() error {
			_, err := opSrv.CancelOperation(ctx, &pb.CancelOperationRequest{Name: opName})
			return err
		}},

		{"Policy.Validate", func() error {
			_, err := policySrv.Validate(ctx, &pb.ValidateRequest{CedarPolicy: okPolicy})
			return err
		}},
		{"Policy.ListPolicyVersions", func() error {
			_, err := policySrv.ListPolicyVersions(ctx, &pb.ListPolicyVersionsRequest{ResourceName: collName})
			return err
		}},
		{"Policy.ReplayPolicy", func() error {
			_, err := policySrv.ReplayPolicy(ctx, &pb.ReplayPolicyRequest{ResourceName: collName})
			return err
		}},
		{"Policy.GetEffectivePolicy", func() error {
			_, err := policySrv.GetEffectivePolicy(ctx, &pb.GetEffectivePolicyRequest{
				ResourceName: collName,
			})
			return err
		}},
		{"Policy.SimulateAuthz", func() error {
			_, err := policySrv.SimulateAuthz(ctx, &pb.SimulateAuthzRequest{
				ResourceName: collName, Action: "read",
				PrincipalSubject: "tester", PrincipalTenantId: tenantID.String(),
			})
			return err
		}},

		{"Quota.GetQuota", func() error {
			_, err := quotaSrv.GetQuota(ctx, &pb.GetQuotaRequest{Name: tenantName + "/quota"})
			return err
		}},
		{"Quota.SetQuota", func() error {
			_, err := quotaSrv.SetQuota(ctx, &pb.SetQuotaRequest{
				Name: tenantName + "/quota", Quota: &pb.Quota{},
			})
			return err
		}},
		{"Quota.ResetUsage", func() error {
			_, err := quotaSrv.ResetUsage(ctx, &pb.ResetUsageRequest{Name: tenantName + "/quota"})
			return err
		}},

		{"System.GetConfig", func() error {
			_, err := sysSrv.GetConfig(ctx, &pb.GetConfigRequest{})
			return err
		}},
		{"System.GetDispatcherStats", func() error {
			_, err := sysSrv.GetDispatcherStats(ctx, &pb.GetDispatcherStatsRequest{})
			return err
		}},
		{"System.GetPlatformStats", func() error {
			_, err := sysSrv.GetPlatformStats(ctx, &pb.GetPlatformStatsRequest{})
			return err
		}},
		{"System.ListPlatformStatsTenants", func() error {
			_, err := sysSrv.ListPlatformStatsTenants(ctx, &pb.ListPlatformStatsTenantsRequest{
				Signal: pb.PlatformStatsSignal_PLATFORM_STATS_SIGNAL_QUOTA_AT_LIMIT,
			})
			return err
		}},

		{"Tenant.ListTenants", func() error {
			_, err := tenantSrv.ListTenants(ctx, &pb.ListTenantsRequest{})
			return err
		}},
		{"Tenant.GetTenant", func() error {
			_, err := tenantSrv.GetTenant(ctx, &pb.GetTenantRequest{Name: tenantName})
			return err
		}},
		{"Tenant.CreateTenant", func() error {
			_, err := tenantSrv.CreateTenant(ctx, &pb.CreateTenantRequest{
				TenantId: tenantID.String(), Tenant: &pb.Tenant{DisplayName: "Acme"},
			})
			return err
		}},
		{"Tenant.UpdateTenant", func() error {
			_, err := tenantSrv.UpdateTenant(ctx, &pb.UpdateTenantRequest{
				Name: tenantName, ResourceVersion: "1",
				Tenant: &pb.Tenant{DisplayName: "Acme"},
			})
			return err
		}},
		{"Tenant.DeleteTenant", func() error {
			_, err := tenantSrv.DeleteTenant(ctx, &pb.DeleteTenantRequest{Name: tenantName, ResourceVersion: "1"})
			return err
		}},
		{"Tenant.RestoreTenant", func() error {
			_, err := tenantSrv.RestoreTenant(ctx, &pb.RestoreTenantRequest{Name: tenantName})
			return err
		}},
		{"Tenant.PurgeTenant", func() error {
			_, err := tenantSrv.PurgeTenant(ctx, &pb.PurgeTenantRequest{Name: tenantName})
			return err
		}},
		{"Tenant.PreviewPurgeTenant", func() error {
			_, err := tenantSrv.PreviewPurgeTenant(ctx, &pb.PreviewPurgeTenantRequest{Name: tenantName})
			return err
		}},
		{"Tenant.ListRetiredTenantSlugs", func() error {
			_, err := tenantSrv.ListRetiredTenantSlugs(ctx, &pb.ListRetiredTenantSlugsRequest{})
			return err
		}},
		{"Tenant.ReleaseTenantSlug", func() error {
			_, err := tenantSrv.ReleaseTenantSlug(ctx, &pb.ReleaseTenantSlugRequest{Name: "retiredTenantSlugs/acme"})
			return err
		}},
		{"Tenant.SetInheritedPolicy", func() error {
			_, err := tenantSrv.SetInheritedPolicy(ctx, &pb.SetInheritedPolicyRequest{
				Name: tenantName, CedarPolicy: okPolicy, ResourceVersion: "1",
			})
			return err
		}},
		{"Tenant.GetTenantDefaultBinding", func() error {
			_, err := tenantSrv.GetTenantDefaultBinding(ctx, &pb.GetTenantDefaultBindingRequest{Name: tenantName})
			return err
		}},
		{"Tenant.SetTenantDefaultBinding", func() error {
			_, err := tenantSrv.SetTenantDefaultBinding(ctx, &pb.SetTenantDefaultBindingRequest{Name: tenantName, Bucket: bucketName})
			return err
		}},
		{"Tenant.ClearTenantDefaultBinding", func() error {
			_, err := tenantSrv.ClearTenantDefaultBinding(ctx, &pb.ClearTenantDefaultBindingRequest{Name: tenantName})
			return err
		}},
		{"Tenant.MigrateTenantStorageLayout", func() error {
			_, err := tenantSrv.MigrateTenantStorageLayout(ctx, &pb.MigrateTenantStorageLayoutRequest{
				Name: tenantName, TargetBackendId: "primary",
			})
			return err
		}},
		{"Tenant.GetTenantStorageMigration", func() error {
			_, err := tenantSrv.GetTenantStorageMigration(ctx, &pb.GetTenantStorageMigrationRequest{Name: tenantName})
			return err
		}},
		{"Bucket.ListFailedReplicas", func() error {
			_, err := bucketSrv.ListFailedReplicas(ctx, &pb.ListFailedReplicasRequest{Name: bucketName})
			return err
		}},
		{"Bucket.RedriveReplicas(replica)", func() error {
			_, err := bucketSrv.RedriveReplicas(ctx, &pb.RedriveReplicasRequest{
				Name: bucketName, Target: &pb.RedriveReplicasRequest_Replica{Replica: &pb.ReplicaLocation{
					TenantId: tenantID.String(), Collection: "c1", Key: "k",
				}},
			})
			return err
		}},
		{"Bucket.RedriveReplicas(all)", func() error {
			_, err := bucketSrv.RedriveReplicas(ctx, &pb.RedriveReplicasRequest{
				Name: bucketName, Target: &pb.RedriveReplicasRequest_AllFailed{AllFailed: true},
			})
			return err
		}},
		{"Tenant.CancelTenantStorageMigration", func() error {
			_, err := tenantSrv.CancelTenantStorageMigration(ctx, &pb.CancelTenantStorageMigrationRequest{
				Name: tenantName, ResourceVersion: "1",
			})
			return err
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.call()
			if err == nil {
				t.Fatal("the handler failed and the shim answered success — the " +
					"console reads that as an empty result rather than an outage")
			}
			if !errors.Is(err, errBoom) {
				t.Errorf("error %v does not wrap the handler's — either the shim "+
					"replaced the cause, or this request never reached the handler "+
					"and the case is testing argument parsing instead", err)
			}
		})
	}
}
