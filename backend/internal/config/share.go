package config

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// shareHardMaxTTL is the most limits.share.max_ttl may name (ADR-0053).
const shareHardMaxTTL = 90 * 24 * time.Hour

// validateShare checks the share link settings when the feature is on: a
// share host of its own, on HTTPS outside local environments, and limits that
// hold together.
func (c *Config) validateShare() error {
	if !c.Features.ShareLinks {
		return nil
	}
	u, err := url.Parse(c.Share.PublicURL)
	if c.Share.PublicURL == "" || err != nil || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		return fmt.Errorf("share.public_url %q: features.share_links needs the share host's base URL, such as https://share.example.com", c.Share.PublicURL)
	}
	plainAllowed := u.Scheme == "http" && disposableEnvs[strings.ToLower(strings.TrimSpace(c.App.Env))]
	if u.Scheme != "https" && !plainAllowed {
		return fmt.Errorf("share.public_url %q: want https", c.Share.PublicURL)
	}
	l := c.Limits.Share
	switch {
	case l.MaxTTL <= 0 || l.MaxTTL > shareHardMaxTTL:
		return fmt.Errorf("limits.share.max_ttl %s must be in (0, %s]", l.MaxTTL, shareHardMaxTTL)
	case l.RootTTL < 2*l.MaxTTL:
		return fmt.Errorf("limits.share.root_ttl %s must be at least twice max_ttl %s", l.RootTTL, l.MaxTTL)
	case l.RedirectTTL <= 0 || l.MaxRedirectTTL < l.RedirectTTL:
		return fmt.Errorf("limits.share.redirect_ttl %s must be positive and at most max_redirect_ttl %s", l.RedirectTTL, l.MaxRedirectTTL)
	case l.SessionWindow <= 0:
		return fmt.Errorf("limits.share.session_window %s must be positive", l.SessionWindow)
	}
	return nil
}
