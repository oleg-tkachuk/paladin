package config

import "fmt"

// maxQuotaAlertPercent is the highest threshold: usage at its cap.
const maxQuotaAlertPercent = 100

// validateQuotaAlerts refuses thresholds the job could not announce in order:
// none at all, one outside 1 to 100, or a list that does not ascend.
func (c *Config) validateQuotaAlerts() error {
	a := c.Worker.Jobs.QuotaAlerts
	if a.Interval <= 0 {
		return nil
	}
	if len(a.Thresholds) == 0 {
		return fmt.Errorf("worker.jobs.quota_alerts.thresholds is empty; set interval to 0 to turn the job off")
	}
	last := 0
	for _, t := range a.Thresholds {
		if t < 1 || t > maxQuotaAlertPercent {
			return fmt.Errorf("worker.jobs.quota_alerts.thresholds: %d is not a percent from 1 to %d", t, maxQuotaAlertPercent)
		}
		if t <= last {
			return fmt.Errorf("worker.jobs.quota_alerts.thresholds: %d after %d; list them ascending, each once", t, last)
		}
		last = t
	}
	return nil
}
