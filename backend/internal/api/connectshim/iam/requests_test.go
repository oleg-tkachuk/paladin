package iam

import (
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/shimtest"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/iam/v1"
)

var (
	reqTenant = uuid.MustParse("11111111-1111-4111-8111-111111111111")
	reqUser   = uuid.MustParse("22222222-2222-4222-8222-222222222222")
)

// iamRequests is a request each RPC of each server accepts, by server.
func iamRequests() map[string]shimtest.Requests {
	tenantID := reqTenant.String()
	tenant := "tenants/" + tenantID
	user := tenant + "/users/" + reqUser.String()
	settings := "users/" + reqUser.String()

	return map[string]shimtest.Requests{
		"Auth": {
			"Login":             &pb.LoginRequest{Subject: "tester", Password: "p"},
			"RefreshToken":      &pb.RefreshTokenRequest{RefreshToken: "rt"},
			"Revoke":            &pb.RevokeRequest{Token: "rt"},
			"WhoAmI":            &pb.WhoAmIRequest{},
			"ChangePassword":    &pb.ChangePasswordRequest{OldPassword: "old", NewPassword: "new"},
			"ExchangeAudience":  &pb.ExchangeAudienceRequest{RefreshToken: "rt", TargetAudience: "paladin-data"},
			"ListMyMemberships": &pb.ListMyMembershipsRequest{},
			"SwitchTenant":      &pb.SwitchTenantRequest{TargetTenantId: tenantID},
		},
		"User": {
			"CreateUser":           &pb.CreateUserRequest{Parent: tenant, Subject: "tester", InitialPassword: "p"},
			"GetUser":              &pb.GetUserRequest{Name: user},
			"UpdateUser":           &pb.UpdateUserRequest{Name: user, ResourceVersion: "1"},
			"DeleteUser":           &pb.DeleteUserRequest{Name: user, ResourceVersion: "1"},
			"ListUsers":            &pb.ListUsersRequest{Parent: tenant},
			"GrantScopes":          &pb.GrantScopesRequest{Name: user},
			"RevokeScopes":         &pb.RevokeScopesRequest{Name: user},
			"ResetPassword":        &pb.ResetPasswordRequest{Name: user},
			"ListOAuthGrants":      &pb.ListOAuthGrantsRequest{Name: user},
			"RevokeOAuthGrant":     &pb.RevokeOAuthGrantRequest{Name: user, GrantId: "33333333-3333-4333-8333-333333333333"},
			"ListUserCapabilities": &pb.ListUserCapabilitiesRequest{Name: user},
		},
		"UserSettings": {
			"GetMine":       &pb.GetMineRequest{},
			"UpdateMine":    &pb.UpdateMineRequest{Theme: "dark"},
			"GetForUser":    &pb.GetForUserRequest{Name: settings},
			"ListByTenant":  &pb.ListByTenantRequest{Parent: tenant},
			"DeleteForUser": &pb.DeleteForUserRequest{Name: settings},
		},
	}
}
