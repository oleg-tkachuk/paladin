package sharelink

import (
	"strings"
	"testing"
	"time"
	"uuid"
)

func TestTokenRoundTrip(t *testing.T) {
	secret, hash, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewV7()
	p, ok := ParseToken(Token(id, secret))
	if !ok {
		t.Fatal("a token NewSecret made does not parse")
	}
	if p.ID != id || p.Hash != hash {
		t.Fatalf("parsed %v, want id %v and the secret's hash", p, id)
	}
	if !p.Matches(hash[:]) {
		t.Fatal("the secret does not match its own hash")
	}
	other, _, _ := NewSecret()
	q, _ := ParseToken(Token(id, other))
	if q.Matches(hash[:]) {
		t.Fatal("another secret matches")
	}
}

func TestParseTokenIsStrict(t *testing.T) {
	secret, _, _ := NewSecret()
	id := uuid.NewV7()
	good := Token(id, secret)
	for name, s := range map[string]string{
		"empty":            "",
		"no dot":           strings.Replace(good, ".", "-", 1),
		"upper-case id":    strings.ToUpper(id.String()) + "." + secret,
		"short secret":     id.String() + "." + secret[:len(secret)-1],
		"long secret":      good + "A",
		"padding":          id.String() + "." + secret[:len(secret)-1] + "=",
		"std alphabet":     id.String() + "." + strings.Repeat("+", SecretLen),
		"non-canonical id": strings.ReplaceAll(id.String(), "-", "") + "xxxx." + secret,
	} {
		if _, ok := ParseToken(s); ok {
			t.Errorf("%s: %q parsed", name, s)
		}
	}
}

func TestMatchesNoRow(t *testing.T) {
	var p Presented
	if p.Matches(nil) {
		t.Fatal("a missing row matches the zero hash")
	}
}

func TestStateOrder(t *testing.T) {
	now := time.Now()
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	for _, c := range []struct {
		m    Marks
		want State
	}{
		{Marks{ExpiresAt: future}, StateActive},
		{Marks{ExpiresAt: past}, StateExpired},
		{Marks{ExpiresAt: past, ExhaustedAt: past}, StateExhausted},
		{Marks{ExpiresAt: past, ExhaustedAt: past, OrphanedAt: past}, StateOrphaned},
		{Marks{ExpiresAt: past, ExhaustedAt: past, OrphanedAt: past, RevokedAt: past}, StateRevoked},
	} {
		if got := c.m.StateAt(now); got != c.want {
			t.Errorf("%+v: %s, want %s", c.m, got, c.want)
		}
	}
}

func TestDisposition(t *testing.T) {
	if err := CheckDisposition(DispositionInline, "text/html"); err == nil {
		t.Error("inline text/html admitted")
	}
	if err := CheckDisposition(DispositionInline, "image/svg+xml; charset=utf-8"); err == nil {
		t.Error("inline svg admitted")
	}
	if err := CheckDisposition(DispositionInline, "application/pdf"); err != nil {
		t.Errorf("inline pdf refused: %v", err)
	}
	if err := CheckDisposition("bogus", "application/pdf"); err == nil {
		t.Error("an unknown disposition admitted")
	}
	if got := ContentDisposition(DispositionInline, "reports/q3.html", "text/html"); !strings.HasPrefix(got, "attachment") {
		t.Errorf("html served %q", got)
	}
	if got, want := ContentDisposition(DispositionAttachment, "reports/q3 final.pdf", "application/pdf"),
		`attachment; filename="q3 final.pdf"`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := ContentDisposition(DispositionAttachment, "звіт.pdf", "application/pdf"); !strings.Contains(got, "filename*=utf-8''") {
		t.Errorf("non-ASCII name not RFC 5987 encoded: %q", got)
	}
}

func TestRequestCheck(t *testing.T) {
	l := Defaults
	ok := Request{TTL: time.Hour, Disposition: DispositionAttachment}
	if err := ok.Check(l, "application/pdf"); err != nil {
		t.Fatalf("a plain request refused: %v", err)
	}
	for name, r := range map[string]Request{
		"too long":     {TTL: l.MaxTTL + time.Second, Disposition: DispositionAttachment},
		"no ttl":       {Disposition: DispositionAttachment},
		"subsecond":    {TTL: time.Hour + time.Millisecond, Disposition: DispositionAttachment},
		"host bits":    {TTL: time.Hour, SourceIPCIDR: []string{"10.0.0.1/8"}, Disposition: DispositionAttachment},
		"bad cidr":     {TTL: time.Hour, SourceIPCIDR: []string{"nope"}, Disposition: DispositionAttachment},
		"long note":    {TTL: time.Hour, Note: strings.Repeat("я", MaxNoteLen+1), Disposition: DispositionAttachment},
		"negative max": {TTL: time.Hour, MaxDownloads: -1, Disposition: DispositionAttachment},
	} {
		if err := r.Check(l, "application/pdf"); err == nil {
			t.Errorf("%s: admitted", name)
		}
	}
}

func TestLimits(t *testing.T) {
	if err := Defaults.Validate(); err != nil {
		t.Fatalf("defaults: %v", err)
	}
	l := Defaults
	l.RootTTL = l.MaxTTL
	if l.Validate() == nil {
		t.Error("a root no longer than one link admitted")
	}
	if got := Defaults.RedirectTTLFor(0); got != Defaults.RedirectTTL {
		t.Errorf("empty object: %s", got)
	}
	if got := Defaults.RedirectTTLFor(8 << 30); got != Defaults.MaxRedirectTTL {
		t.Errorf("8 GiB at 1 MiB/s: %s, want the cap", got)
	}
	if got, want := Defaults.RedirectTTLFor(100<<20), Defaults.RedirectTTL+100*time.Second; got != want {
		t.Errorf("100 MiB: %s, want %s", got, want)
	}
	now := time.Now()
	if !Defaults.RootNeedsRotation(now.Add(Defaults.MaxTTL-time.Second), now) {
		t.Error("a root shorter than max_ttl not rotated")
	}
	if Defaults.RootNeedsRotation(now.Add(2*Defaults.MaxTTL), now) {
		t.Error("a fresh root rotated")
	}
}
