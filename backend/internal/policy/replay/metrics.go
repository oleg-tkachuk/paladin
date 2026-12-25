package replay

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

var (
	duration        metric.Float64Histogram
	unfaithfulTotal metric.Int64Counter
)

func init() {
	meter := otel.Meter("github.com/oleg-tkachuk/paladin/internal/policy/replay")
	var err error
	if duration, err = meter.Float64Histogram("paladin.policy_replay.duration",
		metric.WithDescription("Time a finished policy replay took"), metric.WithUnit("s")); err != nil {
		otel.Handle(err)
	}
	if unfaithfulTotal, err = meter.Int64Counter("paladin.policy_replay.unfaithful_inputs",
		metric.WithDescription("Recorded decisions a replay under the same policy answered differently")); err != nil {
		otel.Handle(err)
	}
}

func observe(ctx context.Context, took time.Duration, unfaithful int) {
	duration.Record(ctx, took.Seconds())
	if unfaithful > 0 {
		unfaithfulTotal.Add(ctx, int64(unfaithful))
	}
}
