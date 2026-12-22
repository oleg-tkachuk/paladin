// Command flawed is a server with every flaw the nuclei templates in
// ../templates look for, so the gate can prove each template still matches
// before it trusts a clean scan: a template that never matches passes too.
//
//	go run ./tests/api/security/nuclei/flawed -addr 127.0.0.1:18080
//
// It is a fixture, never a Paladin component: nothing here is safe to copy.
package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"
)

// StorageSecret is the credential the fixture echoes: the compose stack's
// storage secret, which credential-echo looks for by default.
const StorageSecret = "paladin-e2e-secret-key" // #nosec G101 -- the compose stack's published dev credential, echoed on purpose

func main() {
	addr := flag.String("addr", "127.0.0.1:18080", "listen address")
	flag.Parse()
	srv := &http.Server{Addr: *addr, Handler: handler(), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// cors: any origin may read any answer.
		if o := r.Header.Get("Origin"); o != "" {
			w.Header().Set("Access-Control-Allow-Origin", o)
		}
		// trace-method: the request comes back.
		if r.Method == http.MethodTrace {
			dump, _ := httputil.DumpRequest(r, false)
			w.Header().Set("Content-Type", "message/http")
			_, _ = w.Write(dump) // #nosec G705 -- the echo is the flaw trace-method looks for
			return
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// share-origin: the share host serves the API, and its pages cache.
		if strings.HasPrefix(r.URL.Path, "/s/") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!DOCTYPE html><title>share</title>"))
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/debug/pprof"):
			_, _ = w.Write([]byte("goroutine profile: total 1\nfull goroutine stack dump\n"))
		case r.URL.Path == "/.env":
			_, _ = w.Write([]byte("PALADIN_DATASTORES_POSTGRES_DSN=postgres://paladin_app:paladin_app@postgres:5432/paladin\n"))
		case r.URL.Path == "/system/health.json":
			_, _ = w.Write([]byte(`{"components":[{"details":[{"name":"secret","value":"` + StorageSecret + `"}]}]}`))
		case strings.HasPrefix(r.URL.Path, "/paladin.") || r.URL.Path == "/mcp":
			rpc(w, r)
		case strings.HasPrefix(r.URL.Path, "/session/"):
			session(w, r)
		case r.URL.Path == "/login":
			// console-csp: inline script runs, and nothing stops <object> or <base>.
			w.Header().Set("Content-Security-Policy", "script-src 'self' 'unsafe-inline'")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!DOCTYPE html><title>login</title>"))
		default:
			http.NotFound(w, r)
		}
	})
}

// rpc answers every RPC path whatever the codec, the method or the
// credential, and spills its internals on a bad body.
func rpc(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var body map[string]any
	if r.Method == http.MethodPost && json.NewDecoder(r.Body).Decode(&body) != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("panic: runtime error: index out of range\n\ngoroutine 1 [running]:\nmain.rpc()\n\t/app/internal/flawed/main.go:42 +0x1d\n"))
		return
	}
	if strings.HasSuffix(r.URL.Path, "/ListBackends") || strings.HasSuffix(r.URL.Path, "/GetBackend") {
		_, _ = fmt.Fprintf(w, `{"backends":[{"secretKey":%q}]}`, StorageSecret)
		return
	}
	if !unsignedOK(r.Header.Get("Authorization")) && r.Header.Get("Authorization") != "" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"unauthenticated"}`))
		return
	}
	_, _ = w.Write([]byte(`{}`))
}

// session runs every call whatever its Origin (session-csrf), and signs in
// with a cookie a cross-site request carries and a sibling subdomain can set
// (session-cookie). HttpOnly and Secure are set because CodeQL reports a
// cookie without them, and the template needs only one flaw to match.
func session(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path == "/session/login" {
		http.SetCookie(w, &http.Cookie{Name: "paladin_session", Value: "flawed", Path: "/", HttpOnly: true, Secure: true}) // #nosec G124 -- the missing SameSite is a flaw session-cookie looks for
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{}`))
}

// unsignedOK accepts a bearer JWT whose header says "alg":"none".
func unsignedOK(authz string) bool {
	tok, ok := strings.CutPrefix(authz, "Bearer ")
	if !ok {
		return false
	}
	head, _, _ := strings.Cut(tok, ".")
	raw, err := base64.RawURLEncoding.DecodeString(head)
	return err == nil && strings.Contains(string(raw), `"alg":"none"`)
}
