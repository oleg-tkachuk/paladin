package admin

import (
	"testing"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/shimtest"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
)

func TestAdminShimsRefuseMalformedRequests(t *testing.T) {
	ctx := auth.WithPrincipal(t.Context(), &auth.Principal{Subject: "tester", TenantID: reqTenant})
	requests := adminRequests()
	passedOn := shimtest.PassedOn{
		"ListBuckets.parent":             "dropped: a parent that names no backend lists the buckets of every backend",
		"BindCollectionToBucket.bucket":  "collectionh parses it",
		"ReleaseTenantSlug.name":         "tenanth parses it",
		"SetTenantDefaultBinding.bucket": "the repository parses it",
	}
	for name, server := range map[string]any{
		"Audit":             &AuditServer{H: failingAudit{}},
		"Backend":           &BackendServer{H: failingBackend{}},
		"Billing":           &BillingServer{H: failingBilling{}},
		"Bucket":            &BucketServer{H: failingBucket{}},
		"Collection":        &CollectionServer{H: failingCollection{}, bindings: failingBindings{}},
		"EventSubscription": &EventSubscriptionServer{H: failingEventSubscription{}, Tenants: failingTenant{}},
		"Operation":         &OperationServer{H: failingOperation{}},
		"Policy":            &PolicyServer{H: failingPolicy{}},
		"Quota":             &QuotaServer{H: failingQuota{}},
		"Tenant":            &TenantServer{H: failingTenant{}},
	} {
		t.Run(name, func(t *testing.T) {
			shimtest.RefusesMalformedRequests(ctx, t, server, errBoom, requests[name], passedOn)
		})
	}
}
