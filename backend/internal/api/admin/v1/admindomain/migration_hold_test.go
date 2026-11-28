package admindomain

import (
	"errors"
	"fmt"
	"testing"

	"github.com/oleg-tkachuk/paladin/backend/internal/migstate"
)

// A bucket a storage migration holds is refused naming the migration's state
// and the way out for it: a cancel while one applies, the rollback's end when
// none does. It is ErrConflict, which the handler answers FailedPrecondition.
func TestStorageMigrationHoldError(t *testing.T) {
	const bucket = "shared"
	for name, tc := range map[string]struct {
		err  StorageMigrationHoldError
		want string
	}{
		"one moving": {
			StorageMigrationHoldError{Bucket: bucket, States: []string{migstate.Moving}},
			fmt.Sprintf(migrationHoldText, ErrConflict, bucket, migrationHoldOne, migstate.Moving, migrationHoldCancel),
		},
		"one rolling back": {
			StorageMigrationHoldError{Bucket: bucket, States: []string{migstate.RollingBack}},
			fmt.Sprintf(migrationHoldText, ErrConflict, bucket, migrationHoldOne, migstate.RollingBack, migrationHoldWait),
		},
		"two, one cancellable": {
			StorageMigrationHoldError{Bucket: bucket, States: []string{migstate.RollingBack, migstate.Completed}},
			fmt.Sprintf(migrationHoldText, ErrConflict, bucket, migrationHoldMany,
				migstate.Completed+", "+migstate.RollingBack, migrationHoldCancel),
		},
		"two in one state": {
			StorageMigrationHoldError{Bucket: bucket, States: []string{migstate.Moving, migstate.Moving}},
			fmt.Sprintf(migrationHoldText, ErrConflict, bucket, migrationHoldMany, migstate.Moving, migrationHoldCancel),
		},
		"and other holders": {
			StorageMigrationHoldError{Bucket: bucket, States: []string{migstate.Provisioning}, Others: "2 collections"},
			fmt.Sprintf(migrationHoldText, ErrConflict, bucket, migrationHoldOne, migstate.Provisioning, migrationHoldCancel) +
				fmt.Sprintf(migrationHoldAlso, "2 collections"),
		},
		"a state that does not print": {
			StorageMigrationHoldError{Bucket: bucket, States: []string{"mov\ning"}},
			fmt.Sprintf(migrationHoldText, ErrConflict, bucket, migrationHoldOne, `mov\ning`, migrationHoldWait),
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := tc.err.Error(); got != tc.want {
				t.Errorf("text\n got %q\nwant %q", got, tc.want)
			}
			if !errors.Is(&tc.err, ErrConflict) {
				t.Error("not ErrConflict")
			}
		})
	}
}
