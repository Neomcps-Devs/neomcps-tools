package commands

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/api"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/store"
)

func (c *cli) loginCmd() *cobra.Command {
	var device, readOnly, insecure bool
	var scopes []string
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to neo",
		Long: `Sign in to neo and save the sign-in as a profile named after its organization.

Your browser opens neo's consent screen, where you choose the organization, its domains, the access and how long the
sign-in lasts; neomcps receives the answer on a port of this machine (127.0.0.1). The browser is the command in
NEOMCPS_BROWSER, else BROWSER, else the system's default browser. With --device, or when no browser can be opened,
neomcps shows a code to enter at neo on any device instead.

The sign-in asks for every permission neo offers; the consent screen lets you choose which of them to grant, read
only included. --scopes names the permissions to ask for instead, comma separated, and --read-only asks for neo's
read-only access; the consent screen offers at most what was asked for. --org preselects an organization. Signing in again to the same organization on the same
host replaces its profile and ends the earlier sign-in.

The tokens are kept in the system keychain. Where there is none, --insecure-storage keeps them in credentials.json
in the configuration directory, readable only by your user.`,
		Example: `  neomcps login
  neomcps login --read-only
  neomcps login --org wrenslot --scopes org.read,domain.read,domain.build
  neomcps login --device
  neomcps login --host http://localhost:24080`,
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			switch {
			case readOnly && len(scopes) > 0:
				return usageError{cmd: cmd, err: errors.New("--read-only and --scopes both choose the access: give one")}
			case c.profile != "":
				return usageError{cmd: cmd, err: errors.New("--profile chooses a saved sign-in; to sign in to an " +
					"organization, use --org")}
			}
			storage := store.StorageKeychain
			if insecure {
				storage = store.StorageFile
			}
			return c.login(cmd.Context(), cmd, scopes, readOnly, device, storage)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&device, "device", false, "sign in with a code entered on any device")
	f.StringSliceVar(&scopes, "scopes", nil, "the `permissions` to ask for, comma separated")
	f.BoolVar(&readOnly, "read-only", false, "ask for read-only access instead of every permission")
	f.BoolVar(&insecure, "insecure-storage", false, "keep the tokens in a file instead of the system keychain")
	return cmd
}

func (c *cli) login(ctx context.Context, cmd *cobra.Command, scopes []string, readOnly, device bool,
	storage string) error {
	r, err := c.resolver()
	if err != nil {
		return err
	}
	host, err := r.HostOrDefault(auth.Selection{Host: c.host})
	if err != nil {
		return err
	}
	tokens, err := r.Dir.Tokens(storage)
	if err != nil {
		return err
	}
	m, err := r.OAuth.Discover(ctx, host)
	if err != nil {
		return err
	}
	// Every permission neo offers unless --scopes or --read-only chose: the person decides on the consent screen. No
	// scope at all is neo's read-only access.
	if len(scopes) == 0 && !readOnly {
		scopes = m.ScopesSupported
	}
	for _, s := range scopes {
		if !slices.Contains(m.ScopesSupported, s) {
			return usageError{cmd: cmd, err: fmt.Errorf("neo does not offer the permission %q; it offers %s", s,
				strings.Join(m.ScopesSupported, ", "))}
		}
	}
	got, err := r.OAuth.Login(ctx, m, auth.LoginOptions{
		Scopes:      slices.Compact(slices.Sorted(slices.Values(scopes))),
		OrgHint:     c.org,
		Device:      device,
		OpenBrowser: c.o.OpenBrowser,
		Sleep:       c.o.Sleep,
		Prompt:      c.o.Stderr,
	})
	if err != nil {
		return err
	}
	// The grant exists at neo from here on: a failure ends it, so no sign-in stays connected without being saved.
	abandon := func(err error) error {
		if rerr := r.OAuth.Revoke(context.WithoutCancel(ctx), m, m.ClientID, got.Tokens.RefreshToken); rerr != nil {
			return fmt.Errorf("%w; the new sign-in could not be ended (%v): disconnect it in the app under Account, "+
				"Integrations", err, rerr)
		}
		return err
	}
	client, err := c.clientFor(host.String(), auth.Static{Scheme: "Bearer", Value: got.Tokens.AccessToken,
		Expiry: got.Tokens.ExpiresAt, Source: "the new sign-in"})
	if err != nil {
		return abandon(err)
	}
	access, err := currentAccess(ctx, client)
	if err != nil {
		return abandon(err)
	}
	if access.Audience != "api" {
		return abandon(fmt.Errorf("neo issued a token for %q, not for its REST API", access.Audience))
	}
	p := newProfile(host, m, access, got.Scopes, storage)
	if err := c.saveSignIn(ctx, r, p, tokens, got.Tokens); err != nil {
		return abandon(err)
	}

	_, _ = fmt.Fprintln(c.o.Stdout, signInSummary(access, got.Scopes, time.Now()))
	where := "the system keychain"
	if storage == store.StorageFile {
		where = r.Dir.File(store.CredentialsFile) + " (--insecure-storage)"
	}
	_, _ = fmt.Fprintf(c.o.Stdout, "Saved as the profile %s; the tokens are in %s.\n", p.Name, where)
	if c.o.Getenv(auth.EnvAPIKey) != "" {
		_, _ = fmt.Fprintf(c.o.Stderr, "%s is set in this environment and is used before any sign-in: unset it to "+
			"use this one.\n", auth.EnvAPIKey)
	}
	return nil
}

// newProfile is the profile of a sign-in: what GET /v1/access/current says the grant reaches, and the scopes the
// token response approved.
func newProfile(host *url.URL, m *auth.Metadata, a *api.CurrentAccess, scopes []string, storage string) store.Profile {
	p := store.Profile{
		Name:       auth.ProfileName(a.Organization.Slug, host),
		Host:       host.String(),
		OrgID:      a.Organization.ID,
		OrgSlug:    a.Organization.Slug,
		OrgName:    a.Organization.Name,
		Account:    accountOf(a),
		GrantID:    a.ID,
		ClientID:   m.ClientID,
		Audience:   a.Audience,
		Scopes:     scopes,
		AllDomains: a.AllDomains,
		ExpiresAt:  a.ExpiresAt.UTC(),
		Storage:    storage,
	}
	var reachable []string
	for _, d := range a.Domains {
		if d.Available {
			reachable = append(reachable, d.Host)
		}
	}
	if !a.AllDomains {
		p.Domains = reachable
	}
	if len(reachable) == 1 {
		p.DefaultDomain = reachable[0]
	}
	return p
}

// saveSignIn stores the tokens and the profile and selects it. Profiles of the same organization on the same host are
// replaced, and their sign-ins ended first.
func (c *cli) saveSignIn(ctx context.Context, r auth.Resolver, p store.Profile, tokens store.TokenStore,
	t store.Tokens) error {
	unlock, err := r.Dir.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	cfg, err := r.Dir.LoadConfig()
	if err != nil {
		return err
	}
	for _, name := range cfg.Names() {
		old, _ := cfg.Profile(name)
		if name == p.Name || old.Item() == p.Item() {
			c.endEarlier(ctx, r, old)
			cfg.DeleteProfile(name)
		}
	}
	if err := tokens.Set(p.Item(), t); err != nil {
		if p.Storage == store.StorageKeychain {
			return fmt.Errorf("the sign-in could not be saved: %w. Run `neomcps login --insecure-storage` to keep "+
				"it in %s instead", err, r.Dir.File(store.CredentialsFile))
		}
		return err
	}
	cfg.SetProfile(p)
	cfg.SetCurrent(p.Name)
	if err := r.Dir.SaveConfig(cfg); err != nil {
		_ = tokens.Delete(p.Item())
		return err
	}
	return nil
}

// endEarlier ends the sign-in a new one replaces. When neo cannot be reached the local tokens are deleted anyway and
// the person is told where to disconnect it.
func (c *cli) endEarlier(ctx context.Context, r auth.Resolver, old store.Profile) {
	tokens, err := r.Dir.Tokens(old.Storage)
	if err != nil {
		return
	}
	if err := r.OAuth.SignOut(ctx, old, tokens); err != nil {
		_ = tokens.Delete(old.Item())
		_, _ = fmt.Fprintf(c.o.Stderr, "The earlier sign-in %s could not be ended (%v): disconnect it in the app "+
			"under Account, Integrations.\n", old.Name, err)
	}
}

// signInSummary is the line login prints: "Signed in as ana@wrenslot.test. Organization: Wrenslot. Domains: 2.
// Access: read only. Expires in 90 days."
func signInSummary(a *api.CurrentAccess, scopes []string, now time.Time) string {
	domains := "all"
	if !a.AllDomains {
		n := 0
		for _, d := range a.Domains {
			if d.Available {
				n++
			}
		}
		domains = fmt.Sprint(n)
	}
	s := fmt.Sprintf("Signed in as %s. Organization: %s. Domains: %s. Access: %s.",
		accountOf(a), a.Organization.Name, domains, accessName(scopes))
	if !a.ExpiresAt.IsZero() {
		s += " Expires in " + until(a.ExpiresAt, now) + "."
	}
	return s
}

// accountOf is the person a credential acts as: the account's email (a profile's account in spec/credentials.md),
// else its name or id, for a service key, which acts as no person.
func accountOf(a *api.CurrentAccess) string {
	return firstNonEmpty(a.AccountEmail, a.AccountName, a.AccountID)
}

// accessName is "read only" when every permission only reads, otherwise "read and change".
func accessName(scopes []string) string {
	for _, s := range scopes {
		if !strings.HasSuffix(s, ".read") {
			return "read and change"
		}
	}
	return "read only"
}

// until says how long from now t is, in days, or hours under a day.
func until(t, now time.Time) string {
	d := t.Sub(now)
	plural := func(n float64, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%.0f %ss", n, unit)
	}
	if days := math.Round(d.Hours() / 24); days >= 1 {
		return plural(days, "day")
	}
	return plural(max(1, math.Round(d.Hours())), "hour")
}
