package commands

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/neotest"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/store"
)

// neo is a synthetic neo and an invocation that talks to it, with a configuration directory of its own and an empty
// keychain.
func neo(t *testing.T) (*neotest.Server, invocation, store.Dir) {
	t.Helper()
	keyring.MockInit()
	srv := neotest.New(t)
	config := t.TempDir()
	in := invocation{env: map[string]string{auth.EnvHost: srv.URL, store.EnvConfigHome: config}}
	return srv, in, store.NewDir(config + "/neomcps")
}

func mustRun(t *testing.T, in invocation, args ...string) result {
	t.Helper()
	r := in.run(t, args...)
	if r.code != 0 {
		t.Fatalf("%v: code %d\nstdout %s\nstderr %s", args, r.code, r.stdout, r.stderr)
	}
	return r
}

func profileName(srv *neotest.Server) string {
	host, _ := auth.ParseHost(srv.URL)
	return auth.ProfileName(neotest.OrgSlug, host)
}

func TestLoginInTheBrowser(t *testing.T) {
	srv, in, dir := neo(t)
	r := mustRun(t, in, "login")
	name := profileName(srv)
	want := "Signed in as ana@wrenslot.test. Organization: Wrenslot. Domains: 2. Access: read and change. Expires in 90 days.\n" +
		"Saved as the profile " + name + "; the tokens are in the system keychain.\n"
	if r.stdout != want {
		t.Fatalf("stdout =\n%s\nwant\n%s", r.stdout, want)
	}
	if !strings.Contains(r.stderr, "Opening your browser to sign in to "+srv.URL) {
		t.Fatalf("stderr = %q", r.stderr)
	}

	// Every permission neo offers is asked for; the consent screen chooses.
	all := slices.Sorted(slices.Values(neotest.Scopes))
	if q := srv.AuthorizeRequests()[0]; q.Get("scope") != strings.Join(all, " ") {
		t.Fatalf("scope = %q, want every permission neo offers", q.Get("scope"))
	}
	cfg, err := dir.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := cfg.Profile(name)
	if !ok || cfg.Current() != name {
		t.Fatalf("profiles %v, current %q", cfg.Names(), cfg.Current())
	}
	live, _, _ := srv.Grants()
	if p.Host != srv.URL || p.OrgID != neotest.OrgID || p.OrgSlug != neotest.OrgSlug || p.Account != neotest.AccountEmail ||
		p.ClientID != srv.ClientID() || p.Audience != "api" || !slices.Equal(p.Scopes, all) ||
		p.Storage != store.StorageKeychain || p.AllDomains || len(p.Domains) != 2 || p.DefaultDomain != "" ||
		p.GrantID != live[0] || p.ExpiresAt.Before(time.Now().Add(89*24*time.Hour)) {
		t.Fatalf("profile = %+v", p)
	}
	raw, err := keyring.Get(store.KeychainService, p.Item())
	if err != nil || !strings.Contains(raw, `"refresh_token":"neo_ort_`) {
		t.Fatalf("keychain item: %v", err)
	}
	b, _ := os.ReadFile(dir.File(store.ConfigFile))
	if strings.Contains(string(b), "neo_oat_") || strings.Contains(string(b), "neo_ort_") {
		t.Fatal("config.toml holds a token")
	}
	if _, err := os.Stat(dir.File(store.CredentialsFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("credentials.json was written without --insecure-storage")
	}
}

func TestLoginReadOnlyAsksForNone(t *testing.T) {
	srv, in, _ := neo(t)
	r := mustRun(t, in, "login", "--read-only")
	if q := srv.AuthorizeRequests()[0]; q.Has("scope") {
		t.Fatalf("authorize query = %v, want no scope", q)
	}
	if !strings.Contains(r.stdout, "Access: read only.") {
		t.Fatalf("stdout = %q", r.stdout)
	}
}

// envBrowserHelper makes the test binary the browser command of TestLoginWithTheBrowserVariable.
const envBrowserHelper = "NEOMCPS_TEST_BROWSER"

// TestHelperBrowser is a browser command: it opens the URL, its last argument, where the synthetic neo approves at
// once, and follows the redirect to neomcps's listener.
func TestHelperBrowser(t *testing.T) {
	if os.Getenv(envBrowserHelper) == "" {
		t.Skip("run as NEOMCPS_BROWSER by TestLoginWithTheBrowserVariable")
	}
	args := flag.Args()
	if err := approveInBrowser(args[len(args)-1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Println("approved in the browser command")
	os.Exit(0)
}

func TestLoginWithTheBrowserVariable(t *testing.T) {
	srv, in, _ := neo(t)
	t.Setenv(envBrowserHelper, "1")
	in.defaultBrowser = true
	in.env[auth.EnvSharedBrowser] = "/nonexistent/pedalbrook-browser"
	in.env[auth.EnvBrowser] = "'" + strings.ReplaceAll(os.Args[0], "'", `'\''`) + "' -test.run=^TestHelperBrowser$ --"
	r := mustRun(t, in, "login")
	if !strings.HasPrefix(r.stdout, "Signed in as ana@wrenslot.test.") || len(srv.AuthorizeRequests()) != 1 ||
		!strings.Contains(r.stderr, "approved in the browser command\n") || strings.Contains(r.stderr, "No browser") {
		t.Fatalf("stdout %q\nstderr %q", r.stdout, r.stderr)
	}

	// A command that cannot start: login signs in with a code.
	in.env[auth.EnvBrowser] = "/nonexistent/wrenslot-browser --new-window"
	r = mustRun(t, in, "login")
	if !strings.Contains(r.stderr, "No browser could be opened (NEOMCPS_BROWSER: fork/exec /nonexistent/wrenslot-browser") ||
		!strings.Contains(r.stderr, "\n  "+neotest.UserCode+"\n") || len(srv.AuthorizeRequests()) != 1 {
		t.Fatalf("stderr %q", r.stderr)
	}

	help := mustRun(t, in, "--help").stdout
	for _, want := range []string{"\n  NEOMCPS_BROWSER  the command that opens the sign-in page", "\n  BROWSER          the same"} {
		if !strings.Contains(help, want) {
			t.Errorf("help lacks %q:\n%s", want, help)
		}
	}
}

func TestLoginForAllDomains(t *testing.T) {
	srv, in, dir := neo(t)
	srv.AllDomains = true
	srv.Domains = srv.Domains[:1]
	r := mustRun(t, in, "login")
	if !strings.Contains(r.stdout, " Domains: all. ") {
		t.Fatalf("stdout = %q", r.stdout)
	}
	cfg, _ := dir.LoadConfig()
	p, _ := cfg.Profile(profileName(srv))
	if !p.AllDomains || len(p.Domains) != 0 || p.DefaultDomain != "shop.wrenslot.test" {
		t.Fatalf("profile = %+v", p)
	}
}

func TestLoginWithACode(t *testing.T) {
	srv, in, _ := neo(t)
	srv.DeviceAnswers = []string{"authorization_pending"}
	r := mustRun(t, in, "login", "--device", "--scopes", "domain.read,domain.build", "--org", "wrenslot")
	if !strings.Contains(r.stdout, "Access: read and change.") || !strings.Contains(r.stderr, "\n  "+neotest.UserCode+"\n") {
		t.Fatalf("stdout %q\nstderr %q", r.stdout, r.stderr)
	}
	forms := srv.TokenForms()
	if forms[0].Get("scope") != "domain.build domain.read" || forms[0].Get("org_hint") != "wrenslot" {
		t.Fatalf("device authorization form = %v", forms[0])
	}
	if len(srv.AuthorizeRequests()) != 0 {
		t.Fatal("--device opened the browser")
	}
}

func TestLoginWithoutAKeychain(t *testing.T) {
	srv, in, dir := neo(t)
	keyring.MockInitWithError(errors.New("no secret service"))
	r := in.run(t, "login")
	if r.code != 1 || !strings.Contains(r.stderr, "the sign-in could not be saved: saving to the system keychain: no secret service") ||
		!strings.Contains(r.stderr, "neomcps login --insecure-storage") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	if live, revoked, _ := srv.Grants(); len(live) != 0 || len(revoked) != 1 {
		t.Fatalf("an unsaved sign-in stays connected: live %v", live)
	}

	r = mustRun(t, in, "login", "--insecure-storage")
	if !strings.Contains(r.stdout, "the tokens are in "+dir.File(store.CredentialsFile)+" (--insecure-storage)") {
		t.Fatalf("stdout = %q", r.stdout)
	}
	fi, err := os.Stat(dir.File(store.CredentialsFile))
	if err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("credentials.json: %v %v", fi, err)
	}
	r = mustRun(t, in, "auth", "status")
	if !strings.Contains(r.stdout, "insecure storage: a file, not the system keychain") {
		t.Fatalf("auth status = %q", r.stdout)
	}
}

func TestLoginRefusesWhatNeoDoesNotOffer(t *testing.T) {
	srv, in, _ := neo(t)
	r := in.run(t, "login", "--scopes", "org.read,org.delete")
	if r.code != 1 || !strings.Contains(r.stderr, `neo does not offer the permission "org.delete"; it offers org.read,`) {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	if r := in.run(t, "login", "--scopes", "org.read", "--read-only"); r.code != 1 || !strings.Contains(r.stderr, "give one") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	if len(srv.AuthorizeRequests()) != 0 {
		t.Fatal("a refused login reached the browser")
	}
}

func TestLoginAgainReplacesTheSignIn(t *testing.T) {
	srv, in, dir := neo(t)
	mustRun(t, in, "login")
	mustRun(t, in, "login", "--scopes", "org.read,domain.read,domain.build")
	live, revoked, reused := srv.Grants()
	if len(live) != 1 || len(revoked) != 1 || reused {
		t.Fatalf("grants live %v, revoked %v", live, revoked)
	}
	cfg, _ := dir.LoadConfig()
	p, _ := cfg.Profile(profileName(srv))
	if len(cfg.Names()) != 1 || p.GrantID != live[0] || !slices.Contains(p.Scopes, "domain.build") {
		t.Fatalf("profiles %v, %+v", cfg.Names(), p)
	}
}

func TestAuthStatusAndToken(t *testing.T) {
	srv, in, dir := neo(t)
	mustRun(t, in, "login", "--read-only")
	name := profileName(srv)
	r := mustRun(t, in, "auth", "status")
	for _, want := range []string{
		"Host:          " + srv.URL + "\n",
		"Credential:    the sign-in " + name + ", tokens in the system keychain\n",
		"Signed in as:  ana@wrenslot.test\n",
		"Organization:  Wrenslot (wrenslot)\n",
		"Domains:       shop.wrenslot.test, docs.wrenslot.test\n",
		"Access:        read only\n",
		"Permissions:   org.read, domain.read, domain.insights.read\n",
		"(in 90 days)\n",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("auth status lacks %q:\n%s", want, r.stdout)
		}
	}

	r = mustRun(t, in, "auth", "token")
	tokens, _ := dir.Tokens(store.StorageKeychain)
	cfg, _ := dir.LoadConfig()
	p, _ := cfg.Profile(name)
	stored, _ := tokens.Get(p.Item())
	if r.stdout != stored.AccessToken+"\n" {
		t.Fatalf("auth token = %q", r.stdout)
	}
	r = mustRun(t, in, "auth", "token", "--json")
	var got map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"access_token": stored.AccessToken, "token_type": "Bearer",
		"expires_at": stored.ExpiresAt.UTC().Format(time.RFC3339), "host": srv.URL, "profile": name,
		"org_id": neotest.OrgID, "org_slug": neotest.OrgSlug, "audience": "api",
		"scope": "org.read domain.read domain.insights.read",
	}
	if len(got) != len(want) {
		t.Fatalf("auth token --json = %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}

func TestAuthTokenRenewsAnExpiringToken(t *testing.T) {
	srv, in, dir := neo(t)
	mustRun(t, in, "login")
	cfg, _ := dir.LoadConfig()
	p, _ := cfg.Profile(profileName(srv))
	tokens, _ := dir.Tokens(p.Storage)
	old, _ := tokens.Get(p.Item())
	soon := old
	soon.ExpiresAt = time.Now().Add(30 * time.Second)
	_ = tokens.Set(p.Item(), soon)
	r := mustRun(t, in, "auth", "token")
	now, _ := tokens.Get(p.Item())
	if srv.Refreshes() != 1 || r.stdout != now.AccessToken+"\n" || now.AccessToken == old.AccessToken {
		t.Fatalf("refreshes %d, printed %q", srv.Refreshes(), r.stdout)
	}
}

func TestAuthTokenWithAnAPIKey(t *testing.T) {
	_, in, _ := neo(t)
	in.env[auth.EnvAPIKey] = testKey
	r := in.run(t, "auth", "token")
	if r.code != 1 || !strings.Contains(r.stderr, "NEOMCPS_API_KEY is set and is the credential") ||
		strings.Contains(r.stdout+r.stderr, testKey) {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestEndedSignIn(t *testing.T) {
	srv, in, _ := neo(t)
	mustRun(t, in, "login")
	srv.RevokeAll()
	r := in.run(t, "auth", "status")
	want := "the sign-in " + profileName(srv) + " has ended (disconnected, expired or revoked): run " +
		"`neomcps login --org wrenslot --host " + srv.URL + "`"
	if r.code != ExitNoCredentials || !strings.Contains(r.stderr, want) {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	if r := in.run(t, "domains", "list"); r.code != ExitNoCredentials {
		t.Fatalf("after the end: code %d, stderr %q", r.code, r.stderr)
	}
}

func TestDomainsList(t *testing.T) {
	srv, in, _ := neo(t)
	srv.PageSize = 1
	mustRun(t, in, "login")
	r := mustRun(t, in, "domains", "list")
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "HOST") || !strings.HasPrefix(lines[1], "shop.wrenslot.test  Wrenslot shop") ||
		!strings.HasPrefix(lines[2], "docs.wrenslot.test  Wrenslot docs") {
		t.Fatalf("domains list =\n%s", r.stdout)
	}
	r = mustRun(t, in, "domains", "list", "--json")
	var got struct {
		Domains []map[string]any `json:"domains"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || len(got.Domains) != 2 ||
		got.Domains[1]["host"] != "docs.wrenslot.test" {
		t.Fatalf("domains list --json = %s", r.stdout)
	}
}

func TestMissingPermissionOffersASignIn(t *testing.T) {
	srv, in, _ := neo(t)
	mustRun(t, in, "login", "--read-only")
	r := in.run(t, "builds", "start", "shop.wrenslot.test")
	want := "The sign-in " + profileName(srv) + " does not include domain.build (Run builds). To add it, sign in " +
		"again and approve it:\n  neomcps login --org wrenslot --host " + srv.URL +
		" --scopes org.read,domain.read,domain.insights.read,domain.build\n"
	if r.code != 1 || !strings.Contains(r.stderr, "(HTTP 403, missing_permission)") || !strings.Contains(r.stderr, want) {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	if live, _, _ := srv.Grants(); len(live) != 1 {
		t.Fatal("the refusal changed the grants")
	}

	mustRun(t, in, "login", "--org", "wrenslot", "--scopes", "org.read,domain.read,domain.insights.read,domain.build")
	r = mustRun(t, in, "builds", "start", "shop.wrenslot.test")
	if !strings.HasPrefix(r.stdout, "Build 0193f6a2-b000-7000-8000-000000000001 of shop.wrenslot.test: queued.\n") ||
		!strings.Contains(r.stdout, "Follow it in the app: "+srv.URL+"/o/wrenslot/front/wrenslot-shop\n") {
		t.Fatalf("builds start = %q", r.stdout)
	}
}

func TestBuildsStartNeedsAReachableDomain(t *testing.T) {
	_, in, _ := neo(t)
	mustRun(t, in, "login", "--scopes", "domain.build")
	if r := in.run(t, "builds", "start"); r.code != 1 || !strings.Contains(r.stderr, "name the domain to build") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	if r := in.run(t, "builds", "start", "pedalbrook.test"); r.code != 1 ||
		!strings.Contains(r.stderr, "the credential does not reach the domain pedalbrook.test") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
}

func TestBuildsStartUsesTheDefaultDomain(t *testing.T) {
	srv, in, _ := neo(t)
	srv.Domains = srv.Domains[:1]
	mustRun(t, in, "login", "--scopes", "domain.build")
	r := mustRun(t, in, "builds", "start")
	if !strings.Contains(r.stdout, " of shop.wrenslot.test: queued.") {
		t.Fatalf("builds start = %q", r.stdout)
	}
}

func TestLogout(t *testing.T) {
	srv, in, dir := neo(t)
	mustRun(t, in, "login")
	cfg, _ := dir.LoadConfig()
	p, _ := cfg.Profile(profileName(srv))

	srv.Close()
	r := in.run(t, "logout")
	if r.code != 1 || !strings.Contains(r.stderr, "it is kept, so you can try again") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	if cfg, _ := dir.LoadConfig(); len(cfg.Names()) != 1 {
		t.Fatal("a sign-in neo did not end was deleted")
	}
	if _, err := keyring.Get(store.KeychainService, p.Item()); err != nil {
		t.Fatalf("the tokens were deleted: %v", err)
	}
}

func TestLogoutLocal(t *testing.T) {
	srv, in, dir := neo(t)
	mustRun(t, in, "login")
	cfg, _ := dir.LoadConfig()
	p, _ := cfg.Profile(profileName(srv))

	srv.Close()
	r := mustRun(t, in, "logout", "--local")
	want := "Deleted " + p.Name + " (Wrenslot on " + srv.URL + ") from this machine. Its connection stays live until " +
		"it expires: disconnect it at " + srv.URL + "/account/integrations.\n"
	if r.stdout != want || srv.Revocations() != 0 {
		t.Fatalf("stdout %q, revocations %d", r.stdout, srv.Revocations())
	}
	if _, err := keyring.Get(store.KeychainService, p.Item()); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("keychain: %v", err)
	}
	if cfg, _ := dir.LoadConfig(); len(cfg.Names()) != 0 || cfg.Current() != "" {
		t.Fatalf("profiles %v, current %q", cfg.Names(), cfg.Current())
	}
}

func TestLogoutRevokesAndDeletes(t *testing.T) {
	srv, in, dir := neo(t)
	mustRun(t, in, "login")
	cfg, _ := dir.LoadConfig()
	p, _ := cfg.Profile(profileName(srv))
	r := mustRun(t, in, "logout")
	if r.stdout != "Signed out of "+p.Name+" (Wrenslot on "+srv.URL+").\n" || srv.Revocations() != 1 {
		t.Fatalf("stdout %q, revocations %d", r.stdout, srv.Revocations())
	}
	if live, _, _ := srv.Grants(); len(live) != 0 {
		t.Fatalf("live grants %v", live)
	}
	if _, err := keyring.Get(store.KeychainService, p.Item()); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("keychain: %v", err)
	}
	cfg, _ = dir.LoadConfig()
	if len(cfg.Names()) != 0 || cfg.Current() != "" {
		t.Fatalf("profiles %v, current %q", cfg.Names(), cfg.Current())
	}
	if r := in.run(t, "logout"); r.code != ExitNoCredentials {
		t.Fatalf("logout again: code %d, stderr %q", r.code, r.stderr)
	}
	if r := in.run(t, "logout", "--all"); r.code != 0 || r.stderr != "There are no sign-ins on this machine.\n" {
		t.Fatalf("logout --all: code %d, stderr %q", r.code, r.stderr)
	}
}

// twoHosts signs in to the same organization on two synthetic neos.
func twoHosts(t *testing.T) (a, b *neotest.Server, in invocation) {
	t.Helper()
	a, in, _ = neo(t)
	b = neotest.New(t)
	mustRun(t, in, "login")
	mustRun(t, in, "--host", b.URL, "login")
	return a, b, in
}

func TestOrgListAndUse(t *testing.T) {
	a, b, in := twoHosts(t)
	r := mustRun(t, in, "org", "list")
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "PROFILE") {
		t.Fatalf("org list =\n%s", r.stdout)
	}
	current := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "* ") })
	if current < 0 || !strings.Contains(lines[current], profileName(b)) {
		t.Fatalf("the last sign-in is not selected:\n%s", r.stdout)
	}

	delete(in.env, auth.EnvHost)
	if r := in.run(t, "org", "use", "wrenslot"); r.code != 1 || !strings.Contains(r.stderr, "is signed in on several hosts") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	r = mustRun(t, in, "org", "use", profileName(a))
	if r.stdout != "Using "+profileName(a)+" (Wrenslot on "+a.URL+").\n" {
		t.Fatalf("org use = %q", r.stdout)
	}
	if r := mustRun(t, in, "auth", "status"); !strings.Contains(r.stdout, "Host:          "+a.URL+"\n") {
		t.Fatalf("auth status after org use:\n%s", r.stdout)
	}
	mustRun(t, in, "--host", b.URL, "org", "use", "wrenslot")
	if r := mustRun(t, in, "auth", "status"); !strings.Contains(r.stdout, "Host:          "+b.URL+"\n") {
		t.Fatalf("auth status after org use --host:\n%s", r.stdout)
	}
	if r := in.run(t, "org", "use", "fernstat"); r.code != ExitNoCredentials ||
		!strings.Contains(r.stderr, "run `neomcps login --org fernstat`") {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
}

func TestCredentialPrecedence(t *testing.T) {
	a, b, in := twoHosts(t)
	a.APIKeys = map[string][]string{testKey: {"org.read", "domain.read"}}

	// The selected sign-in is b's; NEOMCPS_HOST names a, where that sign-in does not apply.
	in.env[auth.EnvHost] = a.URL
	r := in.run(t, "auth", "status")
	if r.code != ExitNoCredentials || !strings.Contains(r.stderr, "the sign-in "+profileName(b)+" is for "+b.URL) {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	// --org picks the sign-in of the organization on the selected host.
	if r := mustRun(t, in, "--org", "wrenslot", "auth", "status"); !strings.Contains(r.stdout, "Host:          "+a.URL) {
		t.Fatalf("--org:\n%s", r.stdout)
	}

	// NEOMCPS_API_KEY comes before the selected sign-in, and goes to the host NEOMCPS_HOST names.
	in.env[auth.EnvAPIKey] = testKey
	r = mustRun(t, in, "auth", "status")
	if !strings.Contains(r.stdout, "Credential:    NEOMCPS_API_KEY (an API key)\n") ||
		!strings.Contains(r.stdout, "Host:          "+a.URL+"\n") {
		t.Fatalf("API key:\n%s", r.stdout)
	}
	// --profile comes before NEOMCPS_API_KEY; the host is the profile's when --host and NEOMCPS_HOST are not set.
	delete(in.env, auth.EnvHost)
	r = mustRun(t, in, "--profile", profileName(b), "auth", "status")
	if !strings.Contains(r.stdout, "the sign-in "+profileName(b)) || !strings.Contains(r.stdout, "Host:          "+b.URL) {
		t.Fatalf("--profile:\n%s", r.stdout)
	}
	if r := in.run(t, "--profile", "pedalbrook", "auth", "status"); r.code != ExitNoCredentials ||
		!strings.Contains(r.stderr, "there is no sign-in pedalbrook") {
		t.Fatalf("unknown profile: code %d, stderr %q", r.code, r.stderr)
	}
	if r := in.run(t, "--profile", profileName(b), "--org", "wrenslot", "auth", "status"); r.code != 1 ||
		!strings.Contains(r.stderr, "give one of them") {
		t.Fatalf("both: code %d, stderr %q", r.code, r.stderr)
	}
}
