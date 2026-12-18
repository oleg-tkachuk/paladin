package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/app"
)

// The MCP listener answered without the CSP, framing and sniffing headers the
// data, iam, admin and session listeners set, on /mcp and on its OAuth
// metadata alike.
func TestMCPHTTPHandlerSetsSecurityHeaders(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{}"))
	})
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/no-such-path"} {
		rec := httptest.NewRecorder()
		mcpHTTPHandler(mux).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		for _, h := range []string{"Content-Security-Policy", "X-Frame-Options", "X-Content-Type-Options", "Referrer-Policy"} {
			if rec.Header().Get(h) == "" {
				t.Errorf("%s: no %s", path, h)
			}
		}
	}
}

// The ingest ops listener answered without the security headers too.
func TestIngestOpsMuxSetsSecurityHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	ingestOpsMux(&app.SharedDeps{}, nil, zap.NewNop()).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/no-such-path", nil))
	for _, h := range []string{"Content-Security-Policy", "X-Frame-Options", "X-Content-Type-Options", "Referrer-Policy"} {
		if rec.Header().Get(h) == "" {
			t.Errorf("no %s", h)
		}
	}
}
