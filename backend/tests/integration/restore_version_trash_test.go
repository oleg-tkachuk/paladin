//go:build integration

package integration

import (
	"context"
	"strconv"
	"testing"
	"uuid"

	objectpkg "github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/tests/integration/pgharness"
)

// Restoring a version of a soft-deleted object brings the object back: it
// leaves the trash and the version is current. Before, the version became
// current and the object stayed DELETED.
func TestRestoreVersionTakesTheObjectOutOfTheTrash(t *testing.T) {
	t.Parallel()
	h := pgharness.Setup(t)
	ctx := context.Background()
	tenant := mustCreateTenant(t, h.PoolMigrate, "restore-version-trash")
	mustCreateCollection(t, h.PoolMigrate, tenant, "docs")
	objID := mustInsertAvailableObject(t, h.PoolMigrate, tenant, "docs", "kept.txt")

	repo := adapters.NewObjectRepo(sqlc.New(h.PoolMigrate), h.PoolMigrate)
	versions := adapters.NewObjectVersionRepo(sqlc.New(h.PoolMigrate))
	objects := objectpkg.NewHandler(repo, presentStorage{}, allowAll{}, nil,
		statemachine.New(h.PoolMigrate), objectpkg.PresignConfig{})
	vh := objectpkg.NewVersionHandler(repo, versions)
	vh.SetAuthorizer(allowAll{})
	vh.SetTrash(objects)
	objects.SetVersionHandler(vh)

	older := uuid.NewV7()
	if err := versions.Insert(ctx, objectpkg.ObjectVersion{VersionID: older, ObjectID: objID, SizeBytes: 1}); err != nil {
		t.Fatalf("insert version: %v", err)
	}
	actx := ctxAdmin(t, tenant)
	if err := objects.DeleteObject(actx, "docs", objID.String(), "", false, false); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	var rv int64
	if err := h.PoolMigrate.QueryRow(ctx, `SELECT resource_version FROM objects WHERE id = $1`, objID).Scan(&rv); err != nil {
		t.Fatalf("read version: %v", err)
	}
	name := "tenants/" + tenant.String() + "/collections/docs/objects/" + objID.String() + "/versions/" + older.String()
	if _, err := vh.RestoreVersion(actx, name, strconv.FormatInt(rv, 10)); err != nil {
		t.Fatalf("RestoreVersion: %v", err)
	}

	var state string
	var current uuid.UUID
	if err := h.PoolMigrate.QueryRow(ctx,
		`SELECT state, current_version_id FROM objects WHERE id = $1`, objID).Scan(&state, &current); err != nil {
		t.Fatalf("read object: %v", err)
	}
	if state != string(statemachine.StateAvailable) || current != older {
		t.Fatalf("object is %s at version %s, want %s at %s", state, current, statemachine.StateAvailable, older)
	}
}
