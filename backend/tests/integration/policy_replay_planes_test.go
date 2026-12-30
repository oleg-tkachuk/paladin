//go:build integration

package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/app"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth/issuer"
	"github.com/oleg-tkachuk/paladin/backend/internal/config"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/decisionlog"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/replay"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres"
	"github.com/oleg-tkachuk/paladin/backend/policies"
	"github.com/oleg-tkachuk/paladin/backend/tests/integration/pgharness"
	pbadmin "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1/paladinadminv1connect"
	pbdata "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1/paladindatav1connect"
	pbiam "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/iam/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/iam/v1/paladiniamv1connect"
)

// Calls answered by the data, admin and iam planes, allowed and refused,
// replay against the policy that answered them as they were answered.
func TestUnchangedPolicyReplaysCleanOverEveryPlane(t *testing.T) {
	const slug = "replay-planes"
	ctx := context.Background()
	h := pgharness.Setup(t)
	tenant := mustCreateTenant(t, h.PoolMigrate, slug)
	mustCreateCollection(t, h.PoolMigrate, tenant, actingCollection)
	object := mustInsertAvailableObject(t, h.PoolMigrate, tenant, actingCollection, "kept.txt")
	stored := strings.ReplaceAll(policies.DefaultTenantPolicy, policies.TenantPlaceholder, slug)
	if _, err := h.PoolMigrate.Exec(ctx, `UPDATE tenants SET inherited_cedar_policy = $2 WHERE id = $1`, tenant, stored); err != nil {
		t.Fatal(err)
	}

	cfg := wiringConfig(t, h.MigrateDSN)
	cfg.Datastores.Postgres.DSN = h.AppDSN
	db, err := postgres.New(ctx, cfg.Datastores.Postgres, zap.NewNop(), postgres.WithRLS())
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(db.Close)
	deps, err := app.BuildSharedDeps(ctx, cfg, db, zap.NewNop(), config.RoleMCPEmbedded.Builds())
	if err != nil {
		t.Fatalf("BuildSharedDeps: %v", err)
	}
	t.Cleanup(deps.StopWatchers)
	record := decisionlog.NewStore(deps.Pool)
	recorder := decisionlog.New(record, decisionlog.Options{
		Role:               string(config.RoleMCPEmbedded),
		SamplesPerGroup:    cfg.AuthzDecisionLog.SamplesPerGroup,
		MaxGroupsPerTenant: cfg.AuthzDecisionLog.MaxGroupsPerTenant,
	}, zap.NewNop())
	deps.PolEngine.SetRecorder(recorder)
	recorder.Start()

	meta := app.BuildMeta{Version: "test"}
	dataMux, iamMux, _, err := app.AssembleAPIMuxes(ctx, deps, meta)
	if err != nil {
		t.Fatalf("AssembleAPIMuxes: %v", err)
	}
	adminMux, _, err := app.AssembleAdminMux(ctx, deps, meta)
	if err != nil {
		t.Fatalf("AssembleAdminMux: %v", err)
	}
	client := func(mux *http.ServeMux) *connect.Client {
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL))
	}
	objects := paladindatav1connect.NewObjectServiceClient(client(dataMux))
	admin := client(adminMux)
	tenants := paladinadminv1connect.NewTenantServiceClient(admin)
	quotas := paladinadminv1connect.NewQuotaServiceClient(admin)
	settings := paladiniamv1connect.NewUserSettingsServiceClient(client(iamMux))

	iss, err := issuer.New(issuer.Config{Issuer: cfg.Auth.Issuer, Keys: wiringKeys(t, cfg), AccessTokenTTL: time.Hour})
	if err != nil {
		t.Fatalf("issuer: %v", err)
	}
	as := func(audience string, roles ...string) context.Context {
		token, _, err := iss.MintAccess(issuer.AccessClaims{
			Subject: uuid.NewV7().String(), TenantID: tenant, Audience: audience, Roles: roles, Kind: auth.PrincipalKindUser,
		})
		if err != nil {
			t.Fatalf("mint: %v", err)
		}
		return authed(ctx, token)
	}
	name := "tenants/" + tenant.String()
	for _, roles := range [][]string{nil, {"tenant.admin"}, {"platform.admin"}} {
		// The answers are not the point, only that each was decided on: the
		// check below names the actions the record must hold.
		_, _ = objects.GetObject(as(auth.AudienceData, roles...), &pbdata.GetObjectRequest{Name: objectOf(tenant, object)})
		_, _ = objects.ListObjects(as(auth.AudienceData, roles...), &pbdata.ListObjectsRequest{Parent: collectionOf(tenant)})
		_, _ = objects.DeleteObject(as(auth.AudienceData, roles...), &pbdata.DeleteObjectRequest{Name: objectOf(tenant, uuid.New())})
		_, _ = tenants.GetTenant(as(auth.AudienceAdmin, roles...), &pbadmin.GetTenantRequest{Name: name})
		_, _ = quotas.GetQuota(as(auth.AudienceAdmin, roles...), &pbadmin.GetQuotaRequest{Name: name + "/quota"})
		_, _ = settings.ListByTenant(as(auth.AudienceIAM, roles...), &pbiam.ListByTenantRequest{Parent: name})
	}
	recorder.Close()

	recorded := map[string]map[bool]bool{}
	rows, err := h.PoolMigrate.Query(ctx, `SELECT action, allowed FROM authz_decision_groups WHERE tenant_id = $1`, tenant)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var action string
		var allowed bool
		if err := rows.Scan(&action, &allowed); err != nil {
			t.Fatal(err)
		}
		if recorded[action] == nil {
			recorded[action] = map[bool]bool{}
		}
		recorded[action][allowed] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for plane, action := range map[string]cedar.Action{
		"data": cedar.ActionGetObject, "admin": cedar.ActionReadQuota, "iam": cedar.ActionReadUserSettings,
	} {
		if !recorded[action.String()][true] {
			t.Errorf("no allowed %s of the %s plane on record: %v", action, plane, recorded)
		}
	}
	for plane, action := range map[string]cedar.Action{"admin": cedar.ActionReadQuota, "iam": cedar.ActionReadUserSettings} {
		if !recorded[action.String()][false] {
			t.Errorf("no refused %s of the %s plane on record: %v", action, plane, recorded)
		}
	}

	report, err := replay.NewRunner(deps.PolEngine, deps.PolStore, record, replay.Options{MaxInputs: 1000, MaxConcurrent: 1}, zap.NewNop()).
		Run(ctx, replay.Request{
			Layer: cedar.LayerTenant, TenantID: tenant, Candidate: stored,
			From: time.Now().Add(-time.Hour), To: time.Now().Add(time.Minute),
		})
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if len(report.Changes) != 0 {
		t.Errorf("an unchanged policy changes %+v", report.Changes)
	}
	c := report.Coverage
	if c.InputsReplayed == 0 || c.InputsUnfaithful != 0 || c.InputsUndetermined != 0 {
		t.Errorf("%d inputs replayed, %d unfaithful, %d undetermined; want some, 0 and 0",
			c.InputsReplayed, c.InputsUnfaithful, c.InputsUndetermined)
	}
}
