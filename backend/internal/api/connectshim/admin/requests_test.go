package admin

import (
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/shimtest"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
)

// reqTenant is the tenant adminRequests names.
var reqTenant = uuid.MustParse("11111111-1111-4111-8111-111111111111")

// adminRequests is a request each RPC of each server accepts, by server.
func adminRequests() map[string]shimtest.Requests {
	const (
		id      = "22222222-2222-4222-8222-222222222222"
		backend = "storageBackends/primary"
		bucket  = backend + "/buckets/b1"
		policy  = "permit(principal, action, resource);"
	)
	tenantID := reqTenant.String()
	tenant := "tenants/" + tenantID
	collection := tenant + "/collections/c1"
	subscription := tenant + "/eventSubscriptions/" + id
	operation := "operations/" + id
	quota := tenant + "/quota"

	return map[string]shimtest.Requests{
		"Audit": {
			"ListAuditLog":     &pb.ListAuditLogRequest{TenantId: tenantID},
			"GetAuditLogEntry": &pb.GetAuditLogEntryRequest{EntryId: id},
			"ExportAuditLog":   &pb.ExportAuditLogRequest{Destination: "s3://bucket/prefix"},
		},
		"Backend": {
			"CreateBackend":         &pb.CreateBackendRequest{BackendId: "primary", Backend: &pb.StorageBackend{Provider: "s3", Endpoint: "https://s3.example"}},
			"GetBackend":            &pb.GetBackendRequest{Name: backend},
			"ListBackends":          &pb.ListBackendsRequest{},
			"UpdateBackend":         &pb.UpdateBackendRequest{Name: backend, ResourceVersion: "1", Backend: &pb.StorageBackend{}},
			"DeleteBackend":         &pb.DeleteBackendRequest{Name: backend, ResourceVersion: "1"},
			"RotateCredentials":     &pb.RotateCredentialsRequest{Name: backend},
			"TestBackend":           &pb.TestBackendRequest{Name: backend},
			"SetBackendEnabled":     &pb.SetBackendEnabledRequest{Name: backend, ResourceVersion: "1"},
			"SetBackendReadOnly":    &pb.SetBackendReadOnlyRequest{Name: backend, ResourceVersion: "1"},
			"SetBackendMaintenance": &pb.SetBackendMaintenanceRequest{Name: backend, ResourceVersion: "1"},
		},
		"Billing": {
			"GetTenantSummary":      &pb.GetTenantSummaryRequest{TenantId: tenantID},
			"GetTenantTimeSeries":   &pb.GetTenantTimeSeriesRequest{TenantId: tenantID},
			"GetPlatformTimeSeries": &pb.GetPlatformTimeSeriesRequest{},
			"ListTenantTimeSeries":  &pb.ListTenantTimeSeriesRequest{TenantIds: []string{tenantID}},
			"ListTenantSpend":       &pb.ListTenantSpendRequest{},
			"GetBillingSettings":    &pb.GetBillingSettingsRequest{},
		},
		"Bucket": {
			"CreateBucket":          &pb.CreateBucketRequest{Parent: backend, BucketId: "b1", Bucket: &pb.Bucket{}},
			"GetBucket":             &pb.GetBucketRequest{Name: bucket},
			"ListBuckets":           &pb.ListBucketsRequest{Parent: backend, OwnerTenantId: tenantID, UsedByTenantId: tenantID},
			"ListAccessibleBuckets": &pb.ListAccessibleBucketsRequest{Tenant: tenant},
			"UpdateBucket":          &pb.UpdateBucketRequest{Name: bucket, ResourceVersion: "1", Bucket: &pb.Bucket{}},
			"DeleteBucket":          &pb.DeleteBucketRequest{Name: bucket, ResourceVersion: "1"},
			"SetBucketPolicy":       &pb.SetBucketPolicyRequest{Name: bucket, ResourceVersion: "1", CedarPolicy: policy},
			"SetLifecycleRules":     &pb.SetLifecycleRulesRequest{Name: bucket, ResourceVersion: "1"},
			"SetObjectLock":         &pb.SetObjectLockRequest{Name: bucket, ResourceVersion: "1"},
			"SetVersioning":         &pb.SetVersioningRequest{Name: bucket, ResourceVersion: "1"},
			"SetReplication":        &pb.SetReplicationRequest{Name: bucket, ResourceVersion: "1"},
			"ListFailedReplicas":    &pb.ListFailedReplicasRequest{Name: bucket, TenantId: tenantID},
			"RedriveReplicas":       &pb.RedriveReplicasRequest{Name: bucket, Target: &pb.RedriveReplicasRequest_AllFailed{AllFailed: true}},
			"GrantBucket":           &pb.GrantBucketRequest{Name: bucket, TenantId: tenantID},
			"RevokeBucketGrant":     &pb.RevokeBucketGrantRequest{Name: bucket, TenantId: tenantID},
			"ListBucketGrants":      &pb.ListBucketGrantsRequest{Name: bucket},
		},
		"Collection": {
			"CreateCollection":       &pb.CreateCollectionRequest{Parent: tenant, Collection: "c1", CollectionResource: &pb.Collection{Bucket: bucket}},
			"GetCollection":          &pb.GetCollectionRequest{Name: collection},
			"ListCollections":        &pb.ListCollectionsRequest{Parent: tenant, Bucket: bucket},
			"UpdateCollection":       &pb.UpdateCollectionRequest{Name: collection, ResourceVersion: "1", CollectionResource: &pb.Collection{}},
			"DeleteCollection":       &pb.DeleteCollectionRequest{Name: collection, ResourceVersion: "1"},
			"SetCollectionPolicy":    &pb.SetCollectionPolicyRequest{Name: collection, ResourceVersion: "1", CedarPolicy: policy},
			"BindCollectionToBucket": &pb.BindCollectionToBucketRequest{Name: collection, ResourceVersion: "1", Bucket: bucket},
		},
		"EventSubscription": {
			"CreateSubscription":      &pb.CreateSubscriptionRequest{Parent: tenant, Subscription: &pb.EventSubscription{Sink: &pb.EventSink{}}},
			"GetSubscription":         &pb.GetSubscriptionRequest{Name: subscription},
			"ListSubscriptions":       &pb.ListSubscriptionsRequest{Parent: tenant},
			"UpdateSubscription":      &pb.UpdateSubscriptionRequest{Name: subscription, ResourceVersion: "1", Subscription: &pb.EventSubscription{Sink: &pb.EventSink{}}},
			"DeleteSubscription":      &pb.DeleteSubscriptionRequest{Name: subscription, ResourceVersion: "1"},
			"TestSubscription":        &pb.TestSubscriptionRequest{Name: subscription},
			"RedriveFailedDeliveries": &pb.RedriveFailedDeliveriesRequest{Name: subscription},
		},
		"Operation": {
			"GetOperation":      &pb.GetOperationRequest{Name: operation},
			"ListOperations":    &pb.ListOperationsRequest{TenantId: tenantID},
			"CancelOperation":   &pb.CancelOperationRequest{Name: operation},
			"DismissOperations": &pb.DismissOperationsRequest{Names: []string{operation}},
		},
		"Policy": {
			"Validate":           &pb.ValidateRequest{CedarPolicy: policy},
			"SimulateAuthz":      &pb.SimulateAuthzRequest{PrincipalSubject: "u1", PrincipalTenantId: tenantID, Action: "GetObject"},
			"GetEffectivePolicy": &pb.GetEffectivePolicyRequest{},
			"ListPolicyVersions": &pb.ListPolicyVersionsRequest{},
			"ReplayPolicy":       &pb.ReplayPolicyRequest{CedarPolicy: policy},
		},
		"Quota": {
			"GetQuota":   &pb.GetQuotaRequest{Name: quota},
			"SetQuota":   &pb.SetQuotaRequest{Name: quota, ResourceVersion: "1", Quota: &pb.Quota{}},
			"ResetUsage": &pb.ResetUsageRequest{Name: quota},
		},
		"Tenant": {
			"CreateTenant":                 &pb.CreateTenantRequest{TenantId: tenantID, Tenant: &pb.Tenant{DisplayName: "Acme"}, DefaultBucket: bucket},
			"GetTenant":                    &pb.GetTenantRequest{Name: tenant},
			"UpdateTenant":                 &pb.UpdateTenantRequest{Name: tenant, ResourceVersion: "1", Tenant: &pb.Tenant{DisplayName: "Acme"}},
			"DeleteTenant":                 &pb.DeleteTenantRequest{Name: tenant, ResourceVersion: "1"},
			"ListTenants":                  &pb.ListTenantsRequest{},
			"SetInheritedPolicy":           &pb.SetInheritedPolicyRequest{Name: tenant, ResourceVersion: "1", CedarPolicy: policy},
			"RestoreTenant":                &pb.RestoreTenantRequest{Name: tenant},
			"PurgeTenant":                  &pb.PurgeTenantRequest{Name: tenant},
			"PreviewPurgeTenant":           &pb.PreviewPurgeTenantRequest{Name: tenant},
			"MigrateTenantStorageLayout":   &pb.MigrateTenantStorageLayoutRequest{Name: tenant, TargetBackendId: "primary"},
			"GetTenantStorageMigration":    &pb.GetTenantStorageMigrationRequest{Name: tenant},
			"CancelTenantStorageMigration": &pb.CancelTenantStorageMigrationRequest{Name: tenant, ResourceVersion: "1"},
			"GetTenantDefaultBinding":      &pb.GetTenantDefaultBindingRequest{Name: tenant},
			"SetTenantDefaultBinding":      &pb.SetTenantDefaultBindingRequest{Name: tenant, Bucket: bucket},
			"ClearTenantDefaultBinding":    &pb.ClearTenantDefaultBindingRequest{Name: tenant},
			"ListRetiredTenantSlugs":       &pb.ListRetiredTenantSlugsRequest{},
			"ReleaseTenantSlug":            &pb.ReleaseTenantSlugRequest{Name: "retiredTenantSlugs/acme"},
		},
		"System": {
			"GetConfig":                &pb.GetConfigRequest{},
			"GetDispatcherStats":       &pb.GetDispatcherStatsRequest{},
			"GetPlatformStats":         &pb.GetPlatformStatsRequest{},
			"GetPlatformHealth":        &pb.GetPlatformHealthRequest{},
			"ListPlatformStatsTenants": &pb.ListPlatformStatsTenantsRequest{Signal: pb.PlatformStatsSignal_PLATFORM_STATS_SIGNAL_QUOTA_AT_LIMIT},
		},
	}
}
