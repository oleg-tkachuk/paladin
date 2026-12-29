package auth

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"

	"golang.org/x/crypto/bcrypt"
)

// PasswordHashCost is the bcrypt cost a stored password is hashed with.
const PasswordHashCost = bcrypt.DefaultCost

// errEmptyPassword refuses to hash an empty password.
var errEmptyPassword = errors.New("auth: empty password")

// HashPassword returns a bcrypt hash at PasswordHashCost. Empty input is
// rejected — there is no legitimate reason to store an empty-password hash.
func HashPassword(plaintext string) ([]byte, error) {
	return HashPasswordCost(plaintext, PasswordHashCost)
}

// HashPasswordCost is HashPassword at the bcrypt cost given. Production
// hashes at PasswordHashCost; a lower cost is for a caller that hashes many
// passwords it never stores, such as a fuzz search.
func HashPasswordCost(plaintext string, cost int) ([]byte, error) {
	if plaintext == "" {
		return nil, errEmptyPassword
	}
	return bcrypt.GenerateFromPassword([]byte(plaintext), cost)
}

// errNoPassword refuses a password for an account that has none.
var errNoPassword = errors.New("auth: no password to match")

// absentHash stands in for the hash an account does not have.
var absentHash = sync.OnceValues(func() ([]byte, error) { return HashPassword(rand.Text()) })

// CheckPassword returns nil iff `plaintext` matches `hash`. Errors are
// intentionally opaque (no leaking whether the user existed vs. the password
// was wrong). An empty hash matches nothing and takes as long to refuse, so a
// caller with no user, or one without a password, checks against nil and its
// answer's timing says neither.
func CheckPassword(hash []byte, plaintext string) error {
	if len(hash) == 0 {
		absent, err := absentHash()
		if err != nil {
			return err
		}
		_ = bcrypt.CompareHashAndPassword(absent, []byte(plaintext))
		return errNoPassword
	}
	return bcrypt.CompareHashAndPassword(hash, []byte(plaintext))
}

// GenerateApiKeySecret returns a fresh API-key secret of the form
// "paladin_pat_<base64>". The first 8 chars after the prefix are the
// `display_prefix` stored alongside the hash for lookup.
func GenerateApiKeySecret() (secret, displayPrefix string, err error) {
	const prefix = "paladin_pat_"
	var buf [24]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", "", err
	}
	enc := base64.RawURLEncoding.EncodeToString(buf[:])
	if len(enc) < 8 {
		return "", "", errors.New("auth: encoded key too short")
	}
	return prefix + enc, enc[:8], nil
}

// HashApiKeySecret hashes an API-key secret with bcrypt. Same primitive as
// passwords; we keep them in separate helpers so future migration to argon2id
// can swap one without the other.
func HashApiKeySecret(secret string) ([]byte, error) {
	if secret == "" {
		return nil, errors.New("auth: empty api key secret")
	}
	return bcrypt.GenerateFromPassword([]byte(secret), bcrypt.DefaultCost)
}

// CheckApiKeySecret returns nil iff the presented secret matches the hash.
func CheckApiKeySecret(hash []byte, secret string) error {
	return bcrypt.CompareHashAndPassword(hash, []byte(secret))
}
