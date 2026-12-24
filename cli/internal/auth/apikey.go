package auth

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

// The shapes of a neo API key, a personal access token or a service key, at most maxKeyLen bytes, and of the OAuth
// tokens a sign-in holds instead. neo refuses any other value, so the client checks the shape first and gives a
// clearer message.
const (
	PersonalKeyPrefix  = "neo_pat_"
	ServiceKeyPrefix   = "neo_sa_"
	AccessTokenPrefix  = "neo_oat_"
	RefreshTokenPrefix = "neo_ort_"
	maxKeyLen          = 128
)

// APIKey is the Provider of an API key given as it is (NEOMCPS_API_KEY). It does not expire on a clock the client
// knows; when neo refuses it (revoked, expired, another host's key) the request fails with 401.
type APIKey struct {
	token Token
}

// NewAPIKey checks the shape of key (surrounding spaces are trimmed) and returns its Provider. source names where the
// key came from, for messages; the key itself is never part of an error. OAuth tokens are refused, as the SDK refuses
// them for its apiKey: a sign-in's tokens are kept and renewed by `neomcps login`, not passed around in a variable.
func NewAPIKey(key, source string) (*APIKey, error) {
	key = strings.TrimSpace(key)
	switch {
	case strings.HasPrefix(key, AccessTokenPrefix), strings.HasPrefix(key, RefreshTokenPrefix):
		return nil, fmt.Errorf("%s holds an OAuth token, not an API key: sign in with `neomcps login` instead, or "+
			"set it to a key that starts with %s (personal) or %s (service account)", source, PersonalKeyPrefix,
			ServiceKeyPrefix)
	case !strings.HasPrefix(key, PersonalKeyPrefix) && !strings.HasPrefix(key, ServiceKeyPrefix):
		return nil, fmt.Errorf("%s is not a neo API key: keys start with %s (personal) or %s (service account)",
			source, PersonalKeyPrefix, ServiceKeyPrefix)
	}
	if len(key) > maxKeyLen || strings.IndexFunc(key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return nil, fmt.Errorf("%s is not a neo API key: check that it was copied whole, on one line", source)
	}
	return &APIKey{token: Token{Scheme: "Bearer", Value: key, Source: source}}, nil
}

// Token returns the key as a bearer token.
func (k *APIKey) Token(context.Context) (Token, error) { return k.token, nil }
