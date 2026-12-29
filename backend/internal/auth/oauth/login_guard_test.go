package oauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/oleg-tkachuk/paladin/backend/internal/clientip"
	"github.com/oleg-tkachuk/paladin/backend/internal/config"
)

const (
	ownerAddress    = "198.51.100.7"
	strangerAddress = "203.0.113.9"
	samplePassword  = "hunter2hunter2" // sampleUser's
	wrongPassword   = "not-it"
)

// from posts body to path as a client at address would.
func from(h *Handler, address, path, body, contentType string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req = req.WithContext(clientip.WithAddr(req.Context(), netip.MustParseAddr(address)))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func signIn(h *Handler, address, subject, password string) *httptest.ResponseRecorder {
	form := authorizeForm(subject, password)
	return from(h, address, AuthorizePath, form.Encode(), "application/x-www-form-urlencoded")
}

func authorizeForm(subject, password string) url.Values {
	c := publicClient()
	return url.Values{
		"client_id": {c.ClientID}, "redirect_uri": {c.RedirectURIs[0]}, "scope": {strings.Join(c.AllowedScopes, " ")},
		"code_challenge": {ComputeS256Challenge(strings.Repeat("a", 50))}, "code_challenge_method": {PKCEMethodS256},
		"action": {"allow"}, "username": {subject}, "password": {password},
	}
}

func loginHandler(t *testing.T, audit AuditWriter) *Handler {
	t.Helper()
	store := newMemStore()
	store.clients[publicClient().ClientID] = publicClient()
	return testHandler(t, store, &memRefresh{}, sampleUser()).WithAudit(audit)
}

// The consent form checks a password, so it stops checking them where the
// console's login does: the right one is refused too, until the window ends.
func TestAuthorizeStopsCheckingPasswordsAtTheLimit(t *testing.T) {
	const perSubject = 2
	h := loginHandler(t, &memAudit{}).WithLoginLimits(perSubject, 100)
	subject := sampleUser().Subject
	for range perSubject {
		if rec := signIn(h, ownerAddress, subject, wrongPassword); !strings.Contains(rec.Body.String(), loginRefusalCredentials.message) {
			t.Fatalf("wrong password answered %d %s", rec.Code, rec.Body)
		}
	}
	if rec := signIn(h, ownerAddress, subject, samplePassword); !strings.Contains(rec.Body.String(), loginRefusalThrottled.message) {
		t.Fatalf("past the limit answered %d %s", rec.Code, rec.Body)
	}
	if rec := signIn(h, strangerAddress, subject, samplePassword); rec.Code != http.StatusFound {
		t.Fatalf("another address answered %d, want its own allowance", rec.Code)
	}
}

func TestAuthorizeLimitsAnAddressWhateverSubjectItTries(t *testing.T) {
	h := loginHandler(t, &memAudit{}).WithLoginLimits(100, 1)
	signIn(h, ownerAddress, "somebody", wrongPassword)
	if rec := signIn(h, ownerAddress, sampleUser().Subject, samplePassword); !strings.Contains(rec.Body.String(), loginRefusalThrottled.message) {
		t.Fatalf("a second subject from the address answered %d %s", rec.Code, rec.Body)
	}
}

func TestAuthorizeRefusesWhatTheLoginLimitCannotDecide(t *testing.T) {
	h := loginHandler(t, &memAudit{})
	h.rate = failingRate{}
	if rec := signIn(h, ownerAddress, sampleUser().Subject, samplePassword); rec.Code == http.StatusFound {
		t.Fatal("a sign-in was let through uncounted")
	}
}

// A refused sign-in leaves a row naming who was tried and from where, and
// never the password. The subject is the caller's to choose, and must not be
// able to make the row unwritable.
func TestAuthorizeRecordsAFailedLogin(t *testing.T) {
	for subject, want := range map[string]string{
		sampleUser().Subject:       sampleUser().Subject,
		"nobody\x00":               "nobody\uFFFD",
		strings.Repeat("x", 1<<12): strings.Repeat("x", maxLoginSubject),
	} {
		audit := &memAudit{}
		signIn(loginHandler(t, audit), ownerAddress, subject, wrongPassword)
		if len(audit.entries) != 1 {
			t.Fatalf("%d rows for a failed login, want 1", len(audit.entries))
		}
		e := audit.entries[0]
		if e.Action != actionLoginFailed || e.SourceIP != ownerAddress {
			t.Errorf("row = %s from %s", e.Action, e.SourceIP)
		}
		var detail loginDetail
		if err := json.Unmarshal(e.RequestJSON, &detail); err != nil || detail.Subject != want {
			t.Errorf("recorded subject %q (%v), want %q", detail.Subject, err, want)
		}
		if strings.Contains(string(e.RequestJSON), wrongPassword) {
			t.Error("the password is in the row")
		}
	}
}

// A stranger who names a client uses up its own ceiling, not the client's.
func TestTokenLimitIsTheAddresses(t *testing.T) {
	store := newMemStore()
	store.clients[publicClient().ClientID] = publicClient()
	h := testHandlerCfg(t, store, &memRefresh{}, sampleUser(), config.OAuthAS{Enabled: true, TokenRateLimitPerMinute: 1})
	token := func(address string) int {
		return from(h, address, TokenPath, badCodeForm().Encode(), "application/x-www-form-urlencoded").Code
	}
	token(strangerAddress)
	if got := token(strangerAddress); got != http.StatusTooManyRequests {
		t.Fatalf("the stranger's second call answered %d, want 429", got)
	}
	if got := token(ownerAddress); got == http.StatusTooManyRequests {
		t.Fatal("the stranger used up the client's ceiling")
	}
}

func TestRegisterIsLimitedPerAddress(t *testing.T) {
	store := newMemStore()
	h := testHandlerCfg(t, store, &memRefresh{}, sampleUser(), config.OAuthAS{
		Enabled: true, DynamicRegistration: true, RegisterRateLimitPerMinute: 1, AllowedRedirectSchemes: []string{"https"},
	})
	register := func(address string) int {
		return from(h, address, RegisterPath, `{"redirect_uris":["https://app.example/cb"]}`, "application/json").Code
	}
	if got := register(strangerAddress); got != http.StatusCreated {
		t.Fatalf("first registration answered %d", got)
	}
	if got := register(strangerAddress); got != http.StatusTooManyRequests {
		t.Fatalf("second registration answered %d, want 429", got)
	}
	if len(store.clients) != 1 {
		t.Errorf("%d clients stored, want 1", len(store.clients))
	}
	if got := register(ownerAddress); got != http.StatusCreated {
		t.Fatalf("another address answered %d", got)
	}
}
