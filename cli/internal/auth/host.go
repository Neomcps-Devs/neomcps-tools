package auth

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultHost is neo's production API, which is also its authorization server.
const DefaultHost = "https://app.neomcps.com"

// ParseHost turns a --host value into an origin: scheme, host and optional port, written as the SDK and neo write it
// (lower case, without the scheme's default port). A bare name (app.neomcps.com, localhost:8080) means https; empty
// means DefaultHost. Plain http is accepted only for loopback hosts (localhost, *.localhost, 127.0.0.0/8, ::1), so a
// credential never crosses a network unencrypted.
func ParseHost(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = DefaultHost
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("host %q is not a URL: %w", raw, err)
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return nil, fmt.Errorf("host %q: use an https:// address", raw)
	case u.Hostname() == "":
		return nil, fmt.Errorf("host %q has no host name", raw)
	case u.User != nil:
		return nil, fmt.Errorf("host %q: credentials do not belong in the host; use %s", u.Redacted(), EnvAPIKey)
	case u.RawQuery != "" || u.Fragment != "":
		return nil, fmt.Errorf("host %q: give the server's address without a query or fragment", raw)
	case strings.Trim(u.Path, "/") != "":
		return nil, fmt.Errorf("host %q: give the server's origin, such as %s, without a path", raw, DefaultHost)
	case u.Scheme == "http" && !IsLoopback(u.Hostname()):
		return nil, fmt.Errorf("host %q: use https; plain http is only allowed for localhost", raw)
	}
	host := strings.ToLower(u.Host)
	if p := u.Port(); u.Scheme == "https" && p == "443" || u.Scheme == "http" && p == "80" {
		host = strings.TrimSuffix(host, ":"+p)
	}
	return &url.URL{Scheme: u.Scheme, Host: host}, nil
}

// IsLoopback reports whether host (a name or an IP literal, without port) is this machine.
func IsLoopback(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// NewHTTPClient is the HTTP client of every call neomcps makes with a credential: no cookie jar, and a redirect is
// answered as an error, since following one could turn a POST into a GET or carry a credential somewhere the host
// did not name. transport nil means a copy of http.DefaultTransport.
func NewHTTPClient(transport http.RoundTripper, timeout time.Duration) *http.Client {
	if transport == nil {
		transport = http.DefaultTransport.(*http.Transport).Clone()
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
