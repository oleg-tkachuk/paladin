//go:build integration

// What switching the audit mirror on costs, per audited call: one
// event_outbox row on the audit row's own transaction when the call has a
// tenant, failed calls included, and none when it has not — through the
// audit repository and the mirror the app wires, as the admin plane's audit
// interceptor drives them (middleware.AuditWithState).
package integration

import (
	"context"
	"testing"
	"uuid"

	"go.uber.org/zap"

	"github.com/jackc/pgx/v5"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/app"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// mirroredAction is an admin procedure and the event type the mirror derives
// from it.
const (
	mirroredAction    = "/paladin.admin.v1.TenantService/UpdateTenant"
	mirroredEventType = "paladin.audit.update_tenant"
)

func TestAuditMirror_OneOutboxRowPerAuditedCallWithATenant(t *testing.T) {
	t.Parallel()
	f := setupDispatcher(t)
	ctx := context.Background()
	tenant := mustCreateTenant(t, f.h.PoolMigrate, "audit-mirror-cardinality")
	repo := adapters.NewAuditRepoV2(sqlc.New(f.h.PoolMigrate), f.h.PoolMigrate)
	mirror := app.NewAuditMirror(worker.NewEventRecorder(nil), zap.NewNop())

	write := func(e admindomain.AuditEntry) {
		t.Helper()
		e.Action = mirroredAction
		if err := repo.InsertWithOutbox(ctx, e, func(ctx context.Context, tx pgx.Tx) error {
			return mirror.EmitAuditedTx(ctx, tx, e)
		}); err != nil {
			t.Fatalf("audit insert: %v", err)
		}
	}

	succeeded := auditFixture(tenant)
	succeeded.ErrorMessage = ""
	write(succeeded)
	write(auditFixture(tenant)) // failed: it carries an error message
	write(auditFixture(uuid.Nil()))

	const withTenant = 2
	if got := f.recordedEvents(t, tenant); got != withTenant {
		t.Fatalf("outbox rows = %d, want one per audited call with a tenant (%d)", got, withTenant)
	}
	var types []string
	rows, err := f.h.PoolMigrate.Query(ctx, `SELECT event_type FROM event_outbox WHERE tenant_id = $1`, tenant)
	if err != nil {
		t.Fatalf("list outbox: %v", err)
	}
	for rows.Next() {
		var typ string
		if err := rows.Scan(&typ); err != nil {
			t.Fatalf("scan: %v", err)
		}
		types = append(types, typ)
	}
	rows.Close()
	for _, typ := range types {
		if typ != mirroredEventType {
			t.Errorf("event type = %q, want %q", typ, mirroredEventType)
		}
	}
	var tenantless int
	if err := f.h.PoolMigrate.QueryRow(ctx,
		`SELECT count(*) FROM event_outbox WHERE tenant_id IS NULL OR tenant_id = $1`, uuid.Nil()).Scan(&tenantless); err != nil {
		t.Fatalf("count tenantless: %v", err)
	}
	if tenantless != 0 {
		t.Errorf("tenantless outbox rows = %d, want 0", tenantless)
	}
}
