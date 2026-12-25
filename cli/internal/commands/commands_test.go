package commands

import (
	"bytes"
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/buildinfo"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/store"
)

// TestMain puts the keychain in memory: no test reads or writes the real one.
func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(m.Run())
}

// testKey has the shape of a neo personal access token; it is not a real key.
const testKey = "neo_pat_0123456789abcdefghijABCDEFGHIJ0123456789abc"

// fakeNeo is a synthetic neo API: it records the requests and answers with the handler.
type fakeNeo struct {
	*httptest.Server
	mu       sync.Mutex
	requests []recorded
}

type recorded struct {
	method, path, rawPath, query, auth, userAgent, contentType, body string
}

func newFakeNeo(t *testing.T, h http.HandlerFunc) *fakeNeo {
	t.Helper()
	f := &fakeNeo{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.requests = append(f.requests, recorded{
			method: r.Method, path: r.URL.Path, rawPath: r.URL.EscapedPath(), query: r.URL.RawQuery,
			auth: r.Header.Get("Authorization"), userAgent: r.Header.Get("User-Agent"),
			contentType: r.Header.Get("Content-Type"), body: string(b),
		})
		f.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeNeo) only(t *testing.T) recorded {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(f.requests))
	}
	return f.requests[0]
}

func (f *fakeNeo) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func jsonAnswer(status int, body string, header ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

type result struct {
	code           int
	stdout, stderr string
}

// invocation is the environment of a run. Without XDG_CONFIG_HOME it gets an empty configuration directory of its
// own, so no test reads the real one.
type invocation struct {
	env   map[string]string
	stdin string
	files map[string]string
	// defaultBrowser leaves Options.OpenBrowser unset, so the sign-in page opens with the browser the environment
	// names; otherwise approveInBrowser opens it.
	defaultBrowser bool
	// terminal makes standard error a terminal, where waiting commands show their progress.
	terminal bool
}

func (in invocation) run(t *testing.T, args ...string) result {
	t.Helper()
	env := maps.Clone(in.env)
	if env == nil {
		env = map[string]string{}
	}
	if env[store.EnvConfigHome] == "" {
		env[store.EnvConfigHome] = t.TempDir()
	}
	var out, errOut bytes.Buffer
	openBrowser := approveInBrowser
	if in.defaultBrowser {
		openBrowser = nil
	}
	code := Run(context.Background(), Options{
		Build:       buildinfo.Info{Version: "1.2.3", Commit: "abc1234", Date: "2026-12-23T00:00:00Z"},
		Stdin:       strings.NewReader(in.stdin),
		Stdout:      &out,
		Stderr:      &errOut,
		Getenv:      func(k string) string { return env[k] },
		OpenBrowser: openBrowser,
		Sleep:       func(context.Context, time.Duration) error { return nil },
		IsTerminal:  func(io.Writer) bool { return in.terminal },
		ReadFile: func(name string) ([]byte, error) {
			if v, ok := in.files[name]; ok {
				return []byte(v), nil
			}
			return nil, os.ErrNotExist
		},
	}, args)
	return result{code, out.String(), errOut.String()}
}

// approveInBrowser is the person's browser: it opens the sign-in page, where the synthetic neo approves at once, and
// follows the redirect to neomcps's listener.
func approveInBrowser(u string) error {
	resp, err := http.Get(u)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.Body.Close()
}

// signedIn is an invocation against srv with an API key in the environment.
func signedIn(srv *fakeNeo) invocation {
	return invocation{env: map[string]string{auth.EnvHost: srv.URL, auth.EnvAPIKey: testKey}}
}

func TestVersion(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--version"}} {
		r := invocation{}.run(t, args...)
		if want := "neomcps version 1.2.3 (commit abc1234, built 2026-12-23T00:00:00Z)\n"; r.code != 0 || r.stdout != want {
			t.Fatalf("%v: code %d, stdout %q, want %q", args, r.code, r.stdout, want)
		}
	}
	var out bytes.Buffer
	Run(context.Background(), Options{Stdout: &out, Stderr: io.Discard, Getenv: func(string) string { return "" }}, []string{"version"})
	if want := "neomcps version dev (commit none, built unknown)\n"; out.String() != want {
		t.Fatalf("dev build = %q, want %q", out.String(), want)
	}
}

func TestAPIGetPrintsIndentedJSON(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(200, `{"domains":[{"host":"wrenslot.test"}],"nextPageToken":""}`))
	r := signedIn(srv).run(t, "api", "get", "/v1/orgs/wrenslot/workspaces", "-F", "pageSize=2", "-F", "includeDrafts=true")
	if r.code != 0 {
		t.Fatalf("code %d, stderr %s", r.code, r.stderr)
	}
	want := "{\n  \"domains\": [\n    {\n      \"host\": \"wrenslot.test\"\n    }\n  ],\n  \"nextPageToken\": \"\"\n}\n"
	if r.stdout != want {
		t.Fatalf("stdout = %q, want %q", r.stdout, want)
	}
	got := srv.only(t)
	if got.method != "GET" || got.path != "/v1/orgs/wrenslot/workspaces" || got.query != "includeDrafts=true&pageSize=2" {
		t.Fatalf("request = %+v", got)
	}
	if got.auth != "Bearer "+testKey || got.userAgent != "neomcps-cli/1.2.3" || got.body != "" {
		t.Fatalf("request = %+v", got)
	}
}

func TestAPIPostSendsTypedFields(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(200, `{}`))
	in := signedIn(srv)
	in.files = map[string]string{"note.txt": "from a file"}
	r := in.run(t, "api", "PATCH", "/v1/workspaces/d1",
		"-F", "count=3", "-F", "live=false", "-F", "cleared=null", "-F", "note=@note.txt", "-F", "label=v1.2",
		"-f", "name=123")
	if r.code != 0 {
		t.Fatalf("code %d, stderr %s", r.code, r.stderr)
	}
	got := srv.only(t)
	want := `{"cleared":null,"count":3,"label":"v1.2","live":false,"name":"123","note":"from a file"}`
	if got.method != "PATCH" || got.body != want || got.contentType != "application/json" || got.query != "" {
		t.Fatalf("request = %+v, want body %s", got, want)
	}
}

func TestAPIInputFromStdin(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(200, `{"id":"b1"}`))
	in := signedIn(srv)
	in.stdin = `{"domainId": "d1", "mode": "full"}`
	r := in.run(t, "api", "POST", "/v1/builds", "--input", "-", "-f", "requestId=r1")
	if r.code != 0 {
		t.Fatalf("code %d, stderr %s", r.code, r.stderr)
	}
	got := srv.only(t)
	if got.body != in.stdin || got.query != "requestId=r1" {
		t.Fatalf("request = %+v", got)
	}

	in.stdin = "not json"
	if r := in.run(t, "api", "POST", "/v1/builds", "--input", "-"); r.code != 1 || !strings.Contains(r.stderr, "is not JSON") {
		t.Fatalf("invalid input: code %d, stderr %q", r.code, r.stderr)
	}
	in.stdin = `{}`
	r = in.run(t, "api", "POST", "/v1/builds", "--input", "-", "-F", "x=@-")
	if r.code != 1 || !strings.Contains(r.stderr, "standard input can only be read once") {
		t.Fatalf("stdin twice: code %d, stderr %q", r.code, r.stderr)
	}
	if srv.count() != 1 {
		t.Fatalf("requests = %d, want 1", srv.count())
	}
}

func TestAPIRefusalGoesToStderrAndExits1(t *testing.T) {
	body := `{"code":7,"message":"API keys can't do this. Use the app.","details":[{"@type":"type.googleapis.com/neo.v1.Refusal","reason":"api_key_not_allowed","message":"API keys can't do this. Use the app.","actionLabel":"","actionPath":"","params":{}}]}`
	srv := newFakeNeo(t, jsonAnswer(403, body, "X-Request-Id", "req-7"))
	r := signedIn(srv).run(t, "api", "GET", "/v1/account/organizations")
	if r.code != 1 {
		t.Fatalf("code = %d", r.code)
	}
	if !strings.HasPrefix(r.stdout, "{\n  \"code\": 7,") {
		t.Fatalf("stdout should carry neo's answer: %q", r.stdout)
	}
	want := "neomcps: API keys can't do this. Use the app. (HTTP 403, api_key_not_allowed)\n" +
		"This call works only in the app, in a browser: API keys and neomcps sign-ins cannot make it.\n" +
		"Request ID: req-7\n"
	if r.stderr != want {
		t.Fatalf("stderr = %q, want %q", r.stderr, want)
	}
}

func TestAPIMissingPermissionWithAnAPIKey(t *testing.T) {
	body := `{"code":7,"message":"You don't have access to this.","details":[{"@type":"type.googleapis.com/neo.v1.Refusal","reason":"missing_permission","message":"You don't have access to this.","actionLabel":"","actionPath":"","params":{"permission":"domain.build","permission_label":"Run builds (uses the plan's builds)","org":"Wrenslot"}}]}`
	srv := newFakeNeo(t, jsonAnswer(403, body))
	r := signedIn(srv).run(t, "api", "POST", "/v1/builds", "-f", "domainId=d1")
	want := "The call needs the permission domain.build (Run builds (uses the plan's builds)). An API key has the " +
		"permissions it was created with; to sign in with this one instead: neomcps login --scopes domain.build\n"
	if r.code != 1 || !strings.Contains(r.stderr, want) {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
}

func TestAPICredentialPaused(t *testing.T) {
	body := `{"code":7,"message":"This connection is paused by your organization's policy.","details":[{"@type":"type.googleapis.com/neo.v1.Refusal","reason":"credential_paused","message":"This connection is paused by your organization's policy.","actionLabel":"","actionPath":"","params":{}}]}`
	srv := newFakeNeo(t, jsonAnswer(403, body))
	r := signedIn(srv).run(t, "api", "GET", "/v1/access/current")
	if r.code != 1 || !strings.Contains(r.stderr, "The credential is paused, not ended") || srv.count() != 1 {
		t.Fatalf("code %d, stderr %q, requests %d", r.code, r.stderr, srv.count())
	}
}

func TestAPIPlanRefusalLinksToTheApp(t *testing.T) {
	body := `{"code":9,"message":"Your plan has 1 domain.","details":[{"@type":"type.googleapis.com/neo.v1.Refusal","reason":"plan_limit","message":"Your plan has 1 domain.","actionLabel":"See plans","actionPath":"/o/wrenslot/settings/billing?plan=pro","params":{}}]}`
	srv := newFakeNeo(t, jsonAnswer(409, body))
	r := signedIn(srv).run(t, "api", "POST", "/v1/orgs/wrenslot/workspaces", "-f", "host=shop.wrenslot.test")
	if r.code != 1 || !strings.Contains(r.stderr, "See plans: "+srv.URL+"/o/wrenslot/settings/billing?plan=pro\n") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
}

func TestAPIRateLimitShowsRetry(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(429, `{"code":8,"message":"Too many requests.","details":[]}`, "Retry-After", "30"))
	r := signedIn(srv).run(t, "api", "POST", "/v1/scans", "-f", "url=https://wrenslot.test")
	if r.code != 1 || !strings.Contains(r.stderr, "(HTTP 429, resource_exhausted)") || !strings.Contains(r.stderr, "Try again in 30s.") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
}

func TestAPIUnauthorizedNamesTheCredential(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(401, `{"code":16,"message":"the credential was not accepted","details":[]}`))
	r := signedIn(srv).run(t, "api", "GET", "/v1/orgs/wrenslot")
	if r.code != 1 || !strings.Contains(r.stderr, "The credential from NEOMCPS_API_KEY was not accepted") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	if strings.Contains(r.stderr+r.stdout, testKey) {
		t.Fatal("the key was printed")
	}
}

func TestNoCredentials(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(200, `{}`))
	in := invocation{env: map[string]string{auth.EnvHost: srv.URL}}
	for _, args := range [][]string{{"api", "GET", "/v1/info"}, {"org", "view", "wrenslot"}, {"scan", "wrenslot.test"}} {
		r := in.run(t, args...)
		if r.code != ExitNoCredentials {
			t.Fatalf("%v: code = %d, want %d", args, r.code, ExitNoCredentials)
		}
		for _, want := range []string{"set NEOMCPS_API_KEY", "run `neomcps login`"} {
			if !strings.Contains(r.stderr, want) {
				t.Errorf("%v: stderr %q does not mention %q", args, r.stderr, want)
			}
		}
	}
	if srv.count() != 0 {
		t.Fatal("a request was sent without credentials")
	}
}

func TestMalformedKeyIsNotSentOrPrinted(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(200, `{}`))
	in := invocation{env: map[string]string{auth.EnvHost: srv.URL, auth.EnvAPIKey: "sk-wrenslot-1234"}}
	r := in.run(t, "api", "GET", "/v1/info")
	if r.code != 1 || !strings.Contains(r.stderr, "neo_pat_") || strings.Contains(r.stderr, "sk-wrenslot-1234") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	if srv.count() != 0 {
		t.Fatal("a malformed key was sent")
	}
}

func TestHostSelection(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(200, `{"version":"x"}`))
	in := invocation{env: map[string]string{auth.EnvHost: "http://wrenslot.test", auth.EnvAPIKey: testKey}}

	// The environment's host is plain http on another machine: refused before anything is sent.
	if r := in.run(t, "api", "GET", "/v1/info"); r.code != 1 || !strings.Contains(r.stderr, "use https") {
		t.Fatalf("http host: code %d, stderr %q", r.code, r.stderr)
	}
	// --host wins over NEOMCPS_HOST.
	if r := in.run(t, "--host", srv.URL, "api", "GET", "/v1/info"); r.code != 0 || srv.count() != 1 {
		t.Fatalf("--host: code %d, stderr %q", r.code, r.stderr)
	}
}

func TestAPIRefusesAURLPath(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(200, `{}`))
	r := signedIn(srv).run(t, "api", "GET", "https://wrenslot.test/v1/info")
	if r.code != 1 || !strings.Contains(r.stderr, "choose the server with --host") || srv.count() != 0 {
		t.Fatalf("code %d, stderr %q, requests %d", r.code, r.stderr, srv.count())
	}
}

func TestAPIUsageErrors(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(200, `{}`))
	in := signedIn(srv)
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"api", "GET"}, "accepts 2 arg(s)"},
		{[]string{"api", "GE T", "/v1/info"}, "is not an HTTP method"},
		{[]string{"api", "POST", "/v1/builds", "-F", "novalue"}, "use key=value"},
		{[]string{"api", "POST", "/v1/builds", "-f", "a=1", "-f", "a=2"}, "is given twice"},
		{[]string{"api", "GET", "/v1/info", "-F", "x=null"}, "null cannot be sent in a query string"},
		{[]string{"api", "GET", "/v1/info", "--nope"}, "unknown flag"},
	}
	for _, tc := range cases {
		r := in.run(t, tc.args...)
		if r.code != 1 || !strings.Contains(r.stderr, tc.want) || !strings.Contains(r.stderr, "Run 'neomcps api --help' for usage.") {
			t.Errorf("%v: code %d, stderr %q, want %q", tc.args, r.code, r.stderr, tc.want)
		}
	}
	if srv.count() != 0 {
		t.Fatal("a usage error sent a request")
	}
}

func TestAPIPrintsNonJSONAnswers(t *testing.T) {
	srv := newFakeNeo(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "upstream unavailable")
	})
	r := signedIn(srv).run(t, "api", "GET", "/v1/info")
	if r.code != 1 || r.stdout != "upstream unavailable\n" || r.stderr != "neomcps: Bad gateway (HTTP 502)\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

const orgJSON = `{"id":"0193f0c2-0000-7000-8000-000000000001","slug":"wrenslot","name":"Wrenslot","kind":"team","status":"active","createdVia":"claim","planId":"pro","planName":"Pro","ownerAttentionSince":null,"deletedAt":null,"purgeAfter":null,"createdAt":"2026-12-01T10:30:00Z","membersCount":3,"domainsCount":2,"pendingOwnershipTransfer":null}`

func TestOrgView(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(200, orgJSON))
	r := signedIn(srv).run(t, "org", "view", "wrenslot")
	if r.code != 0 {
		t.Fatalf("code %d, stderr %s", r.code, r.stderr)
	}
	want := "Name:     Wrenslot\n" +
		"Slug:     wrenslot\n" +
		"ID:       0193f0c2-0000-7000-8000-000000000001\n" +
		"Status:   active\n" +
		"Plan:     Pro\n" +
		"Members:  3\n" +
		"Domains:  2\n" +
		"Created:  2026-12-01 10:30 UTC\n" +
		"App:      " + srv.URL + "/o/wrenslot\n"
	if r.stdout != want {
		t.Fatalf("stdout =\n%s\nwant\n%s", r.stdout, want)
	}
	if got := srv.only(t); got.method != "GET" || got.path != "/v1/orgs/wrenslot" || got.auth != "Bearer "+testKey {
		t.Fatalf("request = %+v", got)
	}
}

func TestOrgViewJSON(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(200, orgJSON))
	r := signedIn(srv).run(t, "orgs", "view", "wrenslot", "--json")
	if r.code != 0 || !strings.HasPrefix(r.stdout, "{\n  \"id\": \"0193f0c2-0000-7000-8000-000000000001\",\n  \"slug\": \"wrenslot\",") {
		t.Fatalf("code %d, stdout %q", r.code, r.stdout)
	}
	if !strings.Contains(r.stdout, "\"pendingOwnershipTransfer\": null") {
		t.Fatal("--json should print neo's answer whole")
	}
}

func TestOrgViewNotFound(t *testing.T) {
	srv := newFakeNeo(t, jsonAnswer(404, `{"code":5,"message":"not found","details":[]}`))
	r := signedIn(srv).run(t, "org", "view", "fern/stat")
	if r.code != 1 || r.stdout != "" || r.stderr != "neomcps: not found (HTTP 404, not_found)\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if got := srv.only(t); got.rawPath != "/v1/orgs/fern%2Fstat" {
		t.Fatalf("the slug was not escaped: %q", got.rawPath)
	}
}
