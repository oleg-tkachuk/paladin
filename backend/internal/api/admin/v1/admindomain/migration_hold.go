package admindomain

import (
	"fmt"
	"slices"
	"strings"

	"github.com/oleg-tkachuk/paladin/backend/internal/clienttext"
	"github.com/oleg-tkachuk/paladin/backend/internal/migstate"
)

// The texts a bucket held by a storage migration is refused with: the
// migrations' states, and the way out. A migration cannot be removed; it is
// cancelled (CancelTenantStorageMigration) or let finish, and it lets go of
// its buckets once it is cleaned, or failed after its rollback
// (migstate.HoldsBuckets).
const (
	migrationHoldText = "%v: bucket %q is held by %s in flight (%s); %s"
	// The holders, by how many states the migrations are in.
	migrationHoldOne  = "a storage migration"
	migrationHoldMany = "storage migrations"
	// migrationHoldCancel is the way out while a migration takes a cancel.
	migrationHoldCancel = "cancel it with CancelTenantStorageMigration and let it roll back, " +
		"or let it finish and clean up"
	// migrationHoldWait is the way out when none does: rolling back already.
	migrationHoldWait = "let its rollback finish"
	// migrationHoldAlso adds what else holds the bucket.
	migrationHoldAlso = "; it is also referenced by %s, which must be removed first"
)

// StorageMigrationHoldError is ErrConflict for a bucket held by the storage
// migrations the worker still drives, the state of each in States. The handler's reference
// count and the database's guard (migration 137) both refuse with it, so the
// caller reads the same text either way. Others is what else holds the
// bucket, as the reference count words it; "" when nothing does, or not
// known. The migrations' tenants are not named: a bucket admin need not be
// allowed to see them.
type StorageMigrationHoldError struct {
	Bucket string
	States []string
	Others string
}

func (e *StorageMigrationHoldError) Error() string {
	states := make([]string, 0, len(e.States))
	for _, s := range e.States {
		states = append(states, clienttext.Printable(s))
	}
	slices.Sort(states)
	states = slices.Compact(states)
	holder := migrationHoldOne
	if len(e.States) > 1 {
		holder = migrationHoldMany
	}
	way := migrationHoldWait
	if slices.ContainsFunc(e.States, cancellable) {
		way = migrationHoldCancel
	}
	text := fmt.Sprintf(migrationHoldText, ErrConflict, e.Bucket, holder, strings.Join(states, ", "), way)
	if e.Others != "" {
		text += fmt.Sprintf(migrationHoldAlso, e.Others)
	}
	return text
}

func (e *StorageMigrationHoldError) Unwrap() error { return ErrConflict }

// cancellable reports whether a migration in state takes a cancel.
func cancellable(state string) bool {
	_, ok := migstate.CancelTo(state)
	return ok
}
