package data

import (
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink"
)

func TestShareLinkToProtoCarriesWhetherItsVersionIsCurrent(t *testing.T) {
	for _, current := range []bool{true, false} {
		v := sharelink.View{Link: sharelink.Link{
			ID: uuid.NewV7(), TenantID: uuid.NewV7(), ObjectID: uuid.NewV7(), Collection: "docs",
			VersionID: uuid.NewV7(), VersionCurrent: current,
		}}
		if got := shareLinkToProto(v).GetVersionCurrent(); got != current {
			t.Errorf("version_current = %v, want %v", got, current)
		}
	}
}
