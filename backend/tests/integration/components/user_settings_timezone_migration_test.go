//go:build integration

package components

import (
	"context"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// beforeTimezoneUnset is the last migration under which a user who had not
// chosen a timezone was stored as one who chose UTC.
const beforeTimezoneUnset = 170

// 171 returns a stored UTC to unset, keeps every other timezone, and stores
// none for a row that names none.
func TestUserSettingsTimezoneUnsetMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	db := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = db.Close() })

	if err := goose.DownTo(db, ".", beforeTimezoneUnset); err != nil {
		t.Fatalf("migrate down to %d: %v", beforeTimezoneUnset, err)
	}
	tenant, _ := mkTenant(t, ctx, pool, "shared")
	mkUser := func() uuid.UUID {
		t.Helper()
		id := uuid.New()
		mustExec(t, ctx, pool, `INSERT INTO users (id, tenant_id, subject, password_hash, roles) VALUES ($1, $2, $3, 'x', '{}')`, id, tenant, id.String())
		return id
	}
	defaulted, chosen, fresh := mkUser(), mkUser(), mkUser()
	mustExec(t, ctx, pool, `INSERT INTO user_settings (user_id, tenant_id) VALUES ($1, $2)`, defaulted, tenant)
	mustExec(t, ctx, pool, `INSERT INTO user_settings (user_id, tenant_id, timezone) VALUES ($1, $2, 'Europe/Kyiv')`, chosen, tenant)

	if err := goose.Up(db, "."); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	mustExec(t, ctx, pool, `INSERT INTO user_settings (user_id, tenant_id) VALUES ($1, $2)`, fresh, tenant)
	for name, tc := range map[string]struct {
		user uuid.UUID
		want string
	}{
		"stored by default": {defaulted, ""},
		"chosen":            {chosen, "Europe/Kyiv"},
		"added since":       {fresh, ""},
	} {
		var got string
		if err := pool.QueryRow(ctx, `SELECT timezone FROM user_settings WHERE user_id = $1`, tc.user).Scan(&got); err != nil {
			t.Fatalf("%s: read: %v", name, err)
		}
		if got != tc.want {
			t.Errorf("%s: timezone = %q, want %q", name, got, tc.want)
		}
	}
}
