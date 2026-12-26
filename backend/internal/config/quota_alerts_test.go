package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateQuotaAlerts(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		thresholds []int
		want       string
	}{
		"the default":   {[]int{80, 90, 100}, ""},
		"one":           {[]int{1}, ""},
		"none":          {nil, "is empty"},
		"zero":          {[]int{0, 80}, "0 is not a percent"},
		"above the cap": {[]int{80, 101}, "101 is not a percent"},
		"descending":    {[]int{90, 80}, "80 after 90"},
		"repeated":      {[]int{80, 80}, "80 after 80"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := &Config{}
			c.Worker.Jobs.QuotaAlerts = QuotaAlerts{Interval: time.Minute, Thresholds: tc.thresholds}
			err := c.validateQuotaAlerts()
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.want)
			c.Worker.Jobs.QuotaAlerts.Interval = 0
			assert.NoError(t, c.validateQuotaAlerts(), "off, nothing is checked")
		})
	}
}
