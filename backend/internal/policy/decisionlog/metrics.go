package decisionlog

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

var (
	decisionsTotal     metric.Int64Counter
	flushFailuresTotal metric.Int64Counter
)

func init() {
	meter := otel.Meter("github.com/oleg-tkachuk/paladin/internal/policy/decisionlog")
	var err error
	if decisionsTotal, err = meter.Int64Counter("paladin.authz_decision_log.decisions",
		metric.WithDescription("Authorization decisions the decision log saw, by whether it recorded them")); err != nil {
		otel.Handle(err)
	}
	if flushFailuresTotal, err = meter.Int64Counter("paladin.authz_decision_log.flush_failures",
		metric.WithDescription("Writes of the decision log that failed and are retried with the next window")); err != nil {
		otel.Handle(err)
	}
}

const attrRecorded = "recorded"

func countDecisions(ctx context.Context, recorded, not int64) {
	if recorded > 0 {
		decisionsTotal.Add(ctx, recorded, metric.WithAttributes(attribute.Bool(attrRecorded, true)))
	}
	if not > 0 {
		decisionsTotal.Add(ctx, not, metric.WithAttributes(attribute.Bool(attrRecorded, false)))
	}
}

func countFlushFailure(ctx context.Context) { flushFailuresTotal.Add(ctx, 1) }
