package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/store"
)

func (c *cli) authCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Show the credential in use and print its token",
	}
	cmd.AddCommand(c.authStatusCmd(), c.authTokenCmd())
	return cmd
}

func (c *cli) authStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show who the credential acts as and what it reaches",
		Long: `Show the credential commands use (a sign-in or NEOMCPS_API_KEY), and what neo says it reaches: the person,
the organization, the domains, the permissions and when it expires.`,
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, creds, err := c.client()
			if err != nil {
				return err
			}
			a, err := currentAccess(cmd.Context(), client)
			if err != nil {
				return err
			}
			credential := auth.EnvAPIKey + " (an API key)"
			if p := creds.Profile; p != nil {
				credential = "the sign-in " + p.Name + ", tokens in the system keychain"
				if p.Storage == store.StorageFile {
					dir, _ := c.dir()
					credential = "the sign-in " + p.Name + ", tokens in " + dir.File(store.CredentialsFile) +
						" (insecure storage: a file, not the system keychain)"
				}
			}
			domains := "all"
			if !a.AllDomains {
				var hosts []string
				for _, d := range a.Domains {
					if d.Available {
						hosts = append(hosts, d.Host)
					}
				}
				domains = firstNonEmpty(strings.Join(hosts, ", "), "none")
			}
			tw := tabwriter.NewWriter(c.o.Stdout, 0, 4, 2, ' ', 0)
			row := func(k, v string) {
				if v != "" {
					_, _ = fmt.Fprintf(tw, "%s:\t%s\n", k, v)
				}
			}
			row("Host", creds.Host.String())
			row("Credential", credential)
			row("Signed in as", accountOf(a))
			row("Organization", fmt.Sprintf("%s (%s)", a.Organization.Name, a.Organization.Slug))
			row("Domains", domains)
			row("Access", accessName(a.Scopes))
			row("Permissions", strings.Join(a.Scopes, ", "))
			if !a.ExpiresAt.IsZero() {
				row("Expires", formatTime(a.ExpiresAt)+" (in "+until(a.ExpiresAt, time.Now())+")")
			}
			row("ID", a.ID)
			return tw.Flush()
		},
	}
}

// tokenJSON is what `neomcps auth token --json` prints (spec/credentials.md).
type tokenJSON struct {
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	ExpiresAt   time.Time `json:"expires_at"`
	Host        string    `json:"host"`
	Profile     string    `json:"profile"`
	OrgID       string    `json:"org_id"`
	OrgSlug     string    `json:"org_slug"`
	Audience    string    `json:"audience"`
	Scope       string    `json:"scope"`
}

func (c *cli) authTokenCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "token",
		Short: "Print an access token of the sign-in",
		Long: `Print an access token of the sign-in, for scripts and the neo SDK. The token works for at least another
60 seconds; neomcps renews it first when needed. Run the command again for a fresh one.

With --json it prints the token with its expiry, host, profile, organization and permissions. The token is a secret:
keep it out of logs.`,
		Example: `  curl -H "Authorization: Bearer $(neomcps auth token)" https://app.neomcps.com/v1/access/current
  neomcps auth token --json --profile wrenslot`,
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := c.resolver()
			if err != nil {
				return err
			}
			creds, err := r.Resolve(c.selection())
			if err != nil {
				return err
			}
			p := creds.Profile
			if p == nil {
				return errors.New(auth.EnvAPIKey + " is set and is the credential: use the key itself, or name a " +
					"sign-in with --profile")
			}
			tok, err := creds.Provider.Token(cmd.Context())
			if err != nil {
				return err
			}
			if !asJSON {
				_, _ = fmt.Fprintln(c.o.Stdout, tok.Value)
				return nil
			}
			enc := json.NewEncoder(c.o.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(tokenJSON{
				AccessToken: tok.Value, TokenType: tok.Scheme, ExpiresAt: tok.Expiry.UTC(), Host: creds.Host.String(),
				Profile: p.Name, OrgID: p.OrgID, OrgSlug: p.OrgSlug, Audience: p.Audience,
				Scope: strings.Join(p.Scopes, " "),
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the token with what it is for, as JSON")
	return cmd
}
