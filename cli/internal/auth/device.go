package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Device authorization (RFC 8628): the first poll waits interval seconds (5 when neo gives none), and every slow_down
// adds 5 seconds to it.
const (
	defaultPollInterval = 5 * time.Second
	slowDownStep        = 5 * time.Second
)

// deviceAuthorization is the answer of the device authorization endpoint (RFC 8628 section 3.2).
type deviceAuthorization struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int64  `json:"expires_in"`
	Interval                int64  `json:"interval"`
}

// loginWithCode runs the device flow: it shows the code and the page to enter it on, then polls until the person
// approves, refuses, or the code expires.
func (c *OAuthClient) loginWithCode(ctx context.Context, m *Metadata, o LoginOptions) (*TokenResponse, error) {
	d, err := c.authorizeDevice(ctx, m, o.Scopes, o.OrgHint)
	if err != nil {
		return nil, err
	}
	_, _ = fmt.Fprintf(o.Prompt, "To sign in, open this page in a browser on any device:\n\n  %s\n\nand enter the code:\n\n"+
		"  %s\n\n", d.VerificationURI, d.UserCode)
	if d.VerificationURIComplete != "" {
		_, _ = fmt.Fprintf(o.Prompt, "Or open %s, which fills in the code.\n", d.VerificationURIComplete)
	}
	lasts := "1 minute"
	if minutes := (d.ExpiresIn + 30) / 60; minutes > 1 {
		lasts = fmt.Sprintf("%d minutes", minutes)
	}
	_, _ = fmt.Fprintf(o.Prompt, "Enter the code only if you ran neomcps login yourself. Waiting for you to approve "+
		"(the code works for %s)...\n", lasts)
	return c.pollDevice(ctx, m, d, o.Sleep)
}

// authorizeDevice asks for a device code (RFC 8628 section 3.1) for the REST API.
func (c *OAuthClient) authorizeDevice(ctx context.Context, m *Metadata, scopes []string,
	orgHint string) (*deviceAuthorization, error) {
	if m.DeviceAuthorizationEndpoint == "" {
		return nil, fmt.Errorf("%s does not offer sign-in with a code: sign in on a machine with a browser",
			m.Issuer)
	}
	form := url.Values{"client_id": {m.ClientID}, "resource": {m.Resource}}
	if len(scopes) > 0 {
		form.Set("scope", strings.Join(scopes, " "))
	}
	if orgHint != "" {
		form.Set("org_hint", orgHint)
	}
	status, body, err := c.postForm(ctx, m.DeviceAuthorizationEndpoint, form)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, answerError(m.DeviceAuthorizationEndpoint, status, body)
	}
	var d deviceAuthorization
	if err := json.Unmarshal(body, &d); err != nil {
		return nil, fmt.Errorf("%s: the answer is not a device authorization: %w", m.DeviceAuthorizationEndpoint, err)
	}
	issuer, err := ParseHost(m.Issuer)
	if err != nil {
		return nil, err
	}
	switch {
	case d.DeviceCode == "" || d.UserCode == "" || d.ExpiresIn <= 0:
		return nil, fmt.Errorf("%s answered without a device code, a user code or their lifetime",
			m.DeviceAuthorizationEndpoint)
	case onOrigin(d.VerificationURI, issuer) != nil:
		return nil, fmt.Errorf("%s answered the verification page %q, which is not on %s",
			m.DeviceAuthorizationEndpoint, d.VerificationURI, m.Issuer)
	case d.VerificationURIComplete != "" && !strings.HasPrefix(d.VerificationURIComplete, d.VerificationURI+"?"):
		return nil, fmt.Errorf("%s answered the verification page %q, which is not %s",
			m.DeviceAuthorizationEndpoint, d.VerificationURIComplete, d.VerificationURI)
	}
	return &d, nil
}

// pollDevice polls the token endpoint (RFC 8628 section 3.4): it waits the interval before each poll, keeps polling
// on authorization_pending, waits 5 seconds longer from each slow_down on, and ends on a token or any other answer.
func (c *OAuthClient) pollDevice(ctx context.Context, m *Metadata, d *deviceAuthorization,
	sleep func(context.Context, time.Duration) error) (*TokenResponse, error) {
	interval := time.Duration(d.Interval) * time.Second
	if interval <= 0 {
		interval = defaultPollInterval
	}
	expires := c.now().Add(time.Duration(d.ExpiresIn) * time.Second)
	form := url.Values{
		"grant_type":  {grantDeviceCode},
		"device_code": {d.DeviceCode},
		"client_id":   {m.ClientID},
	}
	for {
		if c.now().Add(interval).After(expires) {
			return nil, &OAuthError{Code: "expired_token"}
		}
		if err := sleep(ctx, interval); err != nil {
			return nil, err
		}
		r, err := c.token(ctx, m, form)
		var oe *OAuthError
		if !errors.As(err, &oe) {
			return r, err
		}
		switch oe.Code {
		case "authorization_pending":
		case "slow_down":
			interval += slowDownStep
		default:
			return nil, err
		}
	}
}
