package middleware

import (
	admin "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1/paladinadminv1connect"
	data "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1/paladindatav1connect"
	iam "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/iam/v1/paladiniamv1connect"
)

// keyRequired says, for every RPC the contract does not declare free of side
// effects or idempotent, whether a call without an idempotency key is refused.
//
// A key is required where a repeat silently does the work twice, and only
// there: where the repeat is refused or changes nothing, a key still replays
// the first response but its absence harms nobody.
//
// It was a name rule, Create* and Issue*, which let Delegate mint a second
// capability and RotateCredentials drop the secret still in its grace period.
// Explicit instead, and held complete by TestEveryUndeclaredRPCHasAKeyRule.
var keyRequired = map[string]bool{
	// The names a repeat collides on differ per service, and some have none: a
	// second Create or Issue is a second resource or a second live credential.
	admin.BucketServiceCreateBucketProcedure:                  true,
	admin.TenantServiceCreateTenantProcedure:                  true,
	admin.EventSubscriptionServiceCreateSubscriptionProcedure: true,
	admin.BackendServiceCreateBackendProcedure:                true,
	admin.CollectionServiceCreateCollectionProcedure:          true,
	admin.APITokenServiceCreateAPITokenProcedure:              true,
	admin.CapabilityServiceIssueCapabilityProcedure:           true,
	data.ShareLinkServiceCreateShareLinkProcedure:             true,
	iam.UserServiceCreateUserProcedure:                        true,

	// Mints a child capability, as Issue mints a parent.
	admin.CapabilityServiceDelegateCapabilityProcedure: true,

	// Adds to the open lease: a repeat holds the amount twice.
	admin.CapabilityServiceLeaseCapabilityProcedure: true,

	// Keeps the current secret ref as the previous one: a repeat overwrites it
	// with the new ref, and the grace period no longer covers the old secret.
	admin.BackendServiceRotateCredentialsProcedure: true,

	// Opens an upload or a copy. A repeat is refused only where the key is
	// taken: with no key named, in a versioned bucket or replacing, it opens a
	// second object or version.
	data.ObjectServiceUploadObjectProcedure:                     true,
	data.MultipartUploadServiceInitiateMultipartUploadProcedure: true,
	data.ObjectServiceCopyObjectProcedure:                       true,

	// Starts, and charges for, a second operation.
	data.BatchServiceBatchDeleteObjectsProcedure:  true,
	data.BatchServiceBatchCopyObjectsProcedure:    true,
	data.BatchServiceBatchRestoreObjectsProcedure: true,
	data.BatchServiceBatchUpdateTagsProcedure:     true,

	// Finishes something once: a repeat finds it finished and changes nothing.
	data.ObjectServiceCompleteObjectProcedure:                   false,
	data.MultipartUploadServiceCompleteMultipartUploadProcedure: false,
	admin.CapabilityServiceSettleLeaseProcedure:                 false,
	admin.TenantServiceRestoreTenantProcedure:                   false,
	admin.TenantServiceMigrateTenantStorageLayoutProcedure:      false,
	admin.TenantServiceCancelTenantStorageMigrationProcedure:    false,
	iam.AuthServiceChangePasswordProcedure:                      false,

	// Signs a URL and stores nothing.
	data.ObjectServiceDownloadObjectProcedure:       false,
	data.PresignServicePresignDownloadProcedure:     false,
	data.MultipartUploadServicePresignPartProcedure: false,

	// Delivers a synthetic event; a second one is a second test.
	admin.EventSubscriptionServiceTestSubscriptionProcedure: false,

	// Never memoized (CredentialMintingProcedures), so a key would buy nothing.
	iam.AuthServiceLoginProcedure:            false,
	iam.AuthServiceRefreshTokenProcedure:     false,
	iam.AuthServiceExchangeAudienceProcedure: false,
	iam.AuthServiceSwitchTenantProcedure:     false,
}

// requiresIdempotencyKey reports whether procedure is refused without a key.
func requiresIdempotencyKey(procedure string) bool {
	return keyRequired[procedure]
}
