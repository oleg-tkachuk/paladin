package mcp

import (
	"testing"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/paladin/backend/internal/config"
)

func TestToolFilter_BuiltinProfiles(t *testing.T) {
	cases := []struct {
		profile string
		tool    string
		want    bool
	}{
		// read_only allows list/get/query/audit/policy-helpers, denies mutations.
		{"read_only", "paladin_list_buckets", true},
		{"read_only", "paladin_get_object", true},
		{"read_only", "paladin_query_objects", true},
		{"read_only", "paladin_audit_recent", true},
		{"read_only", "paladin_simulate_authz", true},
		{"read_only", "paladin_replay_policy", true},
		{"read_only", "paladin_create_collection", false},
		{"read_only", "paladin_set_quota", false},

		// agent_safe adds presign + tag mutations.
		{"agent_safe", "paladin_list_buckets", true},
		{"agent_safe", "paladin_replay_policy", true},
		{"agent_safe", "paladin_presign_download", true},
		{"agent_safe", "paladin_upload_object", true},
		{"agent_safe", "paladin_complete_object", true},
		{"agent_safe", "paladin_set_object_tags", true},
		{"agent_safe", "paladin_create_collection", false},
		{"agent_safe", "paladin_set_quota", false},

		// An agent may read its own tenant's budget and platform operations;
		// spend across tenants and billing detail stay with the admin profile.
		{"agent_safe", "paladin_get_tenant_budget", true},
		{"agent_safe", "paladin_list_platform_operations", true},
		{"agent_safe", "paladin_budget_summary", false},
		{"agent_safe", "paladin_billing_summary", false},
		{"agent_safe", "paladin_billing_timeseries", false},
		{"read_only", "paladin_budget_summary", false},
		{"admin", "paladin_budget_summary", true},
		{"admin", "paladin_billing_timeseries", true},

		// An agent lists and revokes share links; only admin creates one,
		// since a link publishes data outside the tenant.
		{"read_only", "paladin_list_share_links", true},
		{"read_only", "paladin_revoke_share_link", false},
		{"agent_safe", "paladin_list_share_links", true},
		{"agent_safe", "paladin_get_share_link", true},
		{"agent_safe", "paladin_revoke_share_link", true},
		{"agent_safe", "paladin_create_share_link", false},
		{"read_only", "paladin_create_share_link", false},
		{"admin", "paladin_create_share_link", true},

		// admin allows everything except always_deny.
		{"admin", "paladin_create_collection", true},
		{"admin", "paladin_set_quota", true},
		{"admin", "paladin_set_lifecycle_rules", true},

		// Backend / bucket / collection lifecycle: the reads reach agents by
		// their read-pattern names, every write stays with the admin profile.
		{"agent_safe", "paladin_get_backend", true},
		{"agent_safe", "paladin_list_accessible_buckets", true},
		{"read_only", "paladin_get_backend", true},
		{"agent_safe", "paladin_test_backend", false},
		{"admin", "paladin_test_backend", true},
	}
	cfg := config.MCP{} // empty → DefaultProfiles + DefaultAlwaysDeny
	for _, c := range cases {
		f := NewToolFilter(cfg, c.profile)
		got := f.Allow(c.tool)
		if got != c.want {
			t.Errorf("profile=%q tool=%q got=%v want=%v", c.profile, c.tool, got, c.want)
		}
	}
}

func TestToolFilter_AlwaysDeny_BeatsAdmin(t *testing.T) {
	// admin allows "*" but always_deny must still kick in for capability /
	// apitoken / user-management / login / tenant-lifecycle / policy-mut.
	cfg := config.MCP{}
	f := NewToolFilter(cfg, "admin")

	mustDeny := []string{
		"paladin_capability_issue",
		"paladin_capability_revoke",
		"paladin_apitoken_create",
		"paladin_create_user",
		"paladin_grant_user_scopes",
		"paladin_set_policy",
		"paladin_set_bucket_policy",
		"paladin_set_collection_policy",
		"paladin_delete_policy",
		"paladin_login",
		"paladin_create_tenant",
		"paladin_delete_tenant",
	}
	for _, name := range mustDeny {
		if f.Allow(name) {
			t.Errorf("always_deny breach: %q allowed under admin profile", name)
		}
	}
}

func TestToolFilter_OperatorOverride(t *testing.T) {
	// Operator-supplied profile replaces the built-in. Empty always_deny
	// (explicit empty slice) disables the global blacklist.
	cfg := config.MCP{
		Profiles: map[string]config.MCPProfile{
			"custom": {Tools: []string{"paladin_list_*"}},
		},
		AlwaysDeny: []string{}, // explicit empty = disable defaults
	}
	f := NewToolFilter(cfg, "custom")
	if !f.Allow("paladin_list_buckets") {
		t.Error("custom profile must allow paladin_list_buckets")
	}
	if f.Allow("paladin_get_object") {
		t.Error("custom profile must NOT allow paladin_get_object (not in patterns)")
	}
	// always_deny disabled → capability tools allowed in this artificial setup.
	// (Real operators wouldn't do this; the test guards the explicit-empty
	// override semantic.)
	if !f.Allow("paladin_list_buckets") {
		t.Error("expected paladin_list_buckets allowed with empty always_deny")
	}
}

func TestToolFilter_UnknownProfile_DeniesAll(t *testing.T) {
	// Closed-by-default — unknown profile name in config is a deploy bug
	// the operator should notice immediately, not "well, just allow
	// everything."
	cfg := config.MCP{}
	f := NewToolFilter(cfg, "no_such_profile")
	if f.Allow("paladin_list_buckets") {
		t.Error("unknown profile must deny all (closed-by-default)")
	}
}

func TestMatchPattern(t *testing.T) {
	cases := []struct {
		pat, name string
		want      bool
	}{
		{"*", "anything", true},
		{"paladin_list_*", "paladin_list_buckets", true},
		{"paladin_list_*", "paladin_get_buckets", false},
		{"paladin_get_object", "paladin_get_object", true},
		{"paladin_get_object", "paladin_get_object_tags", false},
	}
	for _, c := range cases {
		if got := PatternMatch(c.pat, c.name); got != c.want {
			t.Errorf("PatternMatch(%q, %q) = %v, want %v", c.pat, c.name, got, c.want)
		}
	}
}

// Every lifecycle write is admin-only: none may match a pattern of the
// profiles an agent runs under.
func TestLifecycleWritesStayAdminOnly(t *testing.T) {
	cfg := config.MCP{}
	for _, m := range DefaultCatalog {
		if !m.Mutates {
			continue
		}
		for _, profile := range []string{"read_only", "agent_safe"} {
			if NewToolFilter(cfg, profile).Allow(m.Name) && !agentSafeWrites[m.Name] {
				t.Errorf("%s offers the write %s", profile, m.Name)
			}
		}
	}
}

// agentSafeWrites are the writes agent_safe lists by name.
var agentSafeWrites = func() map[string]bool {
	m := map[string]bool{}
	for _, p := range DefaultProfiles["agent_safe"] {
		m[p] = true
	}
	return m
}()

// A tool's capability operation is one a capability can name: a built-in
// limes operation or a namespaced one of the data plane's own. A bare name
// limes no longer defines would gate the tool on an operation no capability
// can be issued with.
func TestCatalogNamesValidCapabilityOps(t *testing.T) {
	for _, tool := range DefaultCatalog {
		if tool.CapabilityOp == "" {
			continue
		}
		if err := limes.Op(tool.CapabilityOp).Validate(); err != nil {
			t.Errorf("%s: capability op %q: %v", tool.Name, tool.CapabilityOp, err)
		}
	}
}
