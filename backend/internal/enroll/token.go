// Package enroll mints agent tokens and runs the operator's `smaug host` verbs.
package enroll

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"regexp"
)

// Prefix marks an agent token, so a leaked one is recognisable.
const Prefix = "agt_"

// tokenBytes is the token's entropy.
const tokenBytes = 32

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,62}$`)

// Mint makes a new token: prefix + base64url (no padding) of 32 random bytes, and its hash.
func Mint(prefix string) (plain string, hash []byte, err error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	plain = prefix + base64.RawURLEncoding.EncodeToString(b)
	return plain, Hash(plain), nil
}

// Hash is the SHA-256 of a token as the store keeps it.
func Hash(plain string) []byte {
	sum := sha256.Sum256([]byte(plain))
	return sum[:]
}

// ValidName reports whether name can be a host name: ^[a-z0-9][a-z0-9.-]{0,62}$
func ValidName(name string) bool {
	return nameRE.MatchString(name)
}
