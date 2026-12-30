package iam

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/limes"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/shimtest"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/iam/v1/authh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/iam/v1/userh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/iam/v1/usersettingsh"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	authstore "github.com/oleg-tkachuk/paladin/backend/internal/auth/store"
)

// answered is a user as a handler answers it.
var answered = authstore.User{UserID: reqUser, TenantID: reqTenant, Subject: "ada"}

// answeringAuth succeeds where failingAuth fails.
type answeringAuth struct{}

func (answeringAuth) ChangePassword(context.Context, string, string) error { return nil }
func (answeringAuth) Revoke(context.Context, string) error                 { return nil }
func (answeringAuth) ExchangeAudience(context.Context, authh.ExchangeAudienceInput) (*authh.ExchangeAudienceOutput, error) {
	return &authh.ExchangeAudienceOutput{AccessToken: "exchanged-access", AccessExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (answeringAuth) ListMyMemberships(context.Context, authh.ListMembershipsInput) ([]authh.Membership, string, error) {
	return []authh.Membership{{TenantID: reqTenant, TenantSlug: "acme", Roles: []string{"tenant.admin"}}}, "next-page", nil
}
func (answeringAuth) Login(context.Context, authh.LoginInput) (*authh.LoginOutput, error) {
	return &authh.LoginOutput{User: answered, AccessToken: "login-access", RefreshToken: "login-refresh"}, nil
}
func (answeringAuth) RefreshToken(context.Context, authh.RefreshInput) (*authh.RefreshOutput, error) {
	return &authh.RefreshOutput{AccessToken: "refreshed-access", RefreshToken: "refreshed-refresh"}, nil
}
func (answeringAuth) SwitchTenant(context.Context, authh.SwitchTenantInput) (*authh.SwitchTenantOutput, error) {
	return &authh.SwitchTenantOutput{User: answered, AccessToken: "switched-access", RefreshToken: "switched-refresh"}, nil
}
func (answeringAuth) WhoAmI(context.Context, string) (*authh.WhoAmIOutput, error) {
	return &authh.WhoAmIOutput{User: answered}, nil
}

// answeringUser succeeds where failingUser fails.
type answeringUser struct{}

func (answeringUser) CreateUser(context.Context, userh.CreateUserInput) (*authstore.User, error) {
	return &answered, nil
}
func (answeringUser) DeleteUser(context.Context, userh.UserRef, int64) error { return nil }
func (answeringUser) GetUser(context.Context, userh.UserRef) (*authstore.User, error) {
	return &answered, nil
}
func (answeringUser) GrantScopes(context.Context, userh.UserRef, []auth.Scope) (*authstore.User, error) {
	return &answered, nil
}
func (answeringUser) ListUsers(context.Context, userh.ListUsersInput) ([]authstore.User, string, error) {
	return []authstore.User{answered}, "next-page", nil
}
func (answeringUser) ResetPassword(context.Context, userh.UserRef, string) (string, error) {
	return "generated-secret", nil
}
func (answeringUser) RevokeScopes(context.Context, userh.UserRef, []auth.Scope) (*authstore.User, error) {
	return &answered, nil
}
func (answeringUser) UpdateUser(context.Context, userh.UpdateUserInput) (*authstore.User, error) {
	return &answered, nil
}
func (answeringUser) ListOAuthGrants(context.Context, userh.UserRef, bool) ([]authstore.UserOAuthGrant, error) {
	return []authstore.UserOAuthGrant{{ID: reqUser, GrantedAt: time.Now(), RefreshedAt: time.Now(), ExpiresAt: time.Now()}}, nil
}
func (answeringUser) RevokeOAuthGrant(context.Context, userh.UserRef, uuid.UUID) error { return nil }
func (answeringUser) ListUserCapabilities(context.Context, userh.UserRef, userh.UserCapabilitiesPage) (userh.UserCapabilities, error) {
	return userh.UserCapabilities{Page: limes.Page[limes.RecordListing]{Items: []limes.RecordListing{{}}, Next: "next-page"}}, nil
}

// answeringUserSettings succeeds where failingUserSettings fails.
type answeringUserSettings struct{}

func (answeringUserSettings) settings() *usersettingsh.Settings {
	return &usersettingsh.Settings{UserID: reqUser, TenantID: reqTenant, Theme: "solarized"}
}
func (answeringUserSettings) DeleteForUser(context.Context, uuid.UUID) error { return nil }
func (s answeringUserSettings) GetForUser(context.Context, uuid.UUID) (*usersettingsh.Settings, error) {
	return s.settings(), nil
}
func (s answeringUserSettings) GetMine(context.Context) (*usersettingsh.Settings, error) {
	return s.settings(), nil
}
func (s answeringUserSettings) ListByTenant(context.Context, uuid.UUID, int32) ([]usersettingsh.Settings, error) {
	return []usersettingsh.Settings{*s.settings()}, nil
}
func (s answeringUserSettings) UpdateMine(context.Context, usersettingsh.UpdateMineInput) (*usersettingsh.Settings, error) {
	return s.settings(), nil
}

func TestIAMShimsCarryTheHandlersAnswer(t *testing.T) {
	ctx := auth.WithPrincipal(t.Context(), &auth.Principal{Subject: "ada", TenantID: reqTenant})
	requests := iamRequests()
	user, settings := []string{"ada"}, []string{"solarized"}
	for name, tc := range map[string]struct {
		server  any
		answers shimtest.Answers
	}{
		"Auth": {&AuthServer{H: answeringAuth{}}, shimtest.Answers{
			"Login":             {"login-access", "login-refresh", "ada"},
			"RefreshToken":      {"refreshed-access", "refreshed-refresh"},
			"Revoke":            nil,
			"WhoAmI":            user,
			"ChangePassword":    nil,
			"ExchangeAudience":  {"exchanged-access"},
			"ListMyMemberships": {"acme", "tenant.admin", "next-page"},
			"SwitchTenant":      {"switched-access", "switched-refresh", "ada"},
		}},
		"User": {&UserServer{H: answeringUser{}}, shimtest.Answers{
			"CreateUser":           user,
			"GetUser":              user,
			"UpdateUser":           user,
			"DeleteUser":           nil,
			"ListUsers":            {"ada", "next-page"},
			"GrantScopes":          user,
			"RevokeScopes":         user,
			"ResetPassword":        {"generated-secret"},
			"ListOAuthGrants":      {reqUser.String()},
			"RevokeOAuthGrant":     nil,
			"ListUserCapabilities": {"next-page"},
		}},
		"UserSettings": {&UserSettingsServer{H: answeringUserSettings{}}, shimtest.Answers{
			"GetMine":       settings,
			"UpdateMine":    settings,
			"GetForUser":    settings,
			"ListByTenant":  settings,
			"DeleteForUser": nil,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			shimtest.CarriesAnswers(ctx, t, tc.server, requests[name], tc.answers)
		})
	}
}
