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
		change func(*AuthzDecisionLog)
		want   string
	}{
		"valid":      {func(*AuthzDecisionLog) {}, ""},
		"retention":  {func(l *AuthzDecisionLog) { l.Retention = 0 }, "authz_decision_log.retention"},
		"samples":    {func(l *AuthzDecisionLog) { l.SamplesPerGroup = 0 }, "authz_decision_log.samples_per_group"},
		"max_groups": {func(l *AuthzDecisionLog) { l.MaxGroupsPerTenant = 0 }, "authz_decision_log.max_groups_per_tenant"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := &Config{Features: Features{AuthzDecisionLog: true}, AuthzDecisionLog: valid}
			tc.change(&c.AuthzDecisionLog)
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
