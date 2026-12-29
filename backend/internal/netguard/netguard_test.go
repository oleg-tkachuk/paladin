package netguard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func mustNew(t *testing.T, networks ...string) *Guard {
	t.Helper()
	g, err := New(networks)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestAllows(t *testing.T) {
	g := mustNew(t, "10.96.0.0/12", "fd00:1::/32")
	for addr, want := range map[string]bool{
		"8.8.8.8":              true,
		"2606:4700::1111":      true,
		"10.96.3.4":            true,
		"::ffff:10.96.3.4":     true,
		"fd00:1::5":            true,
		"10.0.0.1":             false,
		"172.16.0.1":           false,
		"192.168.1.1":          false,
		"127.0.0.1":            false,
		"::1":                  false,
		"::ffff:127.0.0.1":     false,
		"169.254.169.254":      false,
		"fe80::1":              false,
		"fe80::1%eth0":         false,
		"fd00:2::5":            false,
		"0.0.0.0":              false,
		"::":                   false,
		"100.64.0.1":           false,
		"224.0.0.1":            false,
		"255.255.255.255":      false,
		"64:ff9b::a9fe:a9fe":   false,
		"2002:a9fe:a9fe::1":    false,
		"::a9fe:a9fe":          false,
		"2001:0:a9fe:a9fe::1":  false,
		"64:ff9b:1::a9fe:a9fe": false,
	} {
		if got := g.Allows(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Allows(%s) = %v, want %v", addr, got, want)
		}
	}
}

func TestNewRefusesABadNetwork(t *testing.T) {
	if _, err := New([]string{"10.0.0.1"}); err == nil {
		t.Fatal("an address with no prefix length was accepted")
	}
}

func TestHTTPClient(t *testing.T) {
	reached := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer srv.Close()
	byName := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)

	get := func(g *Guard, url string) error {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := g.HTTPClient(time.Second).Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}

	for _, url := range []string{srv.URL, byName} {
		err := get(mustNew(t), url)
		if !errors.Is(err, ErrRefused) || reached {
			t.Fatalf("GET %s = %v (reached %v), want refused", url, err, reached)
		}
	}
	if strings.Contains(get(mustNew(t), byName).Error(), "127.0.0.1") {
		t.Error("the refusal tells what the name resolved to")
	}
	if err := get(mustNew(t, "127.0.0.0/8"), srv.URL); err != nil || !reached {
		t.Fatalf("allowed network: %v (reached %v)", err, reached)
	}
	if err := get(nil, srv.URL); err != nil {
		t.Fatalf("no guard: %v", err)
	}
}
