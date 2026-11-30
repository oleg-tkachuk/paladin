package operations

import "github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"

// recorded is o as the store reads it: every row records the path of its
// bytes (objects.storage_key is NOT NULL). A fixture that set none gets its
// row's own layout, "<tenant>/_<object id>/<key>", which no composition of
// its collection and key gives (ADR-0052).
func recorded(o objecth.Object) objecth.Object {
	if o.StorageKey == "" {
		o.StorageKey = o.TenantID.String() + "/_" + o.ObjectID.String() + "/" + o.Key
	}
	return o
}
