package auth

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The loopback redirect (RFC 8252 section 7.3): neo's first-party CLI client registers http://127.0.0.1/callback and
// accepts it on any port, so the CLI listens on a port the system picks.
const callbackPath = "/callback"

// loginTimeout is how long login waits for the browser; neo keeps a pending authorization request for 20 minutes.
const loginTimeout = 20 * time.Minute

// LoginOptions configures Login.
type LoginOptions struct {
	// Scopes are the permission ids to ask for; none asks for neo's read-only access. The consent screen offers at
	// most these.
	Scopes []string
	// OrgHint is the slug of the organization the consent screen preselects.
	OrgHint string
	// Device signs in with a code entered on any device (RFC 8628) instead of a browser on this machine.
	Device bool
	// OpenBrowser opens the authorization URL; an error means no browser opens, and Login signs in with a code.
	OpenBrowser func(url string) error
	// Sleep waits between device polls (a timer; tests pass their own).
	Sleep func(ctx context.Context, d time.Duration) error
	// Prompt receives what the person needs to do: the URL to open, the code to enter.
	Prompt io.Writer
}

// Login signs in at the authorization server m describes and returns the first token pair. By default it opens the
// browser on this machine with a loopback redirect and PKCE; with Device, or when no browser opens, it shows a code
// to enter on any device. The person chooses the organization, the domains, the access and the expiry on neo's
// consent screen.
func (c *OAuthClient) Login(ctx context.Context, m *Metadata, o LoginOptions) (*TokenResponse, error) {
	if o.Sleep == nil {
		o.Sleep = Sleep
	}
	if o.Prompt == nil {
		o.Prompt = io.Discard
	}
	if !o.Device {
		r, err := c.loginInBrowser(ctx, m, o)
		var nb noBrowserError
		if !errors.As(err, &nb) {
			return r, err
		}
		_, _ = fmt.Fprintf(o.Prompt, "No browser could be opened (%v). Signing in with a code instead.\n\n", nb.err)
	}
	return c.loginWithCode(ctx, m, o)
}

// noBrowserError is OpenBrowser's failure: Login falls back to a code.
type noBrowserError struct{ err error }

func (e noBrowserError) Error() string { return "no browser could be opened: " + e.err.Error() }

// loginInBrowser runs the authorization code flow with a loopback redirect.
func (c *OAuthClient) loginInBrowser(ctx context.Context, m *Metadata, o LoginOptions) (*TokenResponse, error) {
	if o.OpenBrowser == nil {
		return nil, noBrowserError{errors.New("no way to open one is configured")}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listening for the browser's answer: %w", err)
	}
	addr := ln.Addr().String()
	redirectURI := "http://" + addr + callbackPath
	state, verifier := randomToken(), randomToken()
	authorize := authorizeURL(m, redirectURI, state, pkceChallenge(verifier), o.Scopes, o.OrgHint)

	answers := make(chan callbackAnswer, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+callbackPath, func(w http.ResponseWriter, r *http.Request) {
		// Only neo's redirect for this sign-in counts. A request addressed by another name (DNS rebinding) is not
		// answered, and one without this sign-in's state (an old tab, a page probing the port) is refused while the
		// wait goes on.
		if r.Host != addr {
			http.NotFound(w, r)
			return
		}
		code, err := parseAuthorizationResponse(r.URL.Query(), state, m.Issuer)
		writeCallbackPage(w, err)
		if errors.Is(err, errOtherState) {
			return
		}
		select {
		case answers <- callbackAnswer{code: code, err: err}:
		default:
		}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()

	if err := o.OpenBrowser(authorize); err != nil {
		return nil, noBrowserError{err}
	}
	_, _ = fmt.Fprintf(o.Prompt, "Opening your browser to sign in to %s. If it does not open, go to:\n\n  %s\n\n"+
		"Waiting for you to approve in the browser...\n", m.Issuer, authorize)

	timer := time.NewTimer(loginTimeout)
	defer timer.Stop()
	var a callbackAnswer
	select {
	case a = <-answers:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, fmt.Errorf("the browser did not answer within %s: run neomcps login again", loginTimeout)
	}
	if a.err != nil {
		return nil, a.err
	}
	return c.token(ctx, m, url.Values{
		"grant_type":    {grantAuthorizationCode},
		"code":          {a.code},
		"redirect_uri":  {redirectURI},
		"client_id":     {m.ClientID},
		"code_verifier": {verifier},
		"resource":      {m.Resource},
	})
}

type callbackAnswer struct {
	code string
	err  error
}

// authorizeURL is the authorization request: the code flow (RFC 6749 section 4.1.1) with PKCE (RFC 7636) for the
// REST API (RFC 8707 resource), and neo's org_hint.
func authorizeURL(m *Metadata, redirectURI, state, challenge string, scopes []string, orgHint string) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {m.ClientID},
		"redirect_uri":          {redirectURI},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {pkceMethod},
		"resource":              {m.Resource},
	}
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	if orgHint != "" {
		q.Set("org_hint", orgHint)
	}
	return m.AuthorizationEndpoint + "?" + q.Encode()
}

// errRefusedAnswer marks an authorization response the CLI does not trust; its code is never used. errOtherState is
// the refusal of one without this sign-in's state, which is not the answer the sign-in waits for.
var (
	errRefusedAnswer = errors.New("the browser's answer was refused")
	errOtherState    = fmt.Errorf("%w: it does not carry this sign-in's state", errRefusedAnswer)
)

// AuthorizationError is the error an authorization response carried (RFC 6749 section 4.1.2.1): access_denied when
// the person chose Cancel.
type AuthorizationError struct {
	Code        string
	Description string
}

func (e *AuthorizationError) Error() string {
	if e.Code == "access_denied" {
		return "the sign-in was cancelled in the browser"
	}
	if e.Description != "" {
		return fmt.Sprintf("neo did not sign you in: %s (%s)", e.Description, e.Code)
	}
	return fmt.Sprintf("neo did not sign you in (%s)", e.Code)
}

// parseAuthorizationResponse reads the redirect to the loopback listener. It checks state first and then iss (RFC
// 9207, which neo sends on every redirect), and only then reads code or error.
func parseAuthorizationResponse(q url.Values, state, issuer string) (string, error) {
	if q.Get("state") != state {
		return "", errOtherState
	}
	switch iss, ok := q["iss"]; {
	case !ok:
		return "", fmt.Errorf("%w: it does not name its issuer", errRefusedAnswer)
	case len(iss) != 1 || iss[0] != issuer:
		return "", fmt.Errorf("%w: it comes from another issuer than %s", errRefusedAnswer, issuer)
	}
	if e := q.Get("error"); e != "" {
		return "", &AuthorizationError{Code: e, Description: q.Get("error_description")}
	}
	code := q.Get("code")
	if code == "" {
		return "", fmt.Errorf("%w: it has no code", errRefusedAnswer)
	}
	return code, nil
}

// writeCallbackPage answers the browser after the redirect.
func writeCallbackPage(w http.ResponseWriter, err error) {
	msg := "You are signed in to neomcps. You can close this tab and go back to the terminal."
	status := http.StatusOK
	switch {
	case errors.Is(err, errOtherState):
		msg = "This answer is not for the sign-in neomcps started."
		status = http.StatusBadRequest
	case err != nil:
		msg = "The sign-in did not finish: " + err.Error() + ". Go back to the terminal for details."
		status = http.StatusBadRequest
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "<!doctype html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><title>neomcps</title>"+
		"</head>\n<body><p>"+html.EscapeString(msg)+"</p></body></html>\n")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// Sleep waits d, or until ctx ends: the timer between polls (a sign-in with a code, a running scan).
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
