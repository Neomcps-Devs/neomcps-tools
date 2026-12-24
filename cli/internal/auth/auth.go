// Package auth supplies the credential neomcps sends to neo's API, and signs in to get one.
//
// The API client asks a Provider for a Token before every request and never knows where the token came from: an
// APIKey (NEOMCPS_API_KEY), or a Session, the sign-in `neomcps login` saved, whose Token refreshes the access token
// before it expires and which implements Refresher, so the client renews a token the server refused and retries
// once. The Resolver picks the credential of an invocation in the order spec/credentials.md fixes.
//
// Signing in uses only neo's public endpoints: the protected resource and authorization server metadata (Discover),
// /oauth/authorize with PKCE and a loopback redirect, /oauth/device, /oauth/token and /oauth/revoke (OAuthClient).
package auth

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Environment variables of the credential and its host.
const (
	EnvAPIKey = "NEOMCPS_API_KEY"
	EnvHost   = "NEOMCPS_HOST"
)

// Token is one credential for one request. Its String and GoString never show Value, so a token that reaches a log
// line or an error message by accident stays secret.
type Token struct {
	// Scheme is the Authorization scheme, "Bearer".
	Scheme string
	// Value is the secret itself.
	Value string
	// Expiry is when the token stops working; zero when it does not expire on a clock the client knows (API keys).
	Expiry time.Time
	// Source names where the token came from, for messages: "NEOMCPS_API_KEY", "profile acme".
	Source string
}

// Authorization is the Authorization header value for t.
func (t Token) Authorization() string { return t.Scheme + " " + t.Value }

// Expired reports whether t has an expiry and it is past at now.
func (t Token) Expired(now time.Time) bool { return !t.Expiry.IsZero() && !now.Before(t.Expiry) }

// String describes t without its secret.
func (t Token) String() string {
	return fmt.Sprintf("%s token from %s (redacted)", t.Scheme, t.Source)
}

// GoString keeps %#v from printing the secret.
func (t Token) GoString() string { return "auth.Token{" + t.String() + "}" }

// Provider supplies the token for the next request. Implementations that can renew a token (Session) do it inside
// Token, before the token expires, so callers never handle refresh themselves. Token must be safe for concurrent use.
type Provider interface {
	Token(ctx context.Context) (Token, error)
}

// Refresher is implemented by providers that can replace a token the server refused (a refresh-token grant). After
// a 401 the client calls Refresh once with the rejected token and retries the request with the new one. API keys
// cannot be renewed and do not implement it.
type Refresher interface {
	Provider
	Refresh(ctx context.Context, rejected Token) (Token, error)
}

// Static is the Provider of one token that is never renewed: the access token login has just received, before it is
// saved.
type Static Token

// Token returns the token.
func (s Static) Token(context.Context) (Token, error) { return Token(s), nil }

// ErrNoCredentials is matched (errors.Is) by the errors that mean no usable credential was found: none is set, or
// the sign-in ended.
var ErrNoCredentials = errors.New("no credentials")

// NoCredentialsError says that no credentials were found for Host, and how to provide them.
type NoCredentialsError struct {
	Host string
	// Detail says why the credentials that exist do not apply (another host, an unknown profile); empty when none
	// exist.
	Detail string
}

func (e *NoCredentialsError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("no credentials for %s: %s", e.Host, e.Detail)
	}
	return fmt.Sprintf("no credentials for %s: run `neomcps login`, or set %s to a neo API key", e.Host, EnvAPIKey)
}

// Is makes errors.Is(err, ErrNoCredentials) true.
func (e *NoCredentialsError) Is(target error) bool { return target == ErrNoCredentials }

// SignInEndedError says that a profile's sign-in no longer works: neo ended the grant (disconnected, expired or
// revoked) or its tokens are gone from this machine. The profile is kept; signing in again replaces it.
type SignInEndedError struct {
	Profile string
	// Login is the command that signs in again.
	Login string
}

func (e *SignInEndedError) Error() string {
	return fmt.Sprintf("the sign-in %s has ended (disconnected, expired or revoked): run `%s`", e.Profile, e.Login)
}

// Is makes errors.Is(err, ErrNoCredentials) true.
func (e *SignInEndedError) Is(target error) bool { return target == ErrNoCredentials }
