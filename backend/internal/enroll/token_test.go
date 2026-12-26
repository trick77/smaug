package enroll

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"regexp"
	"strings"
	"testing"
)

var tokenRE = regexp.MustCompile(`^agt_[A-Za-z0-9_-]{43}$`)

func TestMint(t *testing.T) {
	plain, hash, err := Mint(Prefix)
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	if !tokenRE.MatchString(plain) {
		t.Errorf("token %q does not match %s", plain, tokenRE)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(plain, Prefix))
	if err != nil || len(raw) != 32 {
		t.Errorf("token body decodes to %d bytes, err %v", len(raw), err)
	}
	sum := sha256.Sum256([]byte(plain))
	if !bytes.Equal(hash, sum[:]) || !bytes.Equal(Hash(plain), sum[:]) {
		t.Errorf("hash %x, want %x", hash, sum)
	}
	other, _, err := Mint(Prefix)
	if err != nil || other == plain {
		t.Errorf("second Mint = %q, err %v: want a different token", other, err)
	}
}

func TestValidName(t *testing.T) {
	for _, n := range []string{"web-1.example.org", strings.Repeat("a", 63)} {
		if !ValidName(n) {
			t.Errorf("ValidName(%q) = false", n)
		}
	}
	for _, n := range []string{"", "Web1", "-web", "web_1", strings.Repeat("a", 64), "web\n"} {
		if ValidName(n) {
			t.Errorf("ValidName(%q) = true", n)
		}
	}
}
