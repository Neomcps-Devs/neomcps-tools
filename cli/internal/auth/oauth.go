package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/store"
)

// Where neo describes itself: the protected resource metadata of the REST API (RFC 9728, at the resource's origin),
// the authorization server metadata (RFC 8414, at the issuer's origin), and the CLI's client id, a Client ID
// Metadata Document neo serves under its issuer.
const (
	resourceMetadataPath = "/.well-known/oauth-protected-resource"
	serverMetadataPath   = "/.well-known/oauth-authorization-server"
	clientDocumentPath   = "/oauth/clients/cli.json"
)

// maxOAuthResponse bounds a metadata document or an answer of the OAuth endpoints.
const maxOAuthResponse = 1 << 20

// Grant types of the token endpoint.
const (
	grantAuthorizationCode = "authorization_code"
	grantRefreshToken      = "refresh_token"
	grantDeviceCode        = "urn:ietf:params:oauth:grant-type:device_code"
)

// OAuthClient talks to neo's authorization server: discovery, the authorization code and device grants, refresh and
// revocation. It sends form posts and reads JSON, follows no redirect and keeps no cookie. It is safe for concurrent
// use.
type OAuthClient struct {
	http      *http.Client
	userAgent string
	now       func() time.Time
}

// NewOAuthClient returns a client whose requests go through transport (nil: the default) and each take at most
// timeout.
func NewOAuthClient(transport http.RoundTripper, userAgent string, timeout time.Duration) *OAuthClient {
	return &OAuthClient{http: NewHTTPClient(transport, timeout), userAgent: userAgent, now: time.Now}
}

// Metadata is what discovery found: the REST API's resource identifier and the authorization server neo names for
// it, with the endpoints the CLI uses.
type Metadata struct {
	// Resource is the REST API's identifier (its origin), sent as RFC 8707's resource.
	Resource string
	// Issuer is the authorization server, checked against iss on every authorization response (RFC 9207).
	Issuer string
	// ClientID is the CLI's client id: {Issuer}/oauth/clients/cli.json.
	ClientID                    string
	AuthorizationEndpoint       string
	TokenEndpoint               string
	DeviceAuthorizationEndpoint string
	RevocationEndpoint          string
	// ScopesSupported are the permission ids a grant may carry.
	ScopesSupported []string
}

// Discover reads the REST API's protected resource metadata at host, then the metadata of the authorization server
// it names. host is an origin (ParseHost). neo is its own authorization server: the issuer must be host itself, it
// must send iss on its redirects (RFC 9207), and every endpoint must be on host, so tokens only ever go to the
// origin --host names.
func (c *OAuthClient) Discover(ctx context.Context, host *url.URL) (*Metadata, error) {
	resource := host.String()
	var prm struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
	}
	if err := c.getJSON(ctx, resource+resourceMetadataPath, &prm); err != nil {
		return nil, err
	}
	// RFC 9728 section 3.3: the document must name the resource its URL was built from.
	if prm.Resource != resource {
		return nil, fmt.Errorf("%s%s describes the resource %q, not %s", resource, resourceMetadataPath,
			prm.Resource, resource)
	}
	if len(prm.AuthorizationServers) == 0 {
		return nil, fmt.Errorf("%s%s names no authorization server", resource, resourceMetadataPath)
	}
	if prm.AuthorizationServers[0] != resource {
		return nil, fmt.Errorf("%s%s names the authorization server %q, not %s itself", resource,
			resourceMetadataPath, prm.AuthorizationServers[0], resource)
	}
	issuer := resource
	var as struct {
		Issuer                                     string   `json:"issuer"`
		AuthorizationEndpoint                      string   `json:"authorization_endpoint"`
		TokenEndpoint                              string   `json:"token_endpoint"`
		DeviceAuthorizationEndpoint                string   `json:"device_authorization_endpoint"`
		RevocationEndpoint                         string   `json:"revocation_endpoint"`
		CodeChallengeMethodsSupported              []string `json:"code_challenge_methods_supported"`
		ScopesSupported                            []string `json:"scopes_supported"`
		AuthorizationResponseIssParameterSupported bool     `json:"authorization_response_iss_parameter_supported"`
	}
	where := issuer + serverMetadataPath
	if err := c.getJSON(ctx, where, &as); err != nil {
		return nil, err
	}
	// RFC 8414 section 3.3: the issuer in the document is the one it was fetched for.
	if as.Issuer != issuer {
		return nil, fmt.Errorf("%s names the issuer %q, not %s", where, as.Issuer, issuer)
	}
	if !slices.Contains(as.CodeChallengeMethodsSupported, pkceMethod) {
		return nil, fmt.Errorf("%s does not offer PKCE with %s", where, pkceMethod)
	}
	if !as.AuthorizationResponseIssParameterSupported {
		return nil, fmt.Errorf("%s does not say it sends iss on its redirects (RFC 9207)", where)
	}
	endpoints := []struct {
		name, value string
		required    bool
	}{
		{"authorization_endpoint", as.AuthorizationEndpoint, true},
		{"token_endpoint", as.TokenEndpoint, true},
		{"device_authorization_endpoint", as.DeviceAuthorizationEndpoint, false},
		{"revocation_endpoint", as.RevocationEndpoint, false},
	}
	for _, e := range endpoints {
		if e.value == "" && !e.required {
			continue
		}
		if err := onOrigin(e.value, host); err != nil {
			return nil, fmt.Errorf("%s: %s %w", where, e.name, err)
		}
	}
	return &Metadata{
		Resource:                    resource,
		Issuer:                      issuer,
		ClientID:                    issuer + clientDocumentPath,
		AuthorizationEndpoint:       as.AuthorizationEndpoint,
		TokenEndpoint:               as.TokenEndpoint,
		DeviceAuthorizationEndpoint: as.DeviceAuthorizationEndpoint,
		RevocationEndpoint:          as.RevocationEndpoint,
		ScopesSupported:             as.ScopesSupported,
	}, nil
}

// onOrigin checks that raw is a URL with a path on origin, without a query or fragment.
func onOrigin(raw string, origin *url.URL) error {
	u, err := url.Parse(raw)
	switch {
	case raw == "":
		return errors.New("is missing")
	case err != nil:
		return fmt.Errorf("%q is not a URL", raw)
	case u.Scheme != origin.Scheme || !strings.EqualFold(u.Host, origin.Host) || u.User != nil:
		return fmt.Errorf("%q is not on %s", raw, origin)
	case u.RawQuery != "" || u.Fragment != "" || u.Path == "":
		return fmt.Errorf("%q is not an endpoint URL", raw)
	}
	return nil
}

// getJSON fetches a metadata document.
func (c *OAuthClient) getJSON(ctx context.Context, where string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, where, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	status, body, err := c.do(req)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("GET %s answered HTTP %d: point --host at neo's address", where, status)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("GET %s: the answer is not a metadata document: %w", where, err)
	}
	return nil
}

// postForm sends form to an OAuth endpoint and returns the status and body. Only a failure to reach neo is an
// error.
func (c *OAuthClient) postForm(ctx context.Context, endpoint string, form url.Values) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	return c.do(req)
}

func (c *OAuthClient) do(req *http.Request) (int, []byte, error) {
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s: %w", req.Method, req.URL.Redacted(), unwrapURLError(err))
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxOAuthResponse+1))
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s: reading the answer: %w", req.Method, req.URL.Redacted(), err)
	}
	if len(body) > maxOAuthResponse {
		return 0, nil, fmt.Errorf("%s %s: the answer is too large", req.Method, req.URL.Redacted())
	}
	return res.StatusCode, body, nil
}

// unwrapURLError drops *url.Error's "Post <url>:" prefix, which do adds itself.
func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// OAuthError is an error answer of neo's authorization server (RFC 6749 section 5.2, RFC 8628 section 3.5).
type OAuthError struct {
	StatusCode  int
	Code        string
	Description string
}

// oauthMessages say what the error codes the CLI meets mean, when neo sends no description.
var oauthMessages = map[string]string{
	"access_denied":       "the sign-in was refused in the browser",
	"expired_token":       "the code expired before the sign-in was approved",
	"invalid_grant":       "the sign-in is no longer valid",
	"invalid_client":      "neo does not accept this client",
	"invalid_target":      "neo refused the resource this sign-in is for",
	"invalid_scope":       "neo refused the permissions asked for",
	"unauthorized_client": "neo does not offer this sign-in method to this client",
}

func (e *OAuthError) Error() string {
	msg := e.Description
	if msg == "" {
		msg = oauthMessages[e.Code]
	}
	if msg == "" {
		msg = "neo refused the request"
	}
	return msg + " (" + e.Code + ")"
}

// answerError reads the error answer of an OAuth endpoint.
func answerError(endpoint string, status int, body []byte) error {
	var e struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if json.Unmarshal(body, &e) != nil || e.Error == "" {
		return fmt.Errorf("%s answered HTTP %d", endpoint, status)
	}
	return &OAuthError{StatusCode: status, Code: e.Error, Description: e.Description}
}

// TokenResponse is a successful answer of the token endpoint.
type TokenResponse struct {
	Tokens store.Tokens
	// Scopes are the approved permission ids (scope).
	Scopes []string
}

// token posts form to the token endpoint (RFC 6749 section 5). A success must be a bearer token with an expiry and a
// refresh token: neo always rotates the refresh token, so an answer without one would leave the CLI holding a used
// one.
func (c *OAuthClient) token(ctx context.Context, m *Metadata, form url.Values) (*TokenResponse, error) {
	sent := c.now()
	status, body, err := c.postForm(ctx, m.TokenEndpoint, form)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, answerError(m.TokenEndpoint, status, body)
	}
	var r struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
		Scope        string `json:"scope"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("%s: the answer is not a token response: %w", m.TokenEndpoint, err)
	}
	var missing string
	switch {
	case r.AccessToken == "":
		missing = "an access_token"
	case !strings.EqualFold(r.TokenType, "bearer"):
		return nil, fmt.Errorf("%s answered a token of type %q, not a bearer token", m.TokenEndpoint, r.TokenType)
	case r.ExpiresIn <= 0:
		missing = "expires_in"
	case r.RefreshToken == "":
		missing = "a refresh_token"
	}
	if missing != "" {
		return nil, fmt.Errorf("%s answered without %s", m.TokenEndpoint, missing)
	}
	return &TokenResponse{
		Tokens: store.Tokens{
			AccessToken:  r.AccessToken,
			RefreshToken: r.RefreshToken,
			TokenType:    "Bearer",
			ExpiresAt:    sent.Add(time.Duration(r.ExpiresIn) * time.Second).UTC().Truncate(time.Second),
		},
		Scopes: strings.Fields(r.Scope),
	}, nil
}

// Refresh renews a sign-in with its refresh token (grant_type=refresh_token). The answer carries a new refresh token;
// the one sent is spent. Callers hold store.Dir.Lock and store the new pair before releasing it.
func (c *OAuthClient) Refresh(ctx context.Context, m *Metadata, clientID, refreshToken string) (*TokenResponse, error) {
	return c.token(ctx, m, url.Values{
		"grant_type":    {grantRefreshToken},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
	})
}

// Revoke ends the grant a refresh token belongs to (RFC 7009). Any answer counts: neo answers 200 for a token it
// does not know, and a grant that already ended needs nothing more. Only a failure to reach neo is an error.
func (c *OAuthClient) Revoke(ctx context.Context, m *Metadata, clientID, refreshToken string) error {
	if m.RevocationEndpoint == "" {
		return fmt.Errorf("%s names no revocation endpoint", m.Issuer+serverMetadataPath)
	}
	_, _, err := c.postForm(ctx, m.RevocationEndpoint, url.Values{
		"token":           {refreshToken},
		"token_type_hint": {grantRefreshToken},
		"client_id":       {clientID},
	})
	return err
}

// SignOut ends a profile's sign-in: it revokes the grant with the stored refresh token at the profile's host, then
// deletes the tokens. A sign-in whose tokens are already gone has nothing to revoke and needs no network. The caller
// holds store.Dir.Lock and removes the profile.
func (c *OAuthClient) SignOut(ctx context.Context, p store.Profile, tokens store.TokenStore) error {
	t, err := tokens.Get(p.Item())
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	host, err := ParseHost(p.Host)
	if err != nil {
		return fmt.Errorf("profile %s: %w", p.Name, err)
	}
	m, err := c.Discover(ctx, host)
	if err != nil {
		return err
	}
	if err := c.Revoke(ctx, m, p.ClientID, t.RefreshToken); err != nil {
		return err
	}
	return tokens.Delete(p.Item())
}
