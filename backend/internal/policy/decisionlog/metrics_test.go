package decisionlog

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// One provider for the package: the instruments delegate to the first one set.
var metricsReader = func() sdkmetric.Reader {
	r := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(r)))
	return r
}()

// counted is the value of the counter name over the points carrying attrs.
func counted(t *testing.T, name string, attrs ...attribute.KeyValue) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	require.NoError(t, metricsReader.Collect(t.Context(), &rm))
	want := attribute.NewSet(attrs...)
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != name || !ok {
				continue
			}
			for _, p := range sum.DataPoints {
				if p.Attributes.Equals(&want) {
					total += p.Value
				}
			}
		}
	}
	return total
}

// What an unreachable database loses shows in the metrics, the only place
// left to say so. Not parallel: the counters are the process's.
func TestDecisionsAnUnreachableDatabaseLosesAreCounted(t *testing.T) {
	const (
		decisions = "paladin.authz_decision_log.decisions"
		failures  = "paladin.authz_decision_log.flush_failures"
	)
	notRecorded := attribute.Bool(attrRecorded, false)
	lost, failed := counted(t, decisions, notRecorded), counted(t, failures)

	r := testRecorder(&memWriter{err: errors.New("connection refused")})
	r.Start()
	r.RecordDecision(decision("p", "k"))
	r.RecordDecision(decision("p", "other"))
	r.Close()

	assert.EqualValues(t, 2, counted(t, decisions, notRecorded)-lost)
	assert.Positive(t, counted(t, failures)-failed)
}
