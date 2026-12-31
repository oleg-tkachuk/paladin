package app

import (
	"os"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// The kubelet kills a pod terminationGracePeriodSeconds after SIGTERM, whatever
// Shutdown is doing, so the chart's default must hold the whole of it: the
// drain pause, the listeners' timeout, and something left for closing the pool.
func TestTheChartGivesShutdownTimeToFinish(t *testing.T) {
	const closing = 5 * time.Second
	raw, err := os.ReadFile("../../deploy/chart/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var values struct {
		TerminationGracePeriodSeconds int `yaml:"terminationGracePeriodSeconds"`
		Config                        struct {
			Runtime struct {
				ShutdownTimeout string `yaml:"shutdown_timeout"`
			} `yaml:"runtime"`
		} `yaml:"config"`
	}
	if err := yaml.Unmarshal(raw, &values); err != nil {
		t.Fatal(err)
	}
	timeout, err := time.ParseDuration(values.Config.Runtime.ShutdownTimeout)
	if err != nil {
		t.Fatal(err)
	}
	grace := time.Duration(values.TerminationGracePeriodSeconds) * time.Second
	if need := readyDrainPause + timeout + closing; grace < need {
		t.Errorf("terminationGracePeriodSeconds is %s; shutdown needs %s", grace, need)
	}
}
