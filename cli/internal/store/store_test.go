package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// The example of spec/credentials.md, with keys and a table neomcps does not know, comments and a multi-line array.
const specConfig = `# Written by neomcps. Tokens are not in this file.
current = "wrenslot"
theme = 'plain' # a key another version wrote

[profiles.wrenslot]
host = "https://app.neomcps.com"
org_id = "0193f6a2-6c1e-7c3a-9a41-2f0e6b7d5c11"
org_slug = "wrenslot"
org_name = "Wrenslot"
account = "Ana Garc\u00eda"
grant_id = "0193f6a2-9b40-7e55-8a1d-41c2d9e07f3a"
client_id = "https://app.neomcps.com/oauth/clients/cli.json"
audience = "api"
scopes = [
  "org.read",     # read the organization
  "domain.read",
  "domain.insights.read",
]
all_domains = false
domains = ["shop.wrenslot.test"]
default_domain = "shop.wrenslot.test"
expires_at = "2027-03-23T10:00:00Z"
storage = "keychain"
note = "kept"
retries = 3

[profiles."wrenslot@localhost:24080"]
host = "http://localhost:24080"
org_id = "0193f6a2-0000-7000-8000-000000000002"
org_slug = "wrenslot"
all_domains = true
expires_at = 2027-01-01T00:00:00Z
storage = "file"

[plugins.fernstat]
ratio = 0.5
enabled = true
`

func TestConfigReadsTheSpecExample(t *testing.T) {
	d := NewDir(t.TempDir())
	if err := os.WriteFile(d.File(ConfigFile), []byte(specConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := d.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.Current() != "wrenslot" || !slices.Equal(c.Names(), []string{"wrenslot", "wrenslot@localhost:24080"}) {
		t.Fatalf("current %q, names %v", c.Current(), c.Names())
	}
	p, ok := c.Profile("wrenslot")
	if !ok {
		t.Fatal("no profile wrenslot")
	}
	want := Profile{
		Name: "wrenslot", Host: "https://app.neomcps.com", OrgID: "0193f6a2-6c1e-7c3a-9a41-2f0e6b7d5c11",
		OrgSlug: "wrenslot", OrgName: "Wrenslot", Account: "Ana García", GrantID: "0193f6a2-9b40-7e55-8a1d-41c2d9e07f3a",
		ClientID: "https://app.neomcps.com/oauth/clients/cli.json", Audience: "api",
		Scopes:  []string{"org.read", "domain.read", "domain.insights.read"},
		Domains: []string{"shop.wrenslot.test"}, DefaultDomain: "shop.wrenslot.test",
		ExpiresAt: time.Date(2027, 3, 23, 10, 0, 0, 0, time.UTC), Storage: StorageKeychain,
	}
	if fmt.Sprintf("%+v", p) != fmt.Sprintf("%+v", want) {
		t.Fatalf("profile =\n%+v\nwant\n%+v", p, want)
	}
	if p.Item() != "https://app.neomcps.com 0193f6a2-6c1e-7c3a-9a41-2f0e6b7d5c11" {
		t.Fatalf("item = %q", p.Item())
	}
	local, _ := c.Profile("wrenslot@localhost:24080")
	if !local.AllDomains || local.Storage != StorageFile || local.ExpiresAt.Year() != 2027 {
		t.Fatalf("local profile = %+v", local)
	}
}

func TestConfigKeepsUnknownKeys(t *testing.T) {
	d := NewDir(t.TempDir())
	if err := os.WriteFile(d.File(ConfigFile), []byte(specConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := d.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	p, _ := c.Profile("wrenslot")
	p.Scopes = append(p.Scopes, "domain.build")
	c.SetProfile(p)
	c.DeleteProfile("wrenslot@localhost:24080")
	c.SetProfile(Profile{Name: "fernstat", Host: "https://app.neomcps.com", OrgID: "o2", Storage: StorageFile})
	c.SetCurrent("fernstat")
	if err := d.SaveConfig(c); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(d.File(ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{
		"# Written by neomcps. Tokens are not in this file.\ncurrent = \"fernstat\"\ntheme = \"plain\"\n",
		"[profiles.wrenslot]\nhost = \"https://app.neomcps.com\"\n",
		`scopes = ["org.read", "domain.read", "domain.insights.read", "domain.build"]`,
		"storage = \"keychain\"\nnote = \"kept\"\nretries = 3\n",
		"[profiles.fernstat]\nhost = ",
		"[plugins.fernstat]\nratio = 0.5\nenabled = true\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("config.toml lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "localhost:24080") {
		t.Errorf("the deleted profile is still there:\n%s", got)
	}
	again, err := d.LoadConfig()
	if err != nil {
		t.Fatalf("reading the written file: %v\n%s", err, got)
	}
	if p, _ := again.Profile("wrenslot"); len(p.Scopes) != 4 || p.ExpiresAt.IsZero() {
		t.Fatalf("round trip: %+v", p)
	}
	if fi, _ := os.Stat(d.File(ConfigFile)); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode().Perm())
	}
	if leftovers, _ := filepath.Glob(filepath.Join(d.Path(), ".*")); len(leftovers) != 0 {
		t.Fatalf("temporary files left: %v", leftovers)
	}
}

func TestConfigMissingFileIsEmpty(t *testing.T) {
	c, err := NewDir(filepath.Join(t.TempDir(), "absent")).LoadConfig()
	if err != nil || c.Current() != "" || len(c.Names()) != 0 {
		t.Fatalf("config %+v, err %v", c, err)
	}
}

func TestConfigRefusesWhatItCannotRead(t *testing.T) {
	cases := []struct{ doc, want string }{
		{"current = \"a\"\ncurrent = \"b\"\n", "line 2: key current is defined twice"},
		{"[profiles.a]\n[profiles.a]\n", "line 2: table [profiles.a] is defined twice"},
		{"note = \"\"\"\nlong\n\"\"\"\n", "line 1: multi-line strings are not supported"},
		{"x = {a = 1}\n", "line 1: inline tables are not supported"},
		{"[[profiles]]\n", "line 1: arrays of tables"},
		{"current = wrenslot\n", `line 1: "wrenslot" is not a TOML value`},
		{"current = \"open\n", "line 1: the string is not closed"},
		{"scopes = [\"a\",\n\"b\"\n", "line 3: the array is not closed"},
		{"scopes = [\"a\" \"b\"]\n", "line 1: expected , or ]"},
		{"current = 1\n", "current is not a string"},
		{"[profiles.a]\nscopes = \"org.read\"\n", "profiles.a.scopes is not a list of strings"},
		{"[profiles.a]\nexpires_at = \"soon\"\n", "profiles.a.expires_at"},
		{"current = \"a\" trailing\n", "line 1: unexpected 't' after the value"},
	}
	for _, tc := range cases {
		d := NewDir(t.TempDir())
		if err := os.WriteFile(d.File(ConfigFile), []byte(tc.doc), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := d.LoadConfig()
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), ConfigFile) {
			t.Errorf("%q: err = %v, want %q", tc.doc, err, tc.want)
		}
	}
}

func TestTOMLValues(t *testing.T) {
	doc := "a = \"tab\\there \\\"q\\\" \\u00e9\"\nb = 'C:\\path'\nc = -17\nd = 0x1F\ne = 1_000\nf = 6.5e-1\ng = inf\n" +
		"h = [[1, 2], [\"x\"]]\ni.j = true\n\"k l\" = []\n"
	root, err := parseTOML([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"a": `"tab\there \"q\" é"`, "b": `"C:\\path"`, "c": "-17", "d": "31", "e": "1000", "f": "0.65", "g": "inf",
		"h": `[[1, 2], ["x"]]`, "k l": "[]",
	}
	for k, w := range want {
		v, ok := root.get(k)
		if !ok || encodeValue(v) != w {
			t.Errorf("%s = %v (%s), want %s", k, v, encodeValue(v), w)
		}
	}
	out := string(encodeTOML(root, ""))
	if !strings.Contains(out, "\"k l\" = []\n") || !strings.Contains(out, "\n[i]\nj = true\n") {
		t.Fatalf("encoded:\n%s", out)
	}
	if _, err := parseTOML([]byte(out)); err != nil {
		t.Fatalf("the encoded document does not read back: %v\n%s", err, out)
	}
	if formatFloat(5) != "5.0" {
		t.Fatalf("formatFloat(5) = %q", formatFloat(5))
	}
}

func TestFileStore(t *testing.T) {
	d := NewDir(filepath.Join(t.TempDir(), "neomcps"))
	s, err := d.Tokens(StorageFile)
	if err != nil {
		t.Fatal(err)
	}
	item := Item("https://app.neomcps.com", "o1")
	if _, err := s.Get(item); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty store: %v", err)
	}
	tok := Tokens{AccessToken: "neo_oat_a", RefreshToken: "neo_ort_a", TokenType: "Bearer",
		ExpiresAt: time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)}
	if err := s.Set(item, tok); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(Item("http://localhost:24080", "o2"), tok); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(item)
	if err != nil || got != tok {
		t.Fatalf("got %#v, %v", got, err)
	}
	b, _ := os.ReadFile(d.File(CredentialsFile))
	for _, want := range []string{`"version": 1`, `"https://app.neomcps.com o1": {`, `"access_token": "neo_oat_a"`,
		`"expires_at": "2026-12-24T11:00:00Z"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("credentials.json lacks %s:\n%s", want, b)
		}
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(d.File(CredentialsFile)); fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v", fi.Mode().Perm())
		}
		if fi, _ := os.Stat(d.Path()); fi.Mode().Perm() != 0o700 {
			t.Fatalf("directory mode = %v", fi.Mode().Perm())
		}
	}
	if err := s.Delete(item); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(item); err != nil {
		t.Fatalf("deleting twice: %v", err)
	}
	if _, err := s.Get(item); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
	if _, err := s.Get(Item("http://localhost:24080", "o2")); err != nil {
		t.Fatalf("the other item: %v", err)
	}
}

func TestFileStoreRefusesAReadableFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes do not apply")
	}
	d := NewDir(t.TempDir())
	if err := os.WriteFile(d.File(CredentialsFile), []byte(`{"version":1,"items":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, _ := d.Tokens(StorageFile)
	_, err := s.Get("x")
	if err == nil || !strings.Contains(err.Error(), "can be read by other users (mode 0644): run chmod 600") {
		t.Fatalf("err = %v", err)
	}
	if err := s.Set("x", Tokens{}); err == nil {
		t.Fatal("Set wrote into a readable file")
	}
}

func TestKeychainStore(t *testing.T) {
	keyring.MockInit()
	s, err := NewDir(t.TempDir()).Tokens(StorageKeychain)
	if err != nil {
		t.Fatal(err)
	}
	item := Item("https://app.neomcps.com", "o1")
	tok := Tokens{AccessToken: "neo_oat_k", RefreshToken: "neo_ort_k", TokenType: "Bearer", ExpiresAt: time.Unix(1e9, 0).UTC()}
	if err := s.Set(item, tok); err != nil {
		t.Fatal(err)
	}
	raw, err := keyring.Get(KeychainService, item)
	if err != nil || !strings.Contains(raw, `"refresh_token":"neo_ort_k"`) {
		t.Fatalf("keychain item = %q, %v", raw, err)
	}
	if got, err := s.Get(item); err != nil || got != tok {
		t.Fatalf("got %#v, %v", got, err)
	}
	if err := s.Delete(item); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(item); err != nil {
		t.Fatalf("deleting twice: %v", err)
	}
	if _, err := s.Get(item); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}

	keyring.MockInitWithError(errors.New("no secret service on this bus"))
	if err := s.Set(item, tok); err == nil || !strings.Contains(err.Error(), "system keychain") {
		t.Fatalf("unavailable keychain: %v", err)
	}
	keyring.MockInit()
}

func TestTokensNeverPrintTheSecrets(t *testing.T) {
	tok := Tokens{AccessToken: "neo_oat_secret", RefreshToken: "neo_ort_secret", ExpiresAt: time.Unix(0, 0)}
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		if s := fmt.Sprintf(f, tok); strings.Contains(s, "secret") {
			t.Errorf("%s shows a token: %s", f, s)
		}
	}
}

func TestUnknownStorage(t *testing.T) {
	for _, s := range []string{"", "vault"} {
		if _, err := NewDir(t.TempDir()).Tokens(s); err == nil {
			t.Errorf("storage %q was accepted", s)
		}
	}
}

func TestFindDir(t *testing.T) {
	home := func() (string, error) { return "/home/ana", nil }
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	d, err := FindDir(getenv, home)
	if err != nil || d.Path() != filepath.Join("/home/ana", ".config", "neomcps") {
		t.Fatalf("default = %q, %v", d.Path(), err)
	}
	abs := filepath.Join(t.TempDir(), "xdg")
	env[EnvConfigHome] = abs
	if d, _ := FindDir(getenv, home); d.Path() != filepath.Join(abs, "neomcps") {
		t.Fatalf("XDG = %q", d.Path())
	}
	env[EnvConfigHome] = "relative/xdg"
	if d, _ := FindDir(getenv, home); d.Path() != filepath.Join("/home/ana", ".config", "neomcps") {
		t.Fatalf("a relative XDG_CONFIG_HOME is ignored: %q", d.Path())
	}
	if _, err := FindDir(func(string) string { return "" }, func() (string, error) { return "", errors.New("no home") }); err == nil {
		t.Fatal("no home directory was accepted")
	}
}

func TestLockIsExclusive(t *testing.T) {
	d := NewDir(filepath.Join(t.TempDir(), "neomcps"))
	unlock, err := d.Lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := d.Lock(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a second holder got the lock: %v", err)
	}
	unlock()

	var mu sync.Mutex
	inside, most := 0, 0
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			unlock, err := d.Lock(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			inside++
			most = max(most, inside)
			mu.Unlock()
			time.Sleep(5 * time.Millisecond)
			mu.Lock()
			inside--
			mu.Unlock()
			unlock()
		})
	}
	wg.Wait()
	if most != 1 {
		t.Fatalf("%d holders at once", most)
	}
}
