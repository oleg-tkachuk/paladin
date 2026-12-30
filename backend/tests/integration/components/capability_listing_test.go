//go:build integration

package components

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	capstore "github.com/oleg-tkachuk/paladin/backend/internal/capability/postgres"
)

// CapabilityService.ListCapabilities reads a tenant's records through the census, on the
// application role: an operator acting for a tenant lists that tenant's
// records, each under its disposition, and no other tenant's; a caller
// scoped to one tenant is refused another's, not shown an empty list.
func TestCapabilityListingIsTenantScoped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	platform, _ := mkTenant(t, ctx, admin, "shared")
	tenant, _ := mkTenant(t, ctx, admin, "shared")
	other, _ := mkTenant(t, ctx, admin, "shared")

	seed := newCapStore(t, admin)
	active := mkCap(tenant, "user:active", time.Now().Add(time.Hour))
	expired := mkCap(tenant, "user:expired", time.Now().Add(-time.Minute))
	revoked := mkCap(tenant, "user:revoked", time.Now().Add(time.Hour))
	foreign := mkCap(other, "user:foreign", time.Now().Add(time.Hour))
	for _, c := range []limes.Capability{active, expired, revoked, foreign} {
		if err := seed.Insert(ctx, limes.InsertRequest{Capability: c, IssuedBy: seedIssuer}); err != nil {
			t.Fatalf("seed %s: %v", c.Subject.Subject, err)
		}
	}
	if _, err := seed.Revoke(auth.WithPrincipal(ctx, &auth.Principal{TenantID: tenant}), limes.RevokeRequest{
		CapabilityID: revoked.ID, Note: "leaked", Actor: "user:operator",
	}); err != nil {
		t.Fatalf("revoke: %v", err)
	}

	records, err := capstore.NewCensus(rlsPool(t, ctx, admin))
	if err != nil {
		t.Fatalf("new census: %v", err)
	}
	operator := auth.WithActingTenant(auth.WithPrincipal(ctx, &auth.Principal{TenantID: platform}), tenant)
	page, err := records.ListRecords(operator, limes.ListRecordsRequest{TenantID: tenant})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	want := map[uuid.UUID]limes.RecordDisposition{
		active.ID:  limes.RecordDispositionActive,
		expired.ID: limes.RecordDispositionExpired,
		revoked.ID: limes.RecordDispositionRevoked,
	}
	got := map[uuid.UUID]limes.RecordDisposition{}
	for _, l := range page.Items {
		got[l.Record.Capability.ID] = l.Disposition
	}
	if len(got) != len(want) {
		t.Fatalf("listed %v, want %v", got, want)
	}
	for id, d := range want {
		if got[id] != d {
			t.Errorf("%s listed as %q, want %q", id, got[id], d)
		}
	}

	scopedToOther := auth.WithPrincipal(ctx, &auth.Principal{TenantID: other})
	if _, err := records.ListRecords(scopedToOther, limes.ListRecordsRequest{TenantID: tenant}); !errors.Is(err, limes.ErrScopeMismatch) {
		t.Errorf("another tenant's listing: err = %v, want ErrScopeMismatch", err)
	}
}

// CapabilityService.ListCapabilities with no tenant reads every tenant's records in one
// id order under the platform-wide read the handler sets
// (auth.WithCrossTenantRead), each naming its tenant; a caller scoped to one
// tenant asking for every tenant is refused, never narrowed to its own.
func TestCapabilityListingAcrossTenants(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	platform, _ := mkTenant(t, ctx, admin, "shared")
	one, _ := mkTenant(t, ctx, admin, "shared")
	two, _ := mkTenant(t, ctx, admin, "shared")

	seed := newCapStore(t, admin)
	first := mkCap(one, "user:first", time.Now().Add(time.Hour))
	second := mkCap(two, "user:second", time.Now().Add(time.Hour))
	for _, c := range []limes.Capability{first, second} {
		if err := seed.Insert(ctx, limes.InsertRequest{Capability: c, IssuedBy: seedIssuer}); err != nil {
			t.Fatalf("seed %s: %v", c.Subject.Subject, err)
		}
	}
	records, err := capstore.NewCensus(rlsPool(t, ctx, admin))
	if err != nil {
		t.Fatalf("new census: %v", err)
	}

	operator := auth.WithCrossTenantRead(auth.WithPrincipal(ctx, &auth.Principal{TenantID: platform}))
	page, err := records.ListRecords(operator, limes.ListRecordsRequest{AllTenants: true, Order: limes.ListOrderDescending})
	if err != nil {
		t.Fatalf("list every tenant: %v", err)
	}
	tenantOf := map[uuid.UUID]uuid.UUID{}
	for _, l := range page.Items {
		tenantOf[l.Record.Capability.ID] = l.Record.Capability.Subject.TenantID
	}
	if tenantOf[first.ID] != one || tenantOf[second.ID] != two {
		t.Errorf("listed %v, want %s under %s and %s under %s", tenantOf, first.ID, one, second.ID, two)
	}

	byPrefix, err := records.ListRecords(operator, limes.ListRecordsRequest{AllTenants: true, SubjectPrefix: "user:sec"})
	if err != nil {
		t.Fatalf("list by subject prefix: %v", err)
	}
	if len(byPrefix.Items) != 1 || byPrefix.Items[0].Record.Capability.ID != second.ID {
		t.Errorf("the prefix user:sec listed %d records, want %s alone", len(byPrefix.Items), second.ID)
	}

	scoped := auth.WithPrincipal(ctx, &auth.Principal{TenantID: one})
	if _, err := records.ListRecords(scoped, limes.ListRecordsRequest{AllTenants: true}); !errors.Is(err, limes.ErrScopeMismatch) {
		t.Errorf("every tenant under one tenant's scope: err = %v, want ErrScopeMismatch", err)
	}
}

// RevokeRun revokes an agent run's capabilities on the application role, as
// the admin plane calls it: the run's alone, in its tenant, and a repeat
// revokes nothing; a listing by the run finds what it revoked.
func TestRevokingAnAgentRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	tenant, _ := mkTenant(t, ctx, admin, "shared")
	run, other := uuid.New(), uuid.New()
	agent := func(subject string, runID uuid.UUID) limes.Capability {
		c := mkCap(tenant, subject, time.Now().Add(time.Hour))
		c.Subject.Type = limes.PrincipalTypeAgent
		c.Subject.Agent = &limes.AgentPrincipal{AgentType: "worker", RunID: runID}
		return c
	}
	first, second, bystander := agent("agent:a", run), agent("agent:b", run), agent("agent:c", other)
	seed := newCapStore(t, admin)
	for _, c := range []limes.Capability{first, second, bystander} {
		if err := seed.Insert(ctx, limes.InsertRequest{Capability: c, IssuedBy: seedIssuer}); err != nil {
			t.Fatalf("seed %s: %v", c.Subject.Subject, err)
		}
	}

	pool := rlsPool(t, ctx, admin)
	store := newCapStore(t, pool)
	bulk := &auth.BulkRevocation{Revoker: store}
	operator := auth.WithPrincipal(ctx, &auth.Principal{TenantID: tenant})
	if n, err := bulk.RevokeRun(operator, tenant, run, "runaway agent", "user:operator"); err != nil || n != 2 {
		t.Fatalf("revoke the run: %d, %v; want its two capabilities", n, err)
	}
	acting := auth.WithActingTenant(ctx, tenant)
	for id, revoked := range map[uuid.UUID]bool{first.ID: true, second.ID: true, bystander.ID: false} {
		rec, err := store.GetRecord(acting, id)
		if err != nil || (rec.Revocation != nil) != revoked {
			t.Errorf("%s: revocation %v (%v), want revoked %v", id, rec.Revocation, err, revoked)
		}
		if revoked && rec.Revocation != nil && (rec.Revocation.Note != "runaway agent" || rec.Revocation.Actor != "user:operator") {
			t.Errorf("%s: revoked with %+v, want the operator's note and name", id, rec.Revocation)
		}
	}
	if n, err := bulk.RevokeRun(operator, tenant, run, "again", "user:operator"); err != nil || n != 0 {
		t.Errorf("repeat: %d, %v; want nothing left", n, err)
	}

	census, err := capstore.NewCensus(pool)
	if err != nil {
		t.Fatal(err)
	}
	page, err := census.ListRecords(acting, limes.ListRecordsRequest{TenantID: tenant, RunID: run})
	if err != nil || len(page.Items) != 2 {
		t.Errorf("listing by the run: %d records (%v), want its two", len(page.Items), err)
	}
}

// CapabilityService.GetCapability reads a capability's disposition through IsRevoked,
// under the operator's scope for the capability's tenant: a child delegated
// from a revoked parent is revoked, though it holds no revocation of its own.
func TestCapabilityRevokedThroughItsParentUnderTheTenantScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	platform, _ := mkTenant(t, ctx, admin, "shared")
	tenant, _ := mkTenant(t, ctx, admin, "shared")

	seed := newCapStore(t, admin)
	parent := mkCap(tenant, "agent:parent", time.Now().Add(time.Hour))
	// No wider than its parent: within its expiry and its caveats.
	child := mkCap(tenant, "agent:child", parent.ExpiresAt)
	child.ParentID = parent.ID
	child.Caveats = parent.Caveats
	for _, c := range []limes.Capability{parent, child} {
		if err := seed.Insert(ctx, limes.InsertRequest{Capability: c, IssuedBy: seedIssuer}); err != nil {
			t.Fatalf("seed %s: %v", c.Subject.Subject, err)
		}
	}
	if _, err := seed.Revoke(auth.WithPrincipal(ctx, &auth.Principal{TenantID: tenant}), limes.RevokeRequest{
		CapabilityID: parent.ID, Note: "leaked", Actor: "user:operator",
	}); err != nil {
		t.Fatalf("revoke: %v", err)
	}

	scoped := newCapStore(t, rlsPool(t, ctx, admin))
	operator := auth.WithActingTenant(auth.WithPrincipal(ctx, &auth.Principal{TenantID: platform}), tenant)
	revoked, err := scoped.IsRevoked(operator, child.ID)
	if err != nil || !revoked {
		t.Fatalf("IsRevoked(child) = %v, %v; want revoked through its parent", revoked, err)
	}
	rec, err := scoped.GetRecord(operator, child.ID)
	if err != nil || rec.Revocation != nil {
		t.Fatalf("child's record = %+v, %v; want no revocation of its own", rec.Revocation, err)
	}
}
