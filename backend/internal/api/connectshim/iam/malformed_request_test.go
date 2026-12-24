package iam

import (
	"testing"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/shimtest"
)

func TestIAMShimsRefuseMalformedRequests(t *testing.T) {
	requests := iamRequests()
	for name, server := range map[string]any{
		"Auth":         &AuthServer{H: failingAuth{}},
		"User":         &UserServer{H: failingUser{}},
		"UserSettings": &UserSettingsServer{H: failingUserSettings{}},
	} {
		t.Run(name, func(t *testing.T) {
			shimtest.RefusesMalformedRequests(t.Context(), t, server, errBoom, requests[name], nil)
		})
	}
}
