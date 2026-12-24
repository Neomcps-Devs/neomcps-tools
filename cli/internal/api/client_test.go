package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
)

// testKey has the shape of a neo personal access token; it is not a real key.
const testKey = "neo_pat_0123456789abcdefghijABCDEFGHIJ0123456789abc"

func newClient(t *testing.T, srv *httptest.Server, creds auth.Provider) *Client {
	t.Helper()
	if creds == nil {
		k, err := auth.NewAPIKey(testKey, auth.EnvAPIKey)
		if err != nil {
			t.Fatal(err)
		}
		creds = k
	}
	c, err := New(Options{Host: srv.URL, Credentials: creds, UserAgent: "neomcps-cli/test"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDoSendsCredentialAndHeaders(t *testing.T) {
	var got *http.Request
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	resp, err := newClient(t, srv, nil).Do(context.Background(), Request{
		Method: "post",
		Path:   "v1/orgs/wrenslot:restore?dryRun=true",
		Query:  url.Values{"pageSize": {"2"}},
		Body:   []byte(`{"name":"Wrenslot"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || string(resp.Body) != `{"ok":true}` {
		t.Fatalf("response = %d %s", resp.StatusCode, resp.Body)
	}
	checks := map[string][2]string{
		"method":        {got.Method, "POST"},
		"path":          {got.URL.Path, "/v1/orgs/wrenslot:restore"},
		"query":         {got.URL.RawQuery, "dryRun=true&pageSize=2"},
		"authorization": {got.Header.Get("Authorization"), "Bearer " + testKey},
		"user agent":    {got.Header.Get("User-Agent"), "neomcps-cli/test"},
		"accept":        {got.Header.Get("Accept"), "application/json"},
		"content type":  {got.Header.Get("Content-Type"), "application/json"},
		"cookie":        {got.Header.Get("Cookie"), ""},
		"origin":        {got.Header.Get("Origin"), ""},
		"body":          {body, `{"name":"Wrenslot"}`},
	}
	for name, c := range checks {
		if c[0] != c[1] {
			t.Errorf("%s = %q, want %q", name, c[0], c[1])
		}
	}
}

func TestDoReturnsDecodedError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"code":16,"message":"the credential was not accepted","details":[]}`)
	}))
	defer srv.Close()

	resp, err := newClient(t, srv, nil).Do(context.Background(), Request{Path: "/v1/orgs/wrenslot"})
	var ae *Error
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want *Error", err)
	}
	if resp == nil || resp.StatusCode != 401 {
		t.Fatalf("the response is returned with the error: %+v", resp)
	}
	if ae.CodeName() != "unauthenticated" || ae.CredentialSource != auth.EnvAPIKey {
		t.Fatalf("error = %+v", ae)
	}
}

// refreshingProvider stands in for the OAuth provider to come: its first token is refused, Refresh renews it.
type refreshingProvider struct {
	mu        sync.Mutex
	current   string
	refreshes int
}

func (p *refreshingProvider) Token(context.Context) (auth.Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return auth.Token{Scheme: "Bearer", Value: p.current, Source: "test login"}, nil
}

func (p *refreshingProvider) Refresh(_ context.Context, rejected auth.Token) (auth.Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refreshes++
	if rejected.Value == p.current {
		p.current = "fresh"
	}
	return auth.Token{Scheme: "Bearer", Value: p.current, Source: "test login"}, nil
}

func TestDoRefreshesOnceAfter401(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Header.Get("Authorization")+" "+string(b))
		if r.Header.Get("Authorization") != "Bearer fresh" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"code":16,"message":"expired","details":[]}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()

	p := &refreshingProvider{current: "stale"}
	if _, err := newClient(t, srv, p).Do(context.Background(), Request{Method: "POST", Path: "/v1/builds", Body: []byte(`{"a":1}`)}); err != nil {
		t.Fatal(err)
	}
	if p.refreshes != 1 {
		t.Fatalf("refreshes = %d, want 1", p.refreshes)
	}
	want := []string{`Bearer stale {"a":1}`, `Bearer fresh {"a":1}`}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %q, want %q (the body is sent again)", seen, want)
	}
}

func TestDoRefreshesAtMostOnce(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	p := &refreshingProvider{current: "stale"}
	_, err := newClient(t, srv, p).Do(context.Background(), Request{Path: "/v1/info"})
	var ae *Error
	if !errors.As(err, &ae) || ae.StatusCode != 401 || ae.CredentialSource != "test login" {
		t.Fatalf("err = %v", err)
	}
	if calls != 2 || p.refreshes != 1 {
		t.Fatalf("calls = %d, refreshes = %d; want 2 and 1", calls, p.refreshes)
	}
}

func TestDoDoesNotFollowRedirects(t *testing.T) {
	followed := false
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/info", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	})
	mux.HandleFunc("/elsewhere", func(http.ResponseWriter, *http.Request) { followed = true })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	_, err := newClient(t, srv, nil).Do(context.Background(), Request{Path: "/v1/info"})
	var ae *Error
	if !errors.As(err, &ae) || ae.StatusCode != http.StatusFound || ae.Location != "/elsewhere" {
		t.Fatalf("err = %v", err)
	}
	if followed {
		t.Fatal("the redirect was followed")
	}
}

func TestDoTimesOut(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	k, _ := auth.NewAPIKey(testKey, auth.EnvAPIKey)
	c, err := New(Options{Host: srv.URL, Credentials: k, Timeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Do(context.Background(), Request{Path: "/v1/info"})
	if err == nil || !strings.Contains(err.Error(), "no answer within 50ms") {
		t.Fatalf("err = %v", err)
	}
}

func TestDoRefusesOtherHosts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the request reached the server")
	}))
	defer srv.Close()

	c := newClient(t, srv, nil)
	for _, p := range []string{"https://wrenslot.test/v1/info", "//wrenslot.test/v1/info", "", "  "} {
		if _, err := c.Do(context.Background(), Request{Path: p}); err == nil {
			t.Errorf("path %q was accepted", p)
		}
	}
}

func TestNewNeedsCredentials(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("New without credentials succeeded")
	}
}

func TestGetOrganization(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/v1/orgs/fern%2Fstat" {
			t.Errorf("path = %q", r.URL.EscapedPath())
		}
		_, _ = io.WriteString(w, `{"id":"0193f0c2-0000-7000-8000-000000000001","slug":"fernstat","name":"Fernstat",
		  "kind":"team","status":"active","planName":"Pro","membersCount":3,"domainsCount":2,
		  "createdAt":"2026-12-01T10:00:00Z","deletedAt":null,"purgeAfter":null,"ownerAttentionSince":null}`)
	}))
	defer srv.Close()

	o, resp, err := newClient(t, srv, nil).GetOrganization(context.Background(), "fern/stat")
	if err != nil {
		t.Fatal(err)
	}
	if o.Slug != "fernstat" || o.MembersCount != 3 || o.DomainsCount != 2 || o.CreatedAt.Day() != 1 || !o.DeletedAt.IsZero() {
		t.Fatalf("org = %+v", o)
	}
	if resp == nil || len(resp.Body) == 0 {
		t.Fatal("no raw response")
	}
	for _, bad := range []string{"", ".", ".."} {
		if _, _, err := newClient(t, srv, nil).GetOrganization(context.Background(), bad); err == nil {
			t.Fatalf("the org %q was accepted", bad)
		}
	}
}
