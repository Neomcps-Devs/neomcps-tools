package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/neotest"
)

func newTestClient() *OAuthClient { return NewOAuthClient(nil, "neomcps-cli/test", 5*time.Second) }

func testServer(t *testing.T) *neotest.Server { return neotest.New(t) }

func discover(t *testing.T, host string) *Metadata {
	t.Helper()
	u, err := ParseHost(host)
	if err != nil {
		t.Fatal(err)
	}
	m, err := newTestClient().Discover(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// follow is the person's browser: it opens the authorization URL, where the fake consent screen answers at once, and
// follows the redirect to the CLI's loopback listener.
func follow(t *testing.T, u string) error {
	t.Helper()
	_, err := browse(u)
	return err
}

// browse is follow returning the page the listener answered.
func browse(u string) (string, error) {
	resp, err := http.Get(u)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func TestDiscover(t *testing.T) {
	srv := testServer(t)
	m := discover(t, srv.URL)
	want := Metadata{
		Resource: srv.URL, Issuer: srv.URL, ClientID: srv.URL + "/oauth/clients/cli.json",
		AuthorizationEndpoint: srv.URL + "/oauth/authorize", TokenEndpoint: srv.URL + "/oauth/token",
		DeviceAuthorizationEndpoint: srv.URL + "/oauth/device", RevocationEndpoint: srv.URL + "/oauth/revoke",
		ScopesSupported: neotest.Scopes,
	}
	if !reflect.DeepEqual(*m, want) {
		t.Fatalf("metadata =\n%+v\nwant\n%+v", *m, want)
	}
}

// metadataServer serves the two metadata documents; edit changes the authorization server's.
func metadataServer(t *testing.T, resource func(origin string) map[string]any,
	edit func(origin string, as map[string]any)) string {
	t.Helper()
	var origin string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource":
			writeTestJSON(w, resource(origin))
		case "/.well-known/oauth-authorization-server":
			as := map[string]any{
				"issuer": origin, "authorization_endpoint": origin + "/oauth/authorize",
				"token_endpoint": origin + "/oauth/token", "code_challenge_methods_supported": []string{"S256"},
				"authorization_response_iss_parameter_supported": true,
			}
			edit(origin, as)
			writeTestJSON(w, as)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	origin = srv.URL
	return origin
}

func writeTestJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func TestDiscoverRefusesWhatItCannotTrust(t *testing.T) {
	same := func(origin string) map[string]any {
		return map[string]any{"resource": origin, "authorization_servers": []string{origin}}
	}
	keep := func(string, map[string]any) {}
	cases := []struct {
		name     string
		resource func(string) map[string]any
		edit     func(string, map[string]any)
		want     string
	}{
		{"another resource", func(o string) map[string]any {
			return map[string]any{"resource": o + "/v1/mcp", "authorization_servers": []string{o}}
		}, keep, "describes the resource"},
		{"no authorization server", func(o string) map[string]any { return map[string]any{"resource": o} }, keep,
			"names no authorization server"},
		{"http issuer elsewhere", func(o string) map[string]any {
			return map[string]any{"resource": o, "authorization_servers": []string{"http://app.pedalbrook.test"}}
		}, keep, "names the authorization server \"http://app.pedalbrook.test\", not"},
		{"https issuer elsewhere", func(o string) map[string]any {
			return map[string]any{"resource": o, "authorization_servers": []string{"https://auth.pedalbrook.test"}}
		}, keep, "names the authorization server \"https://auth.pedalbrook.test\", not"},
		{"issuer mismatch", same, func(_ string, as map[string]any) { as["issuer"] = "https://app.pedalbrook.test" },
			"names the issuer"},
		{"no S256", same, func(_ string, as map[string]any) { as["code_challenge_methods_supported"] = []string{"plain"} },
			"does not offer PKCE"},
		{"no iss", same, func(_ string, as map[string]any) {
			delete(as, "authorization_response_iss_parameter_supported")
		}, "does not say it sends iss on its redirects"},
		{"token endpoint elsewhere", same, func(_ string, as map[string]any) {
			as["token_endpoint"] = "https://tokens.pedalbrook.test/oauth/token"
		}, "token_endpoint \"https://tokens.pedalbrook.test/oauth/token\" is not on"},
		{"no token endpoint", same, func(_ string, as map[string]any) { delete(as, "token_endpoint") },
			"token_endpoint is missing"},
		{"revocation elsewhere", same, func(_ string, as map[string]any) {
			as["revocation_endpoint"] = "https://app.pedalbrook.test/oauth/revoke"
		}, "revocation_endpoint"},
	}
	for _, tc := range cases {
		origin := metadataServer(t, tc.resource, tc.edit)
		u, _ := ParseHost(origin)
		_, err := newTestClient().Discover(context.Background(), u)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}

	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	u, _ := ParseHost(srv.URL)
	if _, err := newTestClient().Discover(context.Background(), u); err == nil ||
		!strings.Contains(err.Error(), "answered HTTP 404: point --host at neo's address") {
		t.Fatalf("not neo: %v", err)
	}
}

func TestLoginInTheBrowser(t *testing.T) {
	srv := testServer(t)
	m := discover(t, srv.URL)
	var prompt strings.Builder
	var page string
	r, err := newTestClient().Login(context.Background(), m, LoginOptions{
		Scopes:  []string{"org.read", "domain.build"},
		OrgHint: "wrenslot",
		Prompt:  &prompt,
		OpenBrowser: func(u string) (err error) {
			page, err = browse(u)
			return err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Scopes, []string{"org.read", "domain.build"}) || !strings.HasPrefix(r.Tokens.AccessToken, "neo_oat_") ||
		!strings.HasPrefix(r.Tokens.RefreshToken, "neo_ort_") || r.Tokens.ExpiresAt.Before(time.Now().Add(59*time.Minute)) {
		t.Fatalf("tokens %v, scopes %v", r.Tokens, r.Scopes)
	}
	if !strings.Contains(page, "You are signed in to neomcps. You can close this tab") {
		t.Fatalf("callback page = %q", page)
	}
	q := srv.AuthorizeRequests()[0]
	for k, want := range map[string]string{"response_type": "code", "client_id": srv.ClientID(), "resource": srv.URL,
		"code_challenge_method": "S256", "scope": "org.read domain.build", "org_hint": "wrenslot"} {
		if q.Get(k) != want {
			t.Errorf("authorize %s = %q, want %q", k, q.Get(k), want)
		}
	}
	form := srv.TokenForms()[0]
	if form.Get("grant_type") != "authorization_code" || form.Get("redirect_uri") != q.Get("redirect_uri") ||
		pkceChallenge(form.Get("code_verifier")) != q.Get("code_challenge") || form.Get("resource") != srv.URL {
		t.Fatalf("token form = %v", form)
	}
	if !strings.Contains(prompt.String(), "Opening your browser to sign in to "+srv.URL) {
		t.Fatalf("prompt = %q", prompt.String())
	}
}

func TestLoginWithoutScopesAsksForNone(t *testing.T) {
	srv := testServer(t)
	r, err := newTestClient().Login(context.Background(), discover(t, srv.URL), LoginOptions{
		OpenBrowser: func(u string) error { return follow(t, u) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if q := srv.AuthorizeRequests()[0]; q.Has("scope") || q.Has("org_hint") {
		t.Fatalf("authorize query = %v", q)
	}
	if !slices.Equal(r.Scopes, neotest.ReadOnly) {
		t.Fatalf("scopes = %v, want neo's read-only preset", r.Scopes)
	}
}

func TestLoginCancelledInTheBrowser(t *testing.T) {
	srv := testServer(t)
	srv.Deny = true
	var page string
	_, err := newTestClient().Login(context.Background(), discover(t, srv.URL), LoginOptions{
		OpenBrowser: func(u string) (err error) {
			page, err = browse(u)
			return err
		},
	})
	var ae *AuthorizationError
	if !errors.As(err, &ae) || ae.Code != "access_denied" || err.Error() != "the sign-in was cancelled in the browser" {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(page, "The sign-in did not finish: the sign-in was cancelled in the browser.") {
		t.Fatalf("page = %q", page)
	}
	if len(srv.TokenForms()) != 0 {
		t.Fatal("a code was exchanged")
	}
}

func TestLoginRefusesAnotherIssuer(t *testing.T) {
	srv := testServer(t)
	srv.RedirectIssuer = "https://app.pedalbrook.test"
	_, err := newTestClient().Login(context.Background(), discover(t, srv.URL), LoginOptions{
		OpenBrowser: func(u string) error { return follow(t, u) },
	})
	if !errors.Is(err, errRefusedAnswer) || !strings.Contains(err.Error(), "another issuer") {
		t.Fatalf("err = %v", err)
	}
	if len(srv.TokenForms()) != 0 {
		t.Fatal("the code of a mixed-up answer was exchanged")
	}
}

func TestLoginFallsBackToACodeWithoutABrowser(t *testing.T) {
	srv := testServer(t)
	srv.DeviceAnswers = []string{"authorization_pending", "slow_down"}
	var prompt strings.Builder
	var waits []time.Duration
	r, err := newTestClient().Login(context.Background(), discover(t, srv.URL), LoginOptions{
		Scopes:      []string{"domain.read"},
		Prompt:      &prompt,
		OpenBrowser: func(string) error { return errors.New("no graphical display") },
		Sleep: func(_ context.Context, d time.Duration) error {
			waits = append(waits, d)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Scopes, []string{"domain.read"}) {
		t.Fatalf("scopes = %v", r.Scopes)
	}
	if !slices.Equal(waits, []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second}) {
		t.Fatalf("waits = %v", waits)
	}
	out := prompt.String()
	for _, want := range []string{
		"No browser could be opened (no graphical display). Signing in with a code instead.",
		"open this page in a browser on any device:\n\n  " + srv.URL + "/device\n",
		"\n  " + neotest.UserCode + "\n",
		"Or open " + srv.URL + "/device?user_code=" + neotest.UserCode + ", which fills in the code.",
		"Enter the code only if you ran neomcps login yourself.",
		"(the code works for 10 minutes)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prompt lacks %q:\n%s", want, out)
		}
	}
	forms := srv.TokenForms()
	if forms[0].Get("client_id") != srv.ClientID() || forms[0].Get("resource") != srv.URL ||
		forms[0].Get("scope") != "domain.read" || len(forms) != 4 {
		t.Fatalf("forms = %v", forms)
	}
	if len(srv.AuthorizeRequests()) != 0 {
		t.Fatal("the browser flow reached neo")
	}
}

func TestLoginWithDeviceRefused(t *testing.T) {
	srv := testServer(t)
	srv.DeviceAnswers = []string{"access_denied"}
	_, err := newTestClient().Login(context.Background(), discover(t, srv.URL), LoginOptions{
		Device:      true,
		OpenBrowser: func(string) error { t.Fatal("--device opened a browser"); return nil },
		Sleep:       func(context.Context, time.Duration) error { return nil },
	})
	var oe *OAuthError
	if !errors.As(err, &oe) || oe.Code != "access_denied" || err.Error() != "the sign-in was refused in the browser (access_denied)" {
		t.Fatalf("err = %v", err)
	}
}

func TestLoginStopsWithTheContext(t *testing.T) {
	srv := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := newTestClient().Login(ctx, discover(t, srv.URL), LoginOptions{
		OpenBrowser: func(string) error {
			cancel()
			return nil
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestCallbackIgnoresOtherPathsAndLaterAnswers(t *testing.T) {
	srv := testServer(t)
	var callback string
	_, err := newTestClient().Login(context.Background(), discover(t, srv.URL), LoginOptions{
		OpenBrowser: func(u string) error {
			au, _ := url.Parse(u)
			callback = au.Query().Get("redirect_uri")
			cb, _ := url.Parse(callback)
			resp, err := http.Get("http://" + cb.Host + "/favicon.ico")
			if err != nil || resp.StatusCode != http.StatusNotFound {
				t.Errorf("favicon: %v %v", resp, err)
			}
			if resp != nil {
				_ = resp.Body.Close()
			}
			return follow(t, u)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := http.Get(callback + "?state=x"); err == nil {
		t.Fatal("the listener still answers after the sign-in")
	}
}

func TestCallbackWaitsPastAnswersOfOtherSignIns(t *testing.T) {
	srv := testServer(t)
	_, err := newTestClient().Login(context.Background(), discover(t, srv.URL), LoginOptions{
		OpenBrowser: func(u string) error {
			au, _ := url.Parse(u)
			callback, _ := url.Parse(au.Query().Get("redirect_uri"))
			// An old tab or a page probing the port: refused, and the sign-in goes on.
			page, err := browse(callback.String() + "?code=neo_oac_forged&state=other&iss=" + url.QueryEscape(srv.URL))
			if err != nil || !strings.Contains(page, "This answer is not for the sign-in neomcps started.") {
				t.Errorf("another state: page %q, err %v", page, err)
			}
			// The listener under another name (DNS rebinding) does not answer, even with this sign-in's state.
			req, _ := http.NewRequest(http.MethodGet, callback.String()+"?code=neo_oac_forged&state="+
				url.QueryEscape(au.Query().Get("state"))+"&iss="+url.QueryEscape(srv.URL), nil)
			req.Host = "rebound.pedalbrook.test:" + callback.Port()
			resp, err := http.DefaultClient.Do(req)
			if err != nil || resp.StatusCode != http.StatusNotFound {
				t.Errorf("another host name: %v %v", resp, err)
			}
			if resp != nil {
				_ = resp.Body.Close()
			}
			return follow(t, u)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if forms := srv.TokenForms(); len(forms) != 1 || forms[0].Get("code") == "neo_oac_forged" {
		t.Fatalf("token forms = %v", forms)
	}
}

func TestRevokeCountsAnyAnswer(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusBadRequest, http.StatusServiceUnavailable} {
		var form url.Values
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			form = r.PostForm
			w.WriteHeader(status)
		}))
		m := &Metadata{Issuer: srv.URL, RevocationEndpoint: srv.URL + "/oauth/revoke"}
		if err := newTestClient().Revoke(context.Background(), m, "client", "neo_ort_r"); err != nil {
			t.Errorf("HTTP %d: %v", status, err)
		}
		srv.Close()
		if form.Get("token") != "neo_ort_r" || form.Get("token_type_hint") != "refresh_token" || form.Get("client_id") != "client" {
			t.Errorf("form = %v", form)
		}
	}
	m := &Metadata{Issuer: "http://127.0.0.1:1", RevocationEndpoint: "http://127.0.0.1:1/oauth/revoke"}
	if err := newTestClient().Revoke(context.Background(), m, "client", "neo_ort_r"); err == nil {
		t.Fatal("an unreachable neo counted as revoked")
	}
}
