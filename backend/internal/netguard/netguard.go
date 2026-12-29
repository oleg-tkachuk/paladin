// Package netguard keeps a dial to an address a tenant chose off the
// platform's own networks.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// ErrRefused is a dial to an address that is neither public nor allowed. It
// names no address: a tenant reads the error, and the address a name resolved
// to inside the platform is not theirs to learn.
var ErrRefused = errors.New("the destination is on a network deliveries may not reach (dispatcher.sinks.allowed_networks)")

// internal are the networks netip's own predicates do not cover: shared
// (CGNAT), protocol, benchmarking and reserved ranges, and the IPv6 ranges
// that carry an IPv4 address in them.
var internal = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("fec0::/10"),
}

// Guard dials public addresses and the networks an operator allowed. The
// address is checked as the socket connects, after name resolution, so a
// name that resolves inward, and a redirect, are refused too. A nil Guard
// dials anything.
type Guard struct {
	allowed []netip.Prefix
}

// New builds a Guard that also allows networks, in CIDR form.
func New(networks []string) (*Guard, error) {
	g := &Guard{allowed: make([]netip.Prefix, 0, len(networks))}
	for _, n := range networks {
		p, err := netip.ParsePrefix(n)
		if err != nil {
			return nil, fmt.Errorf("network %q: %w", n, err)
		}
		g.allowed = append(g.allowed, p.Masked())
	}
	return g, nil
}

// Allows reports whether addr may be dialed.
func (g *Guard) Allows(addr netip.Addr) bool {
	if g == nil {
		return true
	}
	addr = addr.Unmap().WithZone("")
	for _, p := range g.allowed {
		if p.Contains(addr) {
			return true
		}
	}
	if !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	for _, p := range internal {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

// control runs on each resolved address before its socket connects.
func (g *Guard) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !g.Allows(ap.Addr()) {
		return ErrRefused
	}
	return nil
}

// Dialer is a dial function under the guard.
type Dialer func(ctx context.Context, network, address string) (net.Conn, error)

// Dialer returns the guard's dial function, each dial bounded by timeout.
func (g *Guard) Dialer(timeout time.Duration) Dialer {
	d := &net.Dialer{Timeout: timeout}
	if g != nil {
		d.Control = g.control
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := d.DialContext(ctx, network, address)
		if errors.Is(err, ErrRefused) {
			return nil, ErrRefused
		}
		return conn, err
	}
}

// HTTPClient returns a client whose connections go through the guard, each
// request bounded by timeout. An egress proxy taken from the environment is
// dialed like any destination: allow its network, and it decides the rest.
func (g *Guard) HTTPClient(timeout time.Duration) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = g.Dialer(timeout)
	return &http.Client{Timeout: timeout, Transport: t}
}
