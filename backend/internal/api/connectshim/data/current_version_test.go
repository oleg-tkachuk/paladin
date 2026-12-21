package data

import (
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
)

// An object says which version it reads as, by the id ListObjectVersions
// gives that version; one with no versions says none.
func TestObjectNamesItsCurrentVersionID(t *testing.T) {
	version := uuid.NewV7()
	for name, tc := range map[string]struct {
		current uuid.UUID
		want    string
	}{
		"versioned":   {version, version.String()},
		"no versions": {uuid.Nil(), ""},
	} {
		o := &objecth.Object{TenantID: tenantA, Collection: "docs", ObjectID: objUUID, CurrentVersionID: tc.current}
		if got := objectToProto(o).GetCurrentVersionId(); got != tc.want {
			t.Errorf("%s: current_version_id = %q, want %q", name, got, tc.want)
		}
	}
}
