// Package sharelink holds the rules of share links (ADR-0053): the secret in
// the URL, the state a link is in, the capability behind it and the headers a
// redemption answers with. A link is redeemed by anyone holding its URL, so
// every rule here exists because the URL alone is the credential.
package sharelink

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"
	"uuid"
)

// SecretBytes is the randomness in a link's secret: 256 bits.
const SecretBytes = 32

// secretEncoding spells a secret in base64url without padding: 43
// characters, safe in a URL path.
var secretEncoding = base64.RawURLEncoding

// SecretLen is the length of an encoded secret.
var SecretLen = secretEncoding.EncodedLen(SecretBytes)

// uuidLen is the length of a UUID in its canonical form.
const uuidLen = 36

// TokenLen is the length of the path segment `<id>.<secret>`.
var TokenLen = uuidLen + 1 + SecretLen

// PathPrefix is where the share host serves links.
const PathPrefix = "/s/"

// Hash is the SHA-256 of a secret, the only form of it Paladin stores.
type Hash [sha256.Size]byte

// NewSecret returns a fresh secret, encoded, and its hash.
func NewSecret() (string, Hash, error) {
	b := make([]byte, SecretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", Hash{}, fmt.Errorf("share link secret: %w", err)
	}
	return secretEncoding.EncodeToString(b), sha256.Sum256(b), nil
}

// Token is the path segment of a link's URL.
func Token(id uuid.UUID, secret string) string { return id.String() + "." + secret }

// URL is a link's URL under the share host's base URL.
func URL(base string, id uuid.UUID, secret string) string {
	return strings.TrimRight(base, "/") + PathPrefix + Token(id, secret)
}

// Presented is a token as a redemption parsed it: the link id and the
// secret's hash.
type Presented struct {
	ID   uuid.UUID
	Hash Hash
}

// ParseToken parses `<id>.<secret>` strictly — fixed lengths, the canonical
// lowercase UUID, the base64url alphabet — before anything reads the
// database. ok is false for anything else.
func ParseToken(s string) (Presented, bool) {
	if len(s) != TokenLen || s[uuidLen] != '.' {
		return Presented{}, false
	}
	idPart, secretPart := s[:uuidLen], s[uuidLen+1:]
	id, err := uuid.Parse(idPart)
	if err != nil || id.String() != idPart {
		return Presented{}, false
	}
	b, err := secretEncoding.Strict().DecodeString(secretPart)
	if err != nil || len(b) != SecretBytes {
		return Presented{}, false
	}
	return Presented{ID: id, Hash: sha256.Sum256(b)}, true
}

// zeroHash is compared against when no link was found, so a miss takes as
// long as a wrong secret.
var zeroHash Hash

// Matches reports whether the presented secret is the one stored, in constant
// time. stored is nil when no link was found: the comparison still runs.
func (p Presented) Matches(stored []byte) bool {
	want := zeroHash[:]
	found := len(stored) == len(zeroHash)
	if found {
		want = stored
	}
	return subtle.ConstantTimeCompare(p.Hash[:], want) == 1 && found
}

// NewSessionToken returns a fresh download-session token, encoded, and its
// hash.
func NewSessionToken() (string, Hash, error) { return NewSecret() }

// ParseSessionToken is the hash of a download-session cookie's value; ok is
// false for a value that is not one.
func ParseSessionToken(s string) (Hash, bool) {
	if len(s) != SecretLen {
		return Hash{}, false
	}
	b, err := secretEncoding.Strict().DecodeString(s)
	if err != nil || len(b) != SecretBytes {
		return Hash{}, false
	}
	return sha256.Sum256(b), true
}
