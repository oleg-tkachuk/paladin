package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/paladin/backend/internal/config"
)

type markRedeemer struct{}

func (markRedeemer) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusTeapot)
}

// The share host answers links and nothing else, whatever port the request
// names: ServeMux matches a pattern's host against the request's without it.
func TestShareHostServesOnlyLinks(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	(&shareLinks{host: "share.example", redeemer: markRedeemer{}}).mount(mux)

	for _, tc := range []struct {
		host, path string
		want       int
	}{
		{"share.example", "/s/abc", http.StatusTeapot},
		{"share.example:8443", "/s/abc", http.StatusTeapot},
		{"share.example", "/paladin.data.v1.ObjectService/GetObject", http.StatusNotFound},
		{"share.example", "/s/", http.StatusNotFound},
		{"api.example", "/s/abc", http.StatusOK},
	} {
		r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+tc.host+tc.path, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s%s: %d, want %d", tc.host, tc.path, w.Code, tc.want)
		}
	}
}

func TestSharePriceFallsBackToTheRequestCharge(t *testing.T) {
	perRequest := limes.MustParseAmount("0.2")
	if got := sharePrice(config.ShareLimits{}, perRequest); got != perRequest {
		t.Errorf("unset: %s, want the per-request %s", got, perRequest)
	}
	free := limes.Nanos(0)
	if got := sharePrice(config.ShareLimits{ChargePerDownload: &free}, perRequest); got != 0 {
		t.Errorf("set to 0: %s, want 0", got)
	}
}
