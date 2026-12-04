package data

import (
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

// An object names the version it reads as, by the name ListObjectVersions
// gives that version; one with no version recorded names none. Before, no
// read said which version was current.
func TestObjectNamesItsCurrentVersion(t *testing.T) {
	version := uuid.NewV7()
	for name, tc := range map[string]struct {
		current uuid.UUID
		want    func(o *objecth.Object) string
	}{
		"versioned": {version, func(o *objecth.Object) string {
			return paladin.ObjectVersionName{ObjectName: objectName(o), Version: version.String()}.String()
		}},
		"no versions": {uuid.Nil(), func(*objecth.Object) string { return "" }},
	} {
		t.Run(name, func(t *testing.T) {
			o := &objecth.Object{TenantID: tenantA, Collection: "docs", ObjectID: objUUID, CurrentVersionID: tc.current}
			if got := objectToProto(o).GetCurrentVersion(); got != tc.want(o) {
				t.Errorf("current_version = %q, want %q", got, tc.want(o))
			}
		})
	}
}
