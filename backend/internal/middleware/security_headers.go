package middleware

import "net/http"

// apiSecurityHeaders are the headers every API response carries. The planes
// answer RPCs with JSON or protobuf, never a page a browser renders, so the
// policy denies everything a document could load or embed.
//
// HSTS holds clients to TLS on this host, which the console's own
// includeSubDomains covers only for a browser that has opened the console
// first. A response a client reads over plain HTTP, such as a port-forward,
// carries it harmlessly: browsers ignore HSTS outside TLS.
var apiSecurityHeaders = [][2]string{
	{"Strict-Transport-Security", "max-age=63072000; includeSubDomains"},
	{"Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'"},
	{"X-Frame-Options", "DENY"},
	{"X-Content-Type-Options", "nosniff"},
	{"Referrer-Policy", "no-referrer"},
}

// SecurityHeaders sets apiSecurityHeaders on every response of next,
// before next writes, so an error or a 404 carries them too.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		for _, kv := range apiSecurityHeaders {
			h.Set(kv[0], kv[1])
		}
		next.ServeHTTP(w, r)
	})
}
