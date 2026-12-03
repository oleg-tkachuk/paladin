package eventtype

import "testing"

func TestOptIn(t *testing.T) {
	cases := []struct {
		typ  string
		want bool
	}{
		{CapabilityCharged, true},
		{CapabilityRefunded, true},
		{AuditPrefix + "create_tenant", true},
		// The prefix alone names no action.
		{AuditPrefix, false},
		{"paladin.auditor.created", false},
		{TenantCreated, false},
		{ObjectUploaded, false},
		{SubscriptionTest, false},
		{"", false},
	}
	for _, tc := range cases {
		if got := OptIn(tc.typ); got != tc.want {
			t.Errorf("OptIn(%q) = %v, want %v", tc.typ, got, tc.want)
		}
	}
}
