// Package commands is neomcps's command tree (cobra). Everything an invocation needs (streams, environment, build
// info) comes in through Options, so tests run the real commands against an httptest server.
package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/api"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/buildinfo"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/store"
)

// Exit codes.
const (
	ExitOK            = 0
	ExitError         = 1
	ExitNoCredentials = 4
)

// Options is what one invocation runs with.
type Options struct {
	Build  buildinfo.Info
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Getenv reads the environment; nil means os.Getenv.
	Getenv func(string) string
	// ReadFile reads --input files and @file values; nil means os.ReadFile.
	ReadFile func(string) ([]byte, error)
	// Transport carries API and OAuth requests; nil means the default transport.
	Transport http.RoundTripper
	// OpenBrowser opens the sign-in page; nil means auth.OpenBrowser with Getenv, the browser command's output on
	// Stderr.
	OpenBrowser func(url string) error
	// Sleep waits between polls: of a sign-in with a code, of a running scan; nil means auth.Sleep, a timer.
	Sleep func(ctx context.Context, d time.Duration) error
	// IsTerminal reports whether w is a terminal, where a command that waits shows its progress; nil means w is a
	// file whose mode is a character device.
	IsTerminal func(w io.Writer) bool
}

// Run executes args (without the program name) and returns the exit code. Errors go to Stderr.
func Run(ctx context.Context, o Options, args []string) int {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.ReadFile == nil {
		o.ReadFile = os.ReadFile
	}
	if o.Stdin == nil {
		o.Stdin = os.Stdin
	}
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	if o.Sleep == nil {
		o.Sleep = auth.Sleep
	}
	if o.IsTerminal == nil {
		o.IsTerminal = isTerminal
	}
	if o.OpenBrowser == nil {
		getenv, stderr := o.Getenv, o.Stderr
		o.OpenBrowser = func(url string) error { return auth.OpenBrowser(getenv, stderr, url) }
	}
	c := &cli{o: o}
	root := c.root()
	root.SetArgs(args)
	err := root.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	c.report(err)
	if errors.Is(err, auth.ErrNoCredentials) {
		return ExitNoCredentials
	}
	return ExitError
}

// cli is one invocation: its options, the global flags, and the credential it resolved.
type cli struct {
	o       Options
	host    string
	profile string
	org     string
	timeout time.Duration
	creds   *auth.Credentials
}

func (c *cli) root() *cobra.Command {
	root := &cobra.Command{
		Use:   "neomcps",
		Short: "Command line for neo: sign in, scan sites, manage domains and builds.",
		Long: `neomcps is the command line for neo (https://neomcps.com): it calls neo's REST API with your credentials.

Sign in with "neomcps login": your browser opens neo's consent screen, where you choose the organization, its
domains, the access and how long it lasts. The tokens are kept in the system keychain. For CI and service accounts,
set NEOMCPS_API_KEY to an API key instead. Every command that calls neo needs one of the two.

The credential of a command, first found wins: --profile or --org, then NEOMCPS_API_KEY, then the sign-in that
"neomcps login" or "neomcps org use" selected.

Environment:
  NEOMCPS_API_KEY  an API key, sent as "Authorization: Bearer <key>"; no sign-in is read
  NEOMCPS_HOST     neo's address (default https://app.neomcps.com); --host wins over it
  NEOMCPS_BROWSER  the command that opens the sign-in page, run with the page's address as its last argument;
                   split into words like a shell does, without running one. When it cannot start or fails within
                   3 seconds, login shows a code to enter instead
  BROWSER          the same, when NEOMCPS_BROWSER is not set; with neither, the system's default browser opens
  XDG_CONFIG_HOME  where the neomcps directory with config.toml is kept (default ~/.config)

Exit status: 0 on success, 1 on an error, 4 when there are no credentials (run "neomcps login").`,
		Version:       c.o.Build.Normalize().Version,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.SetVersionTemplate(c.o.Build.String() + "\n")
	root.SetIn(c.o.Stdin)
	root.SetOut(c.o.Stdout)
	root.SetErr(c.o.Stderr)
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error { return usageError{cmd: cmd, err: err} })

	pf := root.PersistentFlags()
	pf.StringVar(&c.host, "host", "", "neo's `address` (default $"+auth.EnvHost+", else "+auth.DefaultHost+")")
	pf.StringVar(&c.profile, "profile", "", "use the sign-in `name` (neomcps org list shows them)")
	pf.StringVar(&c.org, "org", "", "use the sign-in of the organization `slug` on the host (login: preselect it)")
	pf.DurationVar(&c.timeout, "timeout", api.DefaultTimeout, "how long one request may take")

	root.AddCommand(c.versionCmd(), c.loginCmd(), c.logoutCmd(), c.authCmd(), c.orgCmd(), c.scanCmd(),
		c.domainsCmd(), c.buildsCmd(), c.apiCmd())
	return root
}

// isTerminal reports whether w is a terminal: a file whose mode is a character device (a console on Windows).
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// dir is the configuration directory.
func (c *cli) dir() (store.Dir, error) { return store.FindDir(c.o.Getenv, os.UserHomeDir) }

// oauth is the client of neo's authorization server.
func (c *cli) oauth() *auth.OAuthClient {
	return auth.NewOAuthClient(c.o.Transport, c.o.Build.UserAgent(), c.timeout)
}

// resolver finds credentials in the order of spec/credentials.md.
func (c *cli) resolver() (auth.Resolver, error) {
	dir, err := c.dir()
	if err != nil {
		return auth.Resolver{}, err
	}
	return auth.Resolver{Getenv: c.o.Getenv, Dir: dir, OAuth: c.oauth()}, nil
}

// selection is what the global flags choose.
func (c *cli) selection() auth.Selection {
	return auth.Selection{Host: c.host, Profile: c.profile, Org: c.org}
}

// client returns the API client of this invocation, with the credential and host the resolver chose. Commands never
// read credentials themselves.
func (c *cli) client() (*api.Client, *auth.Credentials, error) {
	r, err := c.resolver()
	if err != nil {
		return nil, nil, err
	}
	creds, err := r.Resolve(c.selection())
	if err != nil {
		return nil, nil, err
	}
	c.creds = creds
	client, err := c.clientFor(creds.Host.String(), creds.Provider)
	return client, creds, err
}

// clientFor is an API client of host with the credential p.
func (c *cli) clientFor(host string, p auth.Provider) (*api.Client, error) {
	return api.New(api.Options{
		Host:        host,
		Credentials: p,
		UserAgent:   c.o.Build.UserAgent(),
		Timeout:     c.timeout,
		Transport:   c.o.Transport,
	})
}

// currentAccess is what the credential reaches: its organization, domains and scopes (GET /v1/access/current).
func currentAccess(ctx context.Context, client *api.Client) (*api.CurrentAccess, error) {
	a, _, err := client.GetCurrentAccess(ctx)
	if err != nil {
		return nil, err
	}
	if a.Organization == nil {
		return nil, errors.New("neo did not say which organization the credential belongs to")
	}
	return a, nil
}

// report writes err to Stderr with what helps resolve it.
func (c *cli) report(err error) {
	w := c.o.Stderr
	_, _ = fmt.Fprintf(w, "neomcps: %s\n", err)

	var ue usageError
	if errors.As(err, &ue) {
		_, _ = fmt.Fprintf(w, "Run '%s --help' for usage.\n", ue.cmd.CommandPath())
		return
	}
	var ae *api.Error
	if !errors.As(err, &ae) {
		return
	}
	switch {
	case ae.StatusCode == http.StatusUnauthorized && c.creds != nil && c.creds.Profile != nil:
		p := c.creds.Profile
		_, _ = fmt.Fprintf(w, "neo did not accept the sign-in %s: run `%s`.\n", p.Name,
			auth.LoginCommand(p.OrgSlug, c.creds.Host))
	case ae.StatusCode == http.StatusUnauthorized && ae.CredentialSource != "":
		_, _ = fmt.Fprintf(w, "The credential from %s was not accepted: the key may be revoked or expired, or belong "+
			"to another neo host.\n", ae.CredentialSource)
	case ae.Refusal != nil && ae.Refusal.Reason == "missing_permission":
		c.reportMissingPermission(ae.Refusal.Params["permission"], ae.Refusal.Params["permission_label"])
	case ae.Reason() == "credential_paused":
		_, _ = fmt.Fprintln(w, "The credential is paused, not ended: it works again when the organization's policy "+
			"allows it, with no new sign-in.")
	case ae.Reason() == "api_key_not_allowed":
		_, _ = fmt.Fprintln(w, "This call works only in the app, in a browser: API keys and neomcps "+
			"sign-ins cannot make it.")
	case ae.StatusCode >= 300 && ae.StatusCode < 400 && ae.Location != "":
		_, _ = fmt.Fprintf(w, "The server redirected to %s: point --host at neo's address.\n", ae.Location)
	}
	if ae.ActionURL != "" {
		label := ae.Refusal.ActionLabel
		if label == "" {
			label = "Resolve it in the app"
		}
		_, _ = fmt.Fprintf(w, "%s: %s\n", label, ae.ActionURL)
	}
	if ae.RetryAfter > 0 {
		_, _ = fmt.Fprintf(w, "Try again in %s.\n", ae.RetryAfter)
	}
	if ae.RequestID != "" {
		_, _ = fmt.Fprintf(w, "Request ID: %s\n", ae.RequestID)
	}
}

// reportMissingPermission names the permission a refused call needs and, when the sign-in was not given it, the
// sign-in that asks for it as well. Nothing is asked for without the person running that command.
func (c *cli) reportMissingPermission(perm, label string) {
	if perm == "" {
		return
	}
	if label == "" {
		label = api.ScopeLabels[perm]
	}
	named := perm
	if label != "" && label != perm {
		named += " (" + label + ")"
	}
	w := c.o.Stderr
	switch {
	case c.creds == nil:
	case c.creds.Profile == nil:
		_, _ = fmt.Fprintf(w, "The call needs the permission %s. An API key has the permissions it was created with; "+
			"to sign in with this one instead: neomcps login --scopes %s\n", named, perm)
	case !slices.Contains(c.creds.Profile.Scopes, perm):
		p := c.creds.Profile
		scopes := strings.Join(append(slices.Clone(p.Scopes), perm), ",")
		_, _ = fmt.Fprintf(w, "The sign-in %s does not include %s. To add it, sign in again and approve it:\n  %s "+
			"--scopes %s\n", p.Name, named, auth.LoginCommand(p.OrgSlug, c.creds.Host), scopes)
	default:
		_, _ = fmt.Fprintf(w, "The sign-in %s includes %s, but your role in %s does not allow it.\n",
			c.creds.Profile.Name, named, c.creds.Profile.OrgName)
	}
}

// usageError is a mistake in the command line (flags or arguments).
type usageError struct {
	cmd *cobra.Command
	err error
}

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

// exactArgs is cobra.ExactArgs whose error is a usageError.
func exactArgs(n int) cobra.PositionalArgs { return usageArgs(cobra.ExactArgs(n)) }

// maxArgs is cobra.MaximumNArgs whose error is a usageError.
func maxArgs(n int) cobra.PositionalArgs { return usageArgs(cobra.MaximumNArgs(n)) }

func usageArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := check(cmd, args); err != nil {
			return usageError{cmd: cmd, err: err}
		}
		return nil
	}
}
