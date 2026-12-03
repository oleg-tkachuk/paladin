//go:build integration

package integration

import (
	"context"
	"slices"
	"testing"

	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
)

// A subscription with no filter receives a lifecycle event, and none of the
// opt-in classes; one whose filter names a class receives it.
func TestFanOut_AnEmptyFilterSkipsOptInClasses(t *testing.T) {
	t.Parallel()
	f := setupDispatcher(t)
	tenant := mustCreateTenant(t, f.h.PoolMigrate, "fanout-opt-in")
	everything := f.seedSubscription(t, tenant, subOpts{URL: "http://unused.invalid"})
	charges := f.seedSubscription(t, tenant, subOpts{URL: "http://unused.invalid", Filter: `kind == "capability"`})

	for _, typ := range []string{
		eventtype.TenantUpdated,
		eventtype.CapabilityCharged,
		eventtype.CapabilityRefunded,
		eventtype.AuditPrefix + "update_tenant",
	} {
		f.recordEvent(t, tenant, makeEvent(typ, tenant))
	}
	f.drainOutbox(t, tenant)

	got := map[string][]string{}
	rows, err := f.h.PoolMigrate.Query(context.Background(),
		`SELECT subscription_id::text, event_type FROM event_deliveries WHERE tenant_id = $1 ORDER BY event_type`, tenant)
	if err != nil {
		t.Fatalf("list deliveries: %v", err)
	}
	for rows.Next() {
		var sub, typ string
		if err := rows.Scan(&sub, &typ); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got[sub] = append(got[sub], typ)
	}
	rows.Close()

	if want := []string{eventtype.TenantUpdated}; !slices.Equal(got[everything.String()], want) {
		t.Errorf("no-filter subscription received %v, want %v", got[everything.String()], want)
	}
	if want := []string{eventtype.CapabilityCharged, eventtype.CapabilityRefunded}; !slices.Equal(got[charges.String()], want) {
		t.Errorf("capability subscription received %v, want %v", got[charges.String()], want)
	}
}
