package sharelink

import (
	"errors"
	"fmt"
	"mime"
	"net/netip"
	"path"
	"strings"
	"time"

	"github.com/oleg-tkachuk/paladin/backend/internal/publicread"
)

// State is where a link is in its life, read from its row: revoked, then
// orphaned, then exhausted, then expired, else active.
type State int

const (
	StateActive State = iota + 1
	StateExpired
	StateExhausted
	StateRevoked
	StateOrphaned
)

func (s State) String() string {
	switch s {
	case StateActive:
		return "active"
	case StateExpired:
		return "expired"
	case StateExhausted:
		return "exhausted"
	case StateRevoked:
		return "revoked"
	case StateOrphaned:
		return "orphaned"
	}
	return "unspecified"
}

// Marks are the row's timestamps a state is read from; a zero one is unset.
type Marks struct {
	ExpiresAt   time.Time
	RevokedAt   time.Time
	OrphanedAt  time.Time
	ExhaustedAt time.Time
}

// StateAt is the link's state at now.
func (m Marks) StateAt(now time.Time) State {
	switch {
	case !m.RevokedAt.IsZero():
		return StateRevoked
	case !m.OrphanedAt.IsZero():
		return StateOrphaned
	case !m.ExhaustedAt.IsZero():
		return StateExhausted
	case !now.Before(m.ExpiresAt):
		return StateExpired
	}
	return StateActive
}

// Reasons a link is revoked.
const (
	ReasonCaller           = "caller"
	ReasonParentRevoked    = "parent_revoked"
	ReasonShareRootRevoked = "share_root_revoked"
)

// Dispositions a link serves with.
const (
	DispositionAttachment = "attachment"
	DispositionInline     = "inline"
)

// ErrInvalid is a create request that breaks a rule of share links.
var ErrInvalid = errors.New("share link")

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// MaxNoteLen bounds a link's note, in characters.
const MaxNoteLen = 256

// CheckDisposition admits the disposition asked for an object of
// contentType: inline is refused for a type a browser runs.
func CheckDisposition(disposition, contentType string) error {
	switch disposition {
	case DispositionAttachment:
		return nil
	case DispositionInline:
		if publicread.IsActive(contentType) {
			return invalidf("content type %q is run or rendered by a browser and is served only as an attachment", contentType)
		}
		return nil
	}
	return invalidf("content_disposition %q: want attachment or inline", disposition)
}

// ContentDisposition is the header a redemption's presigned GET carries: the
// link's disposition with an RFC 6266 file name from the object's key. A type
// a browser runs is always an attachment, whatever the row says.
func ContentDisposition(disposition, key, contentType string) string {
	if disposition != DispositionInline || publicread.IsActive(contentType) {
		disposition = DispositionAttachment
	}
	name := path.Base(key)
	if name == "." || name == "/" || name == "" {
		return disposition
	}
	if out := mime.FormatMediaType(disposition, map[string]string{"filename": name}); out != "" {
		return out
	}
	return disposition
}

// Limits are the configured bounds of share links (limits.share).
type Limits struct {
	MaxTTL        time.Duration
	RootTTL       time.Duration
	RedirectTTL   time.Duration
	SessionWindow time.Duration
	// MinThroughput is in bytes per second.
	MinThroughput int64
	// MaxRedirectTTL bounds the redirect TTL raised for a large object.
	MaxRedirectTTL time.Duration
	MaxActive      int64
}

// Defaults are the shipped limits.
var Defaults = Limits{
	MaxTTL:         7 * 24 * time.Hour,
	RootTTL:        365 * 24 * time.Hour,
	RedirectTTL:    60 * time.Second,
	SessionWindow:  30 * time.Minute,
	MinThroughput:  1 << 20,
	MaxRedirectTTL: time.Hour,
	MaxActive:      1000,
}

// HardMaxTTL is the most limits.share.max_ttl may be set to.
const HardMaxTTL = 90 * 24 * time.Hour

// Validate refuses limits that cannot hold together.
func (l Limits) Validate() error {
	switch {
	case l.MaxTTL <= 0 || l.MaxTTL > HardMaxTTL:
		return fmt.Errorf("limits.share.max_ttl %s: want more than 0 and at most %s", l.MaxTTL, HardMaxTTL)
	case l.RootTTL < 2*l.MaxTTL:
		return fmt.Errorf("limits.share.root_ttl %s: want at least twice max_ttl (%s)", l.RootTTL, 2*l.MaxTTL)
	case l.RedirectTTL <= 0:
		return errors.New("limits.share.redirect_ttl: want more than 0")
	case l.MaxRedirectTTL < l.RedirectTTL:
		return errors.New("limits.share.max_redirect_ttl: want at least redirect_ttl")
	case l.SessionWindow <= 0:
		return errors.New("limits.share.session_window: want more than 0")
	case l.MinThroughput <= 0:
		return errors.New("limits.share.min_throughput: want more than 0")
	case l.MaxActive <= 0:
		return errors.New("limits.share.max_active: want more than 0")
	}
	return nil
}

// RedirectTTLFor is the TTL of a redirect to an object of size bytes: long
// enough for one unbroken transfer at MinThroughput, within MaxRedirectTTL.
func (l Limits) RedirectTTLFor(size int64) time.Duration {
	ttl := l.RedirectTTL
	if size > 0 && l.MinThroughput > 0 {
		ttl += time.Duration(size/l.MinThroughput) * time.Second
	}
	return min(ttl, l.MaxRedirectTTL)
}

// RootNeedsRotation reports whether a root expiring at rootExpiry is too
// close to its end to issue a link of the longest TTL under.
func (l Limits) RootNeedsRotation(rootExpiry, now time.Time) bool {
	return rootExpiry.Sub(now) < l.MaxTTL
}

// Request is a create request as the rules read it.
type Request struct {
	TTL          time.Duration
	MaxDownloads int64 // 0: unlimited
	SourceIPCIDR []string
	Disposition  string
	Note         string
}

// Check refuses a request the limits or the rules do not admit; contentType
// is the object's.
func (r Request) Check(l Limits, contentType string) error {
	if r.TTL <= 0 || r.TTL > l.MaxTTL {
		return invalidf("ttl %s: want more than 0 and at most %s", r.TTL, l.MaxTTL)
	}
	if r.TTL%time.Second != 0 {
		return invalidf("ttl %s: want whole seconds", r.TTL)
	}
	if r.MaxDownloads < 0 {
		return invalidf("max_downloads %d: want at least 1", r.MaxDownloads)
	}
	for _, c := range r.SourceIPCIDR {
		p, err := netip.ParsePrefix(c)
		if err != nil || p.Masked() != p {
			return invalidf("source_ip_cidr %q: want a CIDR range with no host bits set", c)
		}
	}
	if n := len([]rune(r.Note)); n > MaxNoteLen {
		return invalidf("note is %d characters, at most %d", n, MaxNoteLen)
	}
	if strings.ContainsRune(r.Note, 0) {
		return invalidf("note holds a NUL")
	}
	return CheckDisposition(r.Disposition, contentType)
}
