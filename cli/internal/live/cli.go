package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/api"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/store"
)

// The permission the read-only sign-in is refused: neo never puts it in a preset, and it only reads.
const missingPermission = "org.members.read"

// signIn is a CLI sign-in the suite made, as its checks learn it.
type signIn struct {
	profile, account, orgName string
	// access is what GET /v1/access/current answers for it.
	access *api.CurrentAccess
	// token is one of its access tokens, kept to see neo refuse it once the sign-in ends; never printed.
	token string
	// scopes are the profile's, in the order auth token --json prints them.
	scopes []string
}

var (
	summaryLine = regexp.MustCompile(`^Signed in as (.+)\. Organization: (.+)\. Domains: (all|\d+)\. ` +
		`Access: (read only|read and change)\.(?: Expires in [^.]+\.)?$`)
	savedLine = regexp.MustCompile(`^Saved as the profile (\S+); the tokens are in (.+) \(--insecure-storage\)\.$`)
)

func (s *suite) credentialsFile() string {
	return filepath.Join(s.home, "neomcps", store.CredentialsFile)
}

// browserSignIn signs in in the browser and checks everything a read-only sign-in does: what it reaches, the token
// it gives scripts, a refusal, the SDK on top of it, and signing out.
func (s *suite) browserSignIn() {
	var in *signIn
	signedIn := s.check("cli login", func() (string, error) {
		r, err := s.login("cli login", false)
		var detail string
		in, detail, err = s.signedIn(r, err, false)
		return detail, err
	})
	if !signedIn {
		s.skipAll([]string{"cli api GET /v1/access/current", "cli auth status", "cli org list",
			"cli domains list --json", "cli auth token --json", "cli missing permission", "cli logout"},
			"there is no browser sign-in")
		s.sdkPart(false)
		return
	}
	read := s.check("cli api GET /v1/access/current", func() (string, error) {
		a, err := s.currentAccess(s.env(), "oauth")
		if err != nil {
			return "", err
		}
		in.access = a
		return describe(a), in.matches()
	})
	if read {
		s.check("cli auth status", func() (string, error) {
			credential := "the sign-in " + in.profile + ", tokens in " + s.credentialsFile() +
				" (insecure storage: a file, not the system keychain)"
			return s.status(s.env(), in.access, credential)
		})
		s.check("cli org list", func() (string, error) { return s.orgList(in) })
		s.check("cli domains list --json", func() (string, error) { return s.domains(s.env(), in.access) })
		s.check("cli auth token --json", func() (string, error) { return s.authToken(in) })
		s.check("cli missing permission", func() (string, error) { return s.refused(in) })
	} else {
		s.skipAll([]string{"cli auth status", "cli org list", "cli domains list --json", "cli auth token --json",
			"cli missing permission"}, "GET /v1/access/current did not answer as expected")
	}
	s.sdkPart(true)
	s.check("cli logout", func() (string, error) { return s.logout(in) })
}

// deviceSignIn signs in with a code, then signs out locally only (the grant stays live), then for real.
func (s *suite) deviceSignIn() {
	var in *signIn
	signedIn := s.check("cli login --device", func() (string, error) {
		r, err := s.login("cli login --device", true)
		var detail string
		if in, detail, err = s.signedIn(r, err, true); err != nil {
			return "", err
		}
		if in.access, err = s.currentAccess(s.env(), "oauth"); err != nil {
			return "", err
		}
		if err := in.matches(); err != nil {
			return "", err
		}
		if _, err := s.authToken(in); err != nil {
			return "", err
		}
		return detail, nil
	})
	if !signedIn {
		s.skipAll([]string{"cli logout --local", "cli logout"}, "there is no sign-in with a code")
		return
	}
	var saved files
	s.check("cli logout --local", func() (string, error) {
		var err error
		if saved, err = s.save(); err != nil {
			return "", err
		}
		r := s.neomcps(s.env(), "logout", "--local")
		want := fmt.Sprintf("Deleted %s (%s on %s) from this machine. Its connection stays live until it expires: "+
			"disconnect it at %s/account/integrations.\n", in.profile, in.orgName, s.origin, s.origin)
		if r.code != 0 || r.stdout != want {
			return "", r.fail("logout --local did not say it deleted the sign-in from this machine only")
		}
		if err := s.leaks(r); err != nil {
			return "", err
		}
		if err := s.gone(); err != nil {
			return "", err
		}
		// Nothing was asked of neo: the grant still works.
		if status, err := s.tokenStatus(in.token); err != nil || status != http.StatusOK {
			return "", fmt.Errorf("after logout --local neo answers %d (%v) to the sign-in's access token, not 200: "+
				"the grant was ended at neo", status, err)
		}
		return "deleted from this machine only: neo still accepts its access token", nil
	})
	// Put the sign-in back whenever it was saved, also when that check failed after logout --local deleted it (cleanup
	// signs out of what config.toml lists only), then sign out of it for real, so nothing stays live at neo.
	s.check("cli logout", func() (string, error) {
		if saved != nil {
			if err := s.restore(saved); err != nil {
				return "", err
			}
		}
		return s.logout(in)
	})
}

// withAPIKey runs the read commands with NEOMCPS_API_KEY, in a configuration directory of its own that stays empty.
func (s *suite) withAPIKey() {
	names := []string{"cli api key: api GET /v1/access/current", "cli api key: auth status",
		"cli api key: domains list --json", "cli api key: nothing to sign out"}
	if s.apiKey == "" {
		for _, name := range names {
			s.skip(name, "NEOMCPS_API_KEY is not set")
		}
		return
	}
	env := s.env("XDG_CONFIG_HOME="+filepath.Join(s.tmp, "config-key"), auth.EnvAPIKey+"="+s.apiKey,
		auth.EnvHost+"="+s.origin.String())
	var a *api.CurrentAccess
	if !s.check(names[0], func() (string, error) {
		var err error
		if a, err = s.currentAccess(env, "api_key"); err != nil {
			return "", err
		}
		return describe(a), nil
	}) {
		s.skipAll(names[1:3], "GET /v1/access/current did not answer as expected")
	} else {
		s.check(names[1], func() (string, error) { return s.status(env, a, auth.EnvAPIKey+" (an API key)") })
		s.check(names[2], func() (string, error) { return s.domains(env, a) })
	}
	s.check(names[3], func() (string, error) {
		r := s.neomcps(env, "auth", "token")
		if r.code != 1 || !strings.Contains(r.stderr, "NEOMCPS_API_KEY is set and is the credential") {
			return "", r.fail("auth token did not refuse to print a token for the key")
		}
		for _, run := range []struct {
			args   []string
			code   int
			stderr string
		}{
			{[]string{"org", "list"}, 0, "There are no sign-ins on this machine: run neomcps login.\n"},
			{[]string{"logout"}, 4, "there is no sign-in on this machine"},
			{[]string{"logout", "--all"}, 0, "There are no sign-ins on this machine.\n"},
		} {
			r := s.neomcps(env, run.args...)
			if r.code != run.code || !strings.Contains(r.stderr, run.stderr) || r.stdout != "" {
				return "", r.fail("neomcps %s with the key: want exit status %d and %q", strings.Join(run.args, " "),
					run.code, run.stderr)
			}
			if err := s.leaks(r); err != nil {
				return "", err
			}
		}
		return "auth token refuses to print it, and org list, logout and logout --all find no sign-in", nil
	})
}

// signedIn checks what a successful `neomcps login` printed and saved.
func (s *suite) signedIn(r result, err error, device bool) (*signIn, string, error) {
	if err != nil {
		return nil, "", err
	}
	if r.code != 0 {
		return nil, "", r.fail("login did not sign in")
	}
	if err := s.leaks(r); err != nil {
		return nil, "", err
	}
	out := strings.Split(strings.TrimRight(r.stdout, "\n"), "\n")
	if len(out) != 2 {
		return nil, "", r.fail("login printed %d lines, not the summary and where the sign-in is saved", len(out))
	}
	sum, saved := summaryLine.FindStringSubmatch(out[0]), savedLine.FindStringSubmatch(out[1])
	switch {
	case sum == nil:
		return nil, "", r.fail("login's first line is not the summary")
	case sum[4] != "read only":
		return nil, "", r.fail("the sign-in asked for read-only access and got %s", sum[4])
	case saved == nil || saved[2] != s.credentialsFile():
		return nil, "", r.fail("login did not save the tokens in %s", s.credentialsFile())
	case !device && !strings.Contains(r.stderr, "Opening your browser to sign in to "+s.origin.String()):
		return nil, "", r.fail("login did not open the browser")
	case device && !strings.Contains(r.stderr, "and enter the code:"):
		return nil, "", r.fail("login --device did not show a code")
	}
	if err := s.storedSafely(); err != nil {
		return nil, "", err
	}
	return &signIn{profile: saved[1], account: sum[1], orgName: sum[2]}, out[0], nil
}

// storedSafely checks the sign-in's files: the tokens in credentials.json, readable by this user only, and none in
// config.toml.
func (s *suite) storedSafely() error {
	fi, err := os.Stat(s.credentialsFile())
	if err != nil {
		return fmt.Errorf("the tokens are not in %s: %w", s.credentialsFile(), err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		return fmt.Errorf("%s has mode %o, not 600", s.credentialsFile(), fi.Mode().Perm())
	}
	config := filepath.Join(s.home, "neomcps", store.ConfigFile)
	b, err := os.ReadFile(config)
	if err != nil {
		return err
	}
	if tokenPattern.Match(b) {
		return fmt.Errorf("%s holds a token", config)
	}
	if !strings.Contains(string(b), `storage = "file"`) {
		return fmt.Errorf("%s does not say the tokens are in a file", config)
	}
	return nil
}

// matches checks that the login line and the profile name agree with what neo says the sign-in reaches.
func (in *signIn) matches() error {
	a := in.access
	switch {
	case in.orgName != a.Organization.Name:
		return fmt.Errorf("login said the organization is %q, neo says %q", in.orgName, a.Organization.Name)
	case in.account != accountOf(a):
		return fmt.Errorf("login said it signed in as %q, neo says %q", in.account, accountOf(a))
	case !strings.HasPrefix(in.profile, a.Organization.Slug+"@"):
		return fmt.Errorf("the profile %s is not named after the organization %s", in.profile, a.Organization.Slug)
	}
	return nil
}

// currentAccess is `neomcps api GET /v1/access/current`, checked: a credential of origin (oauth, api_key) for the
// REST API, of one organization; a sign-in has read-only access, acts as a person and was made by the CLI.
func (s *suite) currentAccess(env []string, origin string) (*api.CurrentAccess, error) {
	r := s.neomcps(env, "api", "GET", "/v1/access/current")
	if r.code != 0 {
		return nil, r.fail("GET /v1/access/current failed")
	}
	if err := s.leaks(r); err != nil {
		return nil, err
	}
	var a api.CurrentAccess
	if err := json.Unmarshal([]byte(r.stdout), &a); err != nil {
		return nil, r.fail("the answer is not a CurrentAccess: %v", err)
	}
	var problems []string
	if a.ID == "" {
		problems = append(problems, "it has no id")
	}
	if a.Origin != origin {
		problems = append(problems, fmt.Sprintf("its origin is %q, not %q", a.Origin, origin))
	}
	if a.Audience != "api" {
		problems = append(problems, fmt.Sprintf("its audience is %q, not the REST API's (api)", a.Audience))
	}
	switch {
	case a.Organization == nil || a.Organization.ID == "" || a.Organization.Slug == "" || a.Organization.Name == "":
		problems = append(problems, "it names no organization (id, slug and name)")
	case origin == "oauth" && s.org != "" && a.Organization.Slug != s.org:
		problems = append(problems, fmt.Sprintf("it is for the organization %s, not %s, which the sign-in preselected",
			a.Organization.Slug, s.org))
	}
	if len(a.Scopes) == 0 {
		problems = append(problems, "it has no permissions")
	}
	if origin == "oauth" {
		cli := s.origin.String() + "/oauth/clients/cli.json"
		switch {
		case a.AccountEmail == "":
			problems = append(problems, "it has no accountEmail")
		case a.Client == nil || a.Client.ID != cli || a.Client.Kind != "first_party":
			problems = append(problems, fmt.Sprintf("its client is %+v, not neo's first-party %s", a.Client, cli))
		case accessName(a.Scopes) != "read only":
			problems = append(problems, "the sign-in asked for read-only access and has "+strings.Join(a.Scopes, ", "))
		case a.ExpiresAt.IsZero() || !a.ExpiresAt.After(time.Now()):
			problems = append(problems, "it has no expiry in the future")
		}
	}
	if len(problems) > 0 {
		return nil, r.fail("%s", strings.Join(problems, "; "))
	}
	return &a, nil
}

// describe says what a credential reaches, without secrets.
func describe(a *api.CurrentAccess) string {
	return fmt.Sprintf("%s (%s) as %s, %s, permissions %s", a.Organization.Name, a.Organization.Slug, accountOf(a),
		domainsOf(a), strings.Join(a.Scopes, ", "))
}

func domainsOf(a *api.CurrentAccess) string {
	if a.AllDomains {
		return "all domains"
	}
	return fmt.Sprintf("%d domains", len(reachable(a)))
}

// reachable are the domains a credential can open now.
func reachable(a *api.CurrentAccess) []api.AccessDomain {
	var out []api.AccessDomain
	for _, d := range a.Domains {
		if d.Available {
			out = append(out, d)
		}
	}
	return out
}

// accountOf is who the CLI says a credential acts as: the email, else the name or id (a service key).
func accountOf(a *api.CurrentAccess) string {
	for _, v := range []string{a.AccountEmail, a.AccountName, a.AccountID} {
		if v != "" {
			return v
		}
	}
	return ""
}

// accessName is the CLI's word for scopes: read only when every one only reads.
func accessName(scopes []string) string {
	for _, p := range scopes {
		if !strings.HasSuffix(p, ".read") {
			return "read and change"
		}
	}
	return "read only"
}

// status checks `neomcps auth status` against what neo says the credential reaches.
func (s *suite) status(env []string, a *api.CurrentAccess, credential string) (string, error) {
	r := s.neomcps(env, "auth", "status")
	if r.code != 0 {
		return "", r.fail("auth status failed")
	}
	if err := s.leaks(r); err != nil {
		return "", err
	}
	got := fields(r.stdout)
	domains := "all"
	if !a.AllDomains {
		var hosts []string
		for _, d := range reachable(a) {
			hosts = append(hosts, d.Host)
		}
		domains = strings.Join(hosts, ", ")
		if domains == "" {
			domains = "none"
		}
	}
	want := [][2]string{
		{"Host", s.origin.String()},
		{"Credential", credential},
		{"Signed in as", accountOf(a)},
		{"Organization", a.Organization.Name + " (" + a.Organization.Slug + ")"},
		{"Domains", domains},
		{"Access", accessName(a.Scopes)},
		{"Permissions", strings.Join(a.Scopes, ", ")},
		{"ID", a.ID},
	}
	var problems []string
	for _, kv := range want {
		if got[kv[0]] != kv[1] {
			problems = append(problems, fmt.Sprintf("%s is %q, not %q", kv[0], got[kv[0]], kv[1]))
		}
	}
	if !a.ExpiresAt.IsZero() && !strings.HasPrefix(got["Expires"], a.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC")) {
		problems = append(problems, fmt.Sprintf("Expires is %q, not %s", got["Expires"], a.ExpiresAt.UTC()))
	}
	if len(problems) > 0 {
		return "", r.fail("auth status does not match GET /v1/access/current: %s", strings.Join(problems, "; "))
	}
	return fmt.Sprintf("%s; domains: %s; access: %s", got["Organization"], domains, got["Access"]), nil
}

// fields reads "Key:  value" lines.
func fields(out string) map[string]string {
	m := map[string]string{}
	for line := range strings.Lines(out) {
		if k, v, ok := strings.Cut(line, ":"); ok {
			m[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return m
}

// orgList checks that `neomcps org list` shows the one sign-in, selected.
func (s *suite) orgList(in *signIn) (string, error) {
	r := s.neomcps(s.env(), "org", "list")
	if r.code != 0 {
		return "", r.fail("org list failed")
	}
	if err := s.leaks(r); err != nil {
		return "", err
	}
	rows := slices.DeleteFunc(strings.Split(r.stdout, "\n"), func(l string) bool { return strings.TrimSpace(l) == "" })
	if len(rows) != 2 || !strings.Contains(rows[0], "PROFILE") {
		return "", r.fail("org list shows %d lines, not its header and the one sign-in", len(rows))
	}
	row := rows[1]
	for _, want := range []string{in.profile, in.access.Organization.Name, s.origin.String(), accountOf(in.access)} {
		if !strings.Contains(row, want) {
			return "", r.fail("the sign-in's row lacks %q", want)
		}
	}
	if !strings.HasPrefix(row, "*") {
		return "", r.fail("the sign-in is not marked as the selected one (*)")
	}
	return in.profile + ", selected", nil
}

// domains checks that every domain `neomcps domains list --json` lists is one the credential reaches.
func (s *suite) domains(env []string, a *api.CurrentAccess) (string, error) {
	r := s.neomcps(env, "domains", "list", "--json")
	if r.code != 0 {
		return "", r.fail("domains list --json failed")
	}
	if err := s.leaks(r); err != nil {
		return "", err
	}
	var body struct {
		Domains *[]api.Domain `json:"domains"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &body); err != nil || body.Domains == nil {
		return "", r.fail("the answer is not {\"domains\": [...]}: %v", err)
	}
	reach := reachable(a)
	for _, d := range *body.Domains {
		if !slices.ContainsFunc(reach, func(r api.AccessDomain) bool {
			return r.ID == d.ID || strings.EqualFold(r.Host, d.Host)
		}) {
			return "", r.fail("%s (%s) is not a domain GET /v1/access/current says the credential reaches", d.Host,
				d.ID)
		}
	}
	return fmt.Sprintf("%d domains, each one the credential reaches (%s)", len(*body.Domains), domainsOf(a)), nil
}

// authToken checks `neomcps auth token --json`: its fields, and that neo accepts the token. The token is kept for
// the sign-out checks and never printed.
func (s *suite) authToken(in *signIn) (string, error) {
	r := s.neomcps(s.env(), "auth", "token", "--json")
	r.secret = true
	if r.code != 0 {
		return "", r.fail("auth token --json failed")
	}
	if err := s.leaks(r); err != nil {
		return "", err
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		return "", r.fail("the answer is not a JSON object: %v", err)
	}
	keys := slices.Sorted(func(yield func(string) bool) {
		for k := range got {
			if !yield(k) {
				return
			}
		}
	})
	want := []string{"access_token", "audience", "expires_at", "host", "org_id", "org_slug", "profile", "scope",
		"token_type"}
	if !slices.Equal(keys, want) {
		return "", r.fail("its fields are %v, not %v", keys, want)
	}
	str := func(k string) string { v, _ := got[k].(string); return v }
	token := str("access_token")
	expires, err := time.Parse(time.RFC3339, str("expires_at"))
	a := in.access
	var problems []string
	switch {
	case !strings.HasPrefix(token, auth.AccessTokenPrefix) || strings.ContainsAny(token, " \t\r\n"):
		problems = append(problems, "access_token is not an OAuth access token ("+auth.AccessTokenPrefix+"...)")
	case str("token_type") != "Bearer":
		problems = append(problems, fmt.Sprintf("token_type is %q, not Bearer", str("token_type")))
	case err != nil:
		problems = append(problems, "expires_at is not an RFC 3339 time")
	case time.Until(expires) < time.Minute:
		problems = append(problems, "the token is valid for less than a minute")
	case !a.ExpiresAt.IsZero() && expires.After(a.ExpiresAt.Add(time.Minute)):
		problems = append(problems, "the token outlives its grant")
	}
	for _, kv := range [][2]string{{"audience", "api"}, {"host", s.origin.String()}, {"profile", in.profile},
		{"org_id", a.Organization.ID}, {"org_slug", a.Organization.Slug}} {
		if str(kv[0]) != kv[1] {
			problems = append(problems, fmt.Sprintf("%s is %q, not %q", kv[0], str(kv[0]), kv[1]))
		}
	}
	scopes := strings.Fields(str("scope"))
	if !slices.Equal(slices.Sorted(slices.Values(scopes)), slices.Sorted(slices.Values(a.Scopes))) {
		problems = append(problems, fmt.Sprintf("scope is %q, not the permissions %v", str("scope"), a.Scopes))
	}
	if len(problems) > 0 {
		return "", r.fail("%s", strings.Join(problems, "; "))
	}
	status, err := s.tokenStatus(token)
	if err != nil || status != http.StatusOK {
		return "", fmt.Errorf("neo answers %d (%v) to the token, not 200", status, err)
	}
	in.token, in.scopes = token, scopes
	return fmt.Sprintf("a Bearer token for the REST API valid until %s (in %s); neo accepts it",
		expires.UTC().Format("15:04 UTC"), time.Until(expires).Round(time.Minute)), nil
}

// tokenStatus is neo's answer to GET /v1/access/current with token, without the CLI.
func (s *suite) tokenStatus(token string) (int, error) {
	if token == "" {
		return 0, errors.New("no token of the sign-in was kept")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.origin.JoinPath("/v1/access/current").String(), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

// refused checks a call the read-only sign-in may not make: neo refuses it naming the permission, and the CLI says
// which one and how to sign in with it, and exits with status 1.
func (s *suite) refused(in *signIn) (string, error) {
	a := in.access
	if slices.Contains(a.Scopes, missingPermission) {
		return "", fmt.Errorf("the read-only sign-in has %s, which no preset includes: nothing can be refused",
			missingPermission)
	}
	r := s.neomcps(s.env(), "api", "GET", "/v1/orgs/"+a.Organization.ID+"/members")
	if err := s.leaks(r); err != nil {
		return "", err
	}
	login := auth.LoginCommand(a.Organization.Slug, s.origin) + " --scopes "
	if len(in.scopes) > 0 {
		login += strings.Join(append(slices.Clone(in.scopes), missingPermission), ",")
	}
	for _, want := range []string{"missing_permission", "does not include " + missingPermission, login} {
		if !strings.Contains(r.stderr, want) {
			return "", r.fail("the refusal does not say %q", want)
		}
	}
	if r.code != 1 {
		return "", r.fail("the refusal exited with status %d, not 1", r.code)
	}
	first, _, _ := strings.Cut(r.stderr, "\n")
	return fmt.Sprintf("GET /v1/orgs/{org}/members: exit status 1, %q, and it offers %s...", first, login), nil
}

// logout signs out of in and checks that nothing is left: not on this machine, and not at neo.
func (s *suite) logout(in *signIn) (string, error) {
	r := s.neomcps(s.env(), "logout")
	want := fmt.Sprintf("Signed out of %s (%s on %s).\n", in.profile, in.orgName, s.origin)
	if r.code != 0 || r.stdout != want {
		return "", r.fail("logout did not sign out of %s", in.profile)
	}
	if err := s.leaks(r); err != nil {
		return "", err
	}
	if err := s.gone(); err != nil {
		return "", err
	}
	if in.token == "" {
		return "signed out; nothing is left on this machine (no token was kept to ask neo)", nil
	}
	status, err := s.tokenStatus(in.token)
	if err != nil || status != http.StatusUnauthorized {
		return "", fmt.Errorf("after logout neo answers %d (%v) to the sign-in's access token, not 401: the grant is "+
			"still live", status, err)
	}
	return "neo ended the grant (its access token answers 401) and nothing is left on this machine", nil
}

// gone checks that no sign-in is left on this machine: org list has none, auth status finds no credential, and
// credentials.json holds no tokens.
func (s *suite) gone() error {
	if r := s.neomcps(s.env(), "org", "list"); r.code != 0 || r.stdout != "" ||
		r.stderr != "There are no sign-ins on this machine: run neomcps login.\n" {
		return r.fail("org list still shows a sign-in")
	}
	if r := s.neomcps(s.env(), "auth", "status"); r.code != 4 {
		return r.fail("auth status found a credential, want exit status 4")
	}
	b, err := os.ReadFile(s.credentialsFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var creds struct {
		Items map[string]json.RawMessage `json:"items"`
	}
	if err != nil || json.Unmarshal(b, &creds) != nil {
		return fmt.Errorf("%s cannot be read: %v", s.credentialsFile(), err)
	}
	if len(creds.Items) > 0 {
		return fmt.Errorf("%s still holds %d sign-ins' tokens", s.credentialsFile(), len(creds.Items))
	}
	return nil
}
