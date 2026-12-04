package adapters

import (
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// The row's current version reaches the object every read returns; a row
// with none leaves it unset.
func TestObjectCarriesTheRowsCurrentVersion(t *testing.T) {
	version := uuid.NewV7()
	for name, tc := range map[string]struct {
		row  pgtype.UUID
		want uuid.UUID
	}{
		"versioned":   {pgUUID(version), version},
		"no versions": {pgtype.UUID{}, uuid.Nil()},
	} {
		t.Run(name, func(t *testing.T) {
			if got := objectFromSQLC(sqlc.Object{CurrentVersionID: tc.row}, "docs").CurrentVersionID; got != tc.want {
				t.Errorf("CurrentVersionID = %v, want %v", got, tc.want)
			}
		})
	}
}
