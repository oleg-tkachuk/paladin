package config

import "fmt"

// validateAuthzDecisionLog refuses a decision log that would keep nothing, or
// keep it forever.
func (c *Config) validateAuthzDecisionLog() error {
	if !c.Features.AuthzDecisionLog {
		return nil
	}
	l := c.AuthzDecisionLog
	switch {
	case l.Retention <= 0:
		return fmt.Errorf("authz_decision_log.retention %s must be positive", l.Retention)
	case l.SamplesPerGroup <= 0:
		return fmt.Errorf("authz_decision_log.samples_per_group %d must be positive", l.SamplesPerGroup)
	case l.MaxGroupsPerTenant <= 0:
		return fmt.Errorf("authz_decision_log.max_groups_per_tenant %d must be positive", l.MaxGroupsPerTenant)
	}
	return nil
}
