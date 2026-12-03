//go:build integration

package components

import (
	"context"
	"strconv"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/audith"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// allowAuditReads lets the handler under test read the log; authorization is
// not what these tests are about.
type allowAuditReads struct{}

func (allowAuditReads) IsAuthorized(context.Context, *cedar.Principal, cedar.Action, *cedar.Resource, cedar.RequestContext) (cedar.Decision, error) {
	return cedar.DecisionAllow, nil
}

// The hidden entries and the one a filter keeps. The kept entry's nullable
// columns are NULL, which the filter reads as "".
const (
	hintsHiddenEntries = 4
	hintsHiddenAgent   = "curl/8.5"
	hintsHiddenIP      = "10.0.0.1"
	hintsHiddenRes     = "hidden"
	hintsKeptRes       = "kept_1%"
	hintsKeptRequest   = "rq"
	hintsKeptAction    = "/paladin.admin.v1.BucketService/CreateBucket"
	hintsHiddenAction  = "/paladin.iam.v1.AuthService/Login"
	hintsHiddenError   = "denied"
)

// A filter's text predicates beyond actor, action and time reach SQL through
// audit_entry_hints_hold (148, 150). The facet counts are taken over what the
// filter pushes down and nothing else, so a predicate that did not reach the
// query would count the hidden entries too; and the list narrows as they do.
func TestAuditFilterHints_NarrowTheListAndItsCounts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	pool := rlsPool(t, ctx, admin)
	repo := adapters.NewAuditRepoV2(sqlc.New(pool), pool)
	tenant := uuid.New()
	mustExec(t, ctx, admin, `INSERT INTO tenants (id, slug, display_name) VALUES ($1, $2, $2)`, tenant, "h-"+tenant.String()[:8])
	asTenant := auth.WithPrincipal(auth.WithActingTenant(ctx, tenant), &auth.Principal{Subject: "auditor", TenantID: tenant})

	at := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	for i := range hintsHiddenEntries {
		if err := repo.Insert(asTenant, admindomain.AuditEntry{
			At: at.Add(time.Duration(i+1) * time.Second), ActorSubject: "alice", ActorTenantID: tenant,
			ActorAudience: auth.AudienceIAM, Action: hintsHiddenAction, ResourceName: hintsHiddenRes,
			RequestID: "request-" + uuid.New().String(), SourceIP: hintsHiddenIP, UserAgent: hintsHiddenAgent,
			ErrorMessage: hintsHiddenError,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.Insert(asTenant, admindomain.AuditEntry{
		At: at, ActorSubject: "alice", ActorTenantID: tenant, ActorAudience: auth.AudienceAdmin,
		Action: hintsKeptAction, ResourceName: hintsKeptRes, RequestID: hintsKeptRequest,
	}); err != nil {
		t.Fatal(err)
	}

	h := audith.NewHandler(repo, allowAuditReads{})
	for _, filter := range []string{
		`user_agent != "` + hintsHiddenAgent + `"`,
		`!user_agent.startsWith("curl/")`,
		`source_ip == ""`,
		`resource_name in ["kept_1%", "nowhere"]`,
		`resource_name.endsWith("_1%")`,
		`!resource_name.contains("hid")`,
		`size(request_id) <= 2`,
		`actor_audience != "` + auth.AudienceIAM + `"`,
		`!action.startsWith("/paladin.iam.")`,
		`!search.contains("curl")`,
		`!is_error`,
		`is_error == false`,
	} {
		t.Run(filter, func(t *testing.T) {
			args := admindomain.ListAuditArgs{ActorTenantID: tenant, PageSize: hintsHiddenEntries + 1}
			counts, err := h.CountAuditFacets(asTenant, args, filter)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range counts {
				if c.Facet == admindomain.AuditFacetPlane && (c.Value != auth.AudienceAdmin || c.Count != 1) {
					t.Errorf("plane count %s=%d, want only %s=1: the predicate did not reach SQL", c.Value, c.Count, auth.AudienceAdmin)
				}
				// Only the kept entry succeeded, so the outcome facet, which
				// drops its own choice but not the filter, counts it alone.
				if c.Facet == admindomain.AuditFacetOutcome && (c.Value != string(admindomain.AuditOutcomeOK) || c.Count != 1) {
					t.Errorf("outcome count %s=%d, want only %s=1", c.Value, c.Count, admindomain.AuditOutcomeOK)
				}
			}
			entries, _, err := h.ListAuditLog(asTenant, args, filter)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].ResourceName != hintsKeptRes {
				t.Errorf("listed %d entries, want just the kept one", len(entries))
			}
		})
	}
}

// audit_hint_value answers every field the handler sends a hint for: a field
// it did not know would read as NULL and narrow nothing, silently.
func TestAuditHintValue_AnswersEveryHintField(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	repo := adapters.NewAuditRepoV2(sqlc.New(pool), pool)
	tenant := uuid.New()
	mustExec(t, ctx, pool, `INSERT INTO tenants (id, slug, display_name) VALUES ($1, $2, $2)`, tenant, "v-"+tenant.String()[:8])
	asTenant := auth.WithActingTenant(ctx, tenant)
	if err := repo.Insert(asTenant, admindomain.AuditEntry{
		At: time.Now().UTC(), ActorSubject: "alice", ActorTenantID: tenant, ActorAudience: auth.AudienceAdmin,
		Action: hintsKeptAction, ResourceName: hintsKeptRes, RequestID: hintsKeptRequest,
	}); err != nil {
		t.Fatal(err)
	}
	for _, field := range audith.HintFields() {
		var known bool
		if err := pool.QueryRow(ctx,
			`SELECT audit_hint_value(a, $2) IS NOT NULL FROM audit_log a WHERE a.actor_tenant_id = $1`,
			tenant, field).Scan(&known); err != nil {
			t.Fatalf("%s: %v", field, err)
		}
		if !known {
			t.Errorf("audit_hint_value does not answer %q", field)
		}
	}
}

// audit_hint_value reads actor_tenant_id and is_error as the filter sees
// them: a NULL tenant as the nil UUID, and an error message that is NULL or
// empty as no error.
func TestAuditHintValue_ReadsTenantAndErrorAsTheFilterDoes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	repo := adapters.NewAuditRepoV2(sqlc.New(pool), pool)
	tenant := uuid.New()
	mustExec(t, ctx, pool, `INSERT INTO tenants (id, slug, display_name) VALUES ($1, $2, $2)`, tenant, "e-"+tenant.String()[:8])
	for _, tc := range []struct {
		request  string
		tenant   uuid.UUID
		errorMsg string
	}{
		{"with-tenant-error", tenant, hintsHiddenError},
		{"no-tenant-no-error", uuid.Nil(), ""},
	} {
		if err := repo.Insert(auth.WithActingTenant(ctx, tenant), admindomain.AuditEntry{
			At: time.Now().UTC(), ActorSubject: "alice", ActorTenantID: tc.tenant, ActorAudience: auth.AudienceAdmin,
			Action: hintsKeptAction, ResourceName: hintsKeptRes, RequestID: tc.request, ErrorMessage: tc.errorMsg,
		}); err != nil {
			t.Fatal(err)
		}
		// What the filter sees, as auditEntryRow projects it.
		wantTenant, wantError := tc.tenant.String(), strconv.FormatBool(tc.errorMsg != "")
		var gotTenant, gotError string
		if err := pool.QueryRow(ctx,
			`SELECT audit_hint_value(a, 'actor_tenant_id'), audit_hint_value(a, 'is_error')
			   FROM audit_log a WHERE a.request_id = $1`, tc.request).Scan(&gotTenant, &gotError); err != nil {
			t.Fatalf("%s: %v", tc.request, err)
		}
		if gotTenant != wantTenant || gotError != wantError {
			t.Errorf("%s: actor_tenant_id %q is_error %q, want %q %q", tc.request, gotTenant, gotError, wantTenant, wantError)
		}
	}
}
