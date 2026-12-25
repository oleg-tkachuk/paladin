package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateAuthzDecisionLog(t *testing.T) {
	t.Parallel()
	valid := AuthzDecisionLog{Retention: time.Hour, SamplesPerGroup: 1, MaxGroupsPerTenant: 1}
	for name, tc := range map[string]struct {
		change func(*Config)
		want   string
	}{
		"valid":      {func(*Config) {}, ""},
		"retention":  {func(c *Config) { c.AuthzDecisionLog.Retention = 0 }, "authz_decision_log.retention"},
		"samples":    {func(c *Config) { c.AuthzDecisionLog.SamplesPerGroup = 0 }, "authz_decision_log.samples_per_group"},
		"max_groups": {func(c *Config) { c.AuthzDecisionLog.MaxGroupsPerTenant = 0 }, "authz_decision_log.max_groups_per_tenant"},
		"inputs":     {func(c *Config) { c.Limits.PolicyReplay.MaxInputs = 0 }, "limits.policy_replay.max_inputs"},
		"concurrent": {func(c *Config) { c.Limits.PolicyReplay.MaxConcurrent = 0 }, "limits.policy_replay.max_concurrent"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := &Config{Features: Features{AuthzDecisionLog: true}, AuthzDecisionLog: valid}
			c.Limits.PolicyReplay = PolicyReplay{MaxInputs: 1, MaxConcurrent: 1}
			tc.change(c)
			err := c.validateAuthzDecisionLog()
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.want)
			c.Features.AuthzDecisionLog = false
			assert.NoError(t, c.validateAuthzDecisionLog(), "off, nothing is checked")
		})
	}
}
