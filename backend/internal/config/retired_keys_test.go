package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// security.log_sensitive was declared, defaulted and shipped in every config,
// and read by nothing: no secret was ever logged on its account. It is still
// accepted, so an existing config keeps loading, but setting it to true is a
// promise the binary does not keep, and the load says so.
func TestLoad_WarnsOnRetiredLogSensitive(t *testing.T) {
	for name, tc := range map[string]struct {
		extra string
		warn  bool
	}{
		"set true":  {"security:\n  log_sensitive: true\n", true},
		"set false": {"security:\n  log_sensitive: false\n", false},
		"absent":    {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "c.yaml")
			body := `
app:
  name: paladin
  env: local
datastores:
  postgres:
    dsn: "postgres://localhost/test"
auth:
  session_key_path: /keys/session.pem
storage:
  backends:
    primary: { auth: { mode: default_chain } }
` + tc.extra
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			core, logs := observer.New(zap.WarnLevel)
			if _, err := Load([]string{path}, RoleAPI, zap.New(core)); err != nil {
				t.Fatalf("Load: %v", err)
			}
			got := logs.FilterMessage(retiredLogSensitiveWarning).Len() > 0
			if got != tc.warn {
				t.Errorf("warned = %v, want %v", got, tc.warn)
			}
		})
	}
}

// cors_allowed_origins was declared on every listener, set to "*" in the dev
// overlays, and read by nothing: no CORS header was ever sent on its account.
// It is still accepted, and the load names each listener that sets it.
func TestLoad_WarnsOnRetiredCORSAllowedOrigins(t *testing.T) {
	for name, tc := range map[string]struct {
		extra string
		want  []string
	}{
		"set on two listeners": {
			"api:\n  server:\n    data:\n      cors_allowed_origins: [\"*\"]\n" +
				"session:\n  server:\n    cors_allowed_origins: [\"https://console.example\"]\n",
			[]string{"api.server.data", "session.server"},
		},
		"set empty": {"admin:\n  server:\n    cors_allowed_origins: []\n", nil},
		"absent":    {"", nil},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "c.yaml")
			body := `
app:
  name: paladin
  env: local
datastores:
  postgres:
    dsn: "postgres://localhost/test"
auth:
  session_key_path: /keys/session.pem
storage:
  backends:
    primary: { auth: { mode: default_chain } }
` + tc.extra
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			core, logs := observer.New(zap.WarnLevel)
			if _, err := Load([]string{path}, RoleAPI, zap.New(core)); err != nil {
				t.Fatalf("Load: %v", err)
			}
			var got []string
			for _, e := range logs.FilterMessage(retiredCORSAllowedOriginsWarning).All() {
				got = append(got, e.ContextMap()["listener"].(string))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("warned for %v, want %v", got, tc.want)
			}
		})
	}
}
