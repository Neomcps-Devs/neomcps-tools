package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
)

// PKCE (RFC 7636) with S256, the only method neo accepts.
const pkceMethod = "S256"

// randomToken is 32 random bytes, base64url without padding: 43 characters of the unreserved set. It is the PKCE
// verifier (RFC 7636 section 4.1 recommends exactly this) and the state of an authorization request.
func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails: crypto/rand crashes the program rather than return an error
	return base64.RawURLEncoding.EncodeToString(b)
}

// pkceChallenge is BASE64URL(SHA-256(ASCII(verifier))) without padding.
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
