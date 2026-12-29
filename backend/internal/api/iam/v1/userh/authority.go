package userh

import (
	"slices"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
)

// Roles of the default tenant policy, granted to nobody by name elsewhere.
const (
	roleCollectionAdmin = "collection:admin"
	rolePolicyAuthor    = "policy.author"
)

// memberRoles carry no authority over anybody else, so whoever may manage a
// tenant's users may grant them.
var memberRoles = []string{apiutil.RoleTenantUser, apiutil.RoleMCPOperator}

// tenantAdminGrants are the roles a tenant.admin may grant without holding
// them: their reach ends at the tenant it administers. An explicit list, so a
// role an operator adds is platform.admin's to grant until it is named here.
var tenantAdminGrants = []string{roleCollectionAdmin, rolePolicyAuthor}

// mayGrantRole reports whether p may give role to a user, or manage a user
// who holds it.
func mayGrantRole(p *auth.Principal, role string) bool {
	if p.HasRole(apiutil.RolePlatformAdmin) || p.HasRole(role) || slices.Contains(memberRoles, role) {
		return true
	}
	return p.HasRole(apiutil.RoleTenantAdmin) && slices.Contains(tenantAdminGrants, role)
}

// checkRoles refuses a role p may not grant. Cedar decides whether p manages
// the user; it is never shown the roles, so this is the gate on them.
func checkRoles(p *auth.Principal, roles []string) error {
	for _, role := range roles {
		if !mayGrantRole(p, role) {
			return connect.Errorf(connect.CodePermissionDenied,
				"granting role %q is beyond the caller's authority", role)
		}
	}
	return nil
}

// isWildcard reports whether s admits every resource.
func isWildcard(s auth.Scope) bool { return s.Type == auth.ScopeWildcard }

// confined reports whether scopes narrow their holder. No scopes narrow
// nothing, and neither does the wildcard.
func confined(scopes []auth.Scope) bool {
	return len(scopes) > 0 && !slices.ContainsFunc(scopes, isWildcard)
}

// checkGrantedScopes refuses the wildcard from anyone but a platform admin.
func checkGrantedScopes(p *auth.Principal, added []auth.Scope) error {
	if !hasPlatformAdmin(p) && slices.ContainsFunc(added, isWildcard) {
		return connect.NewError(connect.CodePermissionDenied,
			"granting the wildcard scope requires platform.admin")
	}
	return nil
}

// checkHeldScopes refuses scopes, all that a user of tenant holds or would,
// when they reach further than p's own. An unconfined caller passes; for a
// confined one an unscoped user is the widest of all.
func checkHeldScopes(p *auth.Principal, tenant uuid.UUID, scopes []auth.Scope) error {
	if !confined(p.Scopes) {
		return nil
	}
	if !confined(scopes) {
		return connect.NewError(connect.CodePermissionDenied,
			"a scoped caller may not manage or create an unscoped user")
	}
	wholeTenant := slices.Contains(p.Scopes, auth.Scope{Type: auth.ScopeTenant, Value: tenant.String()})
	for _, s := range scopes {
		if slices.Contains(p.Scopes, s) || (wholeTenant && s.Type != auth.ScopeTenant) {
			continue
		}
		return connect.Errorf(connect.CodePermissionDenied,
			"scope %q is beyond the caller's own", s.String())
	}
	return nil
}
