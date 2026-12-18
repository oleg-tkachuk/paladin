package middleware

import "github.com/oleg-tkachuk/paladin/backend/internal/reqctx"

const (
	// PathMetrics is the Prometheus scrape path.
	PathMetrics = "/metrics"

	// HeaderRequestID is the inbound correlation id the audit interceptor
	// reads.
	HeaderRequestID = reqctx.HeaderRequestID

	// HeaderUserAgent names the calling client: the SDK, its version and the
	// application's suffix. The audit log records it.
	HeaderUserAgent = "User-Agent"

	// MaxAuditUserAgentBytes is as much of a User-Agent as an audit entry
	// keeps; AuditLogEntry.user_agent documents the same bound.
	MaxAuditUserAgentBytes = 256
)
