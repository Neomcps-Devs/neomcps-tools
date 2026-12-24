package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/neotest"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/store"
)

// signIn signs in to srv in the browser and saves the profile in dir as the current one, as `neomcps login` does.
func signIn(t *testing.T, srv *neotest.Server, dir store.Dir, storage string) store.Profile {
	t.Helper()
	m := discover(t, srv.URL)
	r, err := newTestClient().Login(context.Background(), m, LoginOptions{
		OpenBrowser: func(u string) error { return follow(t, u) },
	})
	if err != nil {
		t.Fatal(err)
	}
	host, _ := ParseHost(srv.URL)
	p := store.Profile{
		Name: ProfileName(neotest.OrgSlug, host), Host: host.String(), OrgID: neotest.OrgID,
		OrgSlug: neotest.OrgSlug, OrgName: neotest.OrgName, ClientID: m.ClientID, Audience: "api",
		Scopes: r.Scopes, Storage: storage,
	}
	tokens, err := dir.Tokens(storage)
	if err != nil {
		t.Fatal(err)
	}
	if err := tokens.Set(p.Item(), r.Tokens); err != nil {
		t.Fatal(err)
	}
	cfg, err := dir.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.SetProfile(p)
	cfg.SetCurrent(p.Name)
	if err := dir.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	return p
}

func stored(t *testing.T, dir store.Dir, p store.Profile) store.Tokens {
	t.Helper()
	tokens, _ := dir.Tokens(p.Storage)
	tok, err := tokens.Get(p.Item())
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// expireSoon makes the stored access token one that works for 30 more seconds, as if most of its hour had passed.
func expireSoon(t *testing.T, dir store.Dir, p store.Profile) store.Tokens {
	t.Helper()
	tokens, _ := dir.Tokens(p.Storage)
	tok := stored(t, dir, p)
	tok.ExpiresAt = time.Now().Add(30 * time.Second)
	if err := tokens.Set(p.Item(), tok); err != nil {
		t.Fatal(err)
	}
	return tok
}

func session(t *testing.T, dir store.Dir, p store.Profile) *Session {
	t.Helper()
	host, _ := ParseHost(p.Host)
	tokens, _ := dir.Tokens(p.Storage)
	return NewSession(p, host, dir, tokens, newTestClient())
}

func TestSessionUsesTheStoredToken(t *testing.T) {
	srv := neotest.New(t)
	dir := store.NewDir(t.TempDir())
	p := signIn(t, srv, dir, store.StorageFile)
	want := stored(t, dir, p)
	tok, err := session(t, dir, p).Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tok.Value != want.AccessToken || tok.Authorization() != "Bearer "+want.AccessToken ||
		!tok.Expiry.Equal(want.ExpiresAt) || tok.Source != "profile "+p.Name || srv.Refreshes() != 0 {
		t.Fatalf("token %v, refreshes %d", tok, srv.Refreshes())
	}
}

func TestSessionRefreshesATokenAboutToExpire(t *testing.T) {
	srv := neotest.New(t)
	dir := store.NewDir(t.TempDir())
	p := signIn(t, srv, dir, store.StorageFile)
	old := expireSoon(t, dir, p)
	tok, err := session(t, dir, p).Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	now := stored(t, dir, p)
	if srv.Refreshes() != 1 || tok.Value != now.AccessToken || now.AccessToken == old.AccessToken ||
		now.RefreshToken == old.RefreshToken {
		t.Fatalf("refreshes %d; token %v; stored %v, before %v", srv.Refreshes(), tok, now, old)
	}
	form := srv.TokenForms()[len(srv.TokenForms())-1]
	if form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != old.RefreshToken ||
		form.Get("client_id") != srv.ClientID() {
		t.Fatalf("refresh form = %v", form)
	}
}

func TestSessionRenewsARejectedToken(t *testing.T) {
	srv := neotest.New(t)
	dir := store.NewDir(t.TempDir())
	p := signIn(t, srv, dir, store.StorageFile)
	s := session(t, dir, p)
	first, _ := s.Token(context.Background())
	srv.ExpireAccessTokens()
	tok, err := s.Refresh(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	if tok.Value == first.Value || tok.Value != stored(t, dir, p).AccessToken || srv.Refreshes() != 1 {
		t.Fatalf("token %v after %v", tok, first)
	}
}

func TestSessionUsesThePairAnotherProcessRefreshed(t *testing.T) {
	srv := neotest.New(t)
	dir := store.NewDir(t.TempDir())
	p := signIn(t, srv, dir, store.StorageFile)
	s := session(t, dir, p)
	first, _ := s.Token(context.Background())
	// Another process refreshed while this one's request was in flight.
	other := session(t, dir, p)
	if _, err := other.Refresh(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	tok, err := s.Refresh(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	if srv.Refreshes() != 1 || tok.Value != stored(t, dir, p).AccessToken {
		t.Fatalf("refreshes %d, token %v", srv.Refreshes(), tok)
	}
	if _, _, reused := srv.Grants(); reused {
		t.Fatal("a spent refresh token was presented again")
	}
}

func TestSessionEndsWithTheGrant(t *testing.T) {
	srv := neotest.New(t)
	dir := store.NewDir(t.TempDir())
	p := signIn(t, srv, dir, store.StorageFile)
	s := session(t, dir, p)
	first, _ := s.Token(context.Background())
	srv.RevokeAll()
	_, err := s.Refresh(context.Background(), first)
	var ended *SignInEndedError
	if !errors.As(err, &ended) || !errors.Is(err, ErrNoCredentials) || ended.Profile != p.Name ||
		!strings.HasPrefix(ended.Login, "neomcps login --org wrenslot --host http://127.0.0.1:") {
		t.Fatalf("err = %v", err)
	}
	tokens, _ := dir.Tokens(p.Storage)
	if _, err := tokens.Get(p.Item()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the tokens of an ended sign-in are kept: %v", err)
	}
	cfg, _ := dir.LoadConfig()
	if _, ok := cfg.Profile(p.Name); !ok {
		t.Fatal("the profile was deleted")
	}
	if _, err := s.Token(context.Background()); !errors.As(err, &ended) {
		t.Fatalf("after the end: %v", err)
	}
}

func TestSessionInTheKeychain(t *testing.T) {
	keyring.MockInit()
	srv := neotest.New(t)
	dir := store.NewDir(t.TempDir())
	p := signIn(t, srv, dir, store.StorageKeychain)
	if _, err := os.Stat(dir.File(store.CredentialsFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("keychain storage wrote %s: %v", store.CredentialsFile, err)
	}
	s := session(t, dir, p)
	first, _ := s.Token(context.Background())
	srv.ExpireAccessTokens()
	tok, err := s.Refresh(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := keyring.Get(store.KeychainService, p.Item())
	if err != nil || !strings.Contains(raw, tok.Value) {
		t.Fatalf("keychain item: %v", err)
	}
}

func TestSessionRefreshesOnceWithinAProcess(t *testing.T) {
	srv := neotest.New(t)
	srv.RefreshDelay = 50 * time.Millisecond
	dir := store.NewDir(t.TempDir())
	p := signIn(t, srv, dir, store.StorageFile)
	expireSoon(t, dir, p)
	s := session(t, dir, p)
	var wg sync.WaitGroup
	values := make([]string, 8)
	for i := range values {
		wg.Go(func() {
			tok, err := s.Token(context.Background())
			if err != nil {
				t.Error(err)
			}
			values[i] = tok.Value
		})
	}
	wg.Wait()
	if srv.Refreshes() != 1 || values[0] == "" || slices.ContainsFunc(values, func(v string) bool { return v != values[0] }) {
		t.Fatalf("refreshes %d, tokens %q", srv.Refreshes(), values)
	}
}

// envHelper makes the test binary a neomcps process that reads the current profile's token and prints it.
const envHelper = "NEOMCPS_TEST_HELPER_DIR"

func TestHelperProcess(t *testing.T) {
	path := os.Getenv(envHelper)
	if path == "" {
		t.Skip("run by TestRefreshHasOneOwnerAcrossProcesses")
	}
	r := Resolver{Getenv: func(string) string { return "" }, Dir: store.NewDir(path), OAuth: newTestClient()}
	c, err := r.Resolve(Selection{})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := c.Provider.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("token " + tok.Value)
}

func TestRefreshHasOneOwnerAcrossProcesses(t *testing.T) {
	srv := neotest.New(t)
	srv.RefreshDelay = 300 * time.Millisecond
	dir := store.NewDir(t.TempDir())
	expireSoon(t, dir, signIn(t, srv, dir, store.StorageFile))
	const n = 6
	var wg sync.WaitGroup
	out := make([]string, n)
	for i := range n {
		wg.Go(func() {
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "-test.count=1")
			cmd.Env = append(os.Environ(), envHelper+"="+dir.Path())
			b, err := cmd.CombinedOutput()
			if err != nil {
				t.Errorf("process %d: %v\n%s", i, err, b)
			}
			for line := range strings.Lines(string(b)) {
				if v, ok := strings.CutPrefix(strings.TrimSpace(line), "token "); ok {
					out[i] = v
				}
			}
		})
	}
	wg.Wait()
	live, revoked, reused := srv.Grants()
	if srv.Refreshes() != 1 || reused || len(live) != 1 || len(revoked) != 0 {
		t.Fatalf("refreshes %d, reused %v, grants live %v revoked %v", srv.Refreshes(), reused, live, revoked)
	}
	if out[0] == "" || slices.ContainsFunc(out, func(v string) bool { return v != out[0] }) {
		t.Fatalf("the processes got %q", out)
	}
}
