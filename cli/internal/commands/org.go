package commands

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/api"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
)

func (c *cli) orgCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "org",
		Aliases: []string{"orgs"},
		Short:   "Work with organizations and their sign-ins",
	}
	cmd.AddCommand(c.orgListCmd(), c.orgUseCmd(), c.orgViewCmd())
	return cmd
}

func (c *cli) orgListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the sign-ins on this machine",
		Long: `List the sign-ins on this machine, one per organization and host. The selected one, which commands use
when neither --profile nor --org is given, is marked with *. To add an organization, sign in to it with
"neomcps login --org <slug>".`,
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := c.dir()
			if err != nil {
				return err
			}
			cfg, err := dir.LoadConfig()
			if err != nil {
				return err
			}
			if len(cfg.Names()) == 0 {
				_, _ = fmt.Fprintln(c.o.Stderr, "There are no sign-ins on this machine: run neomcps login.")
				return nil
			}
			tw := tabwriter.NewWriter(c.o.Stdout, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "\tPROFILE\tORGANIZATION\tHOST\tSIGNED IN AS\tEXPIRES")
			for _, name := range cfg.Names() {
				p, _ := cfg.Profile(name)
				mark := ""
				if name == cfg.Current() {
					mark = "*"
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", mark, name, p.OrgName, p.Host, p.Account,
					formatTime(p.ExpiresAt))
			}
			return tw.Flush()
		},
	}
}

func (c *cli) orgUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "use <slug or profile>",
		Short: "Select the sign-in commands use",
		Long: `Select the sign-in commands use when neither --profile nor --org is given: name its organization's slug,
or the profile's name for an organization signed in on several hosts. This changes nothing at neo; to add an
organization, sign in to it with "neomcps login --org <slug>".`,
		Example: `  neomcps org use wrenslot
  neomcps org use wrenslot@localhost:24080`,
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := c.resolver()
			if err != nil {
				return err
			}
			host, err := r.Host(c.selection())
			if err != nil {
				return err
			}
			unlock, err := r.Dir.Lock(cmd.Context())
			if err != nil {
				return err
			}
			defer unlock()
			cfg, err := r.Dir.LoadConfig()
			if err != nil {
				return err
			}
			var found []string
			for _, name := range cfg.Names() {
				p, _ := cfg.Profile(name)
				if name == args[0] || p.OrgSlug == args[0] && (host == nil || p.Host == host.String()) {
					found = append(found, name)
				}
			}
			switch len(found) {
			case 0:
				if host == nil {
					host, _ = auth.ParseHost(auth.DefaultHost)
				}
				return &auth.NoCredentialsError{Host: host.String(), Detail: fmt.Sprintf(
					"there is no sign-in %s on this machine: run `%s`", args[0], auth.LoginCommand(args[0], host))}
			case 1:
			default:
				return fmt.Errorf("%s is signed in on several hosts: name one of the profiles %s, or give --host",
					args[0], strings.Join(found, ", "))
			}
			cfg.SetCurrent(found[0])
			if err := r.Dir.SaveConfig(cfg); err != nil {
				return err
			}
			p, _ := cfg.Profile(found[0])
			_, _ = fmt.Fprintf(c.o.Stdout, "Using %s (%s on %s).\n", p.Name, p.OrgName, p.Host)
			return nil
		},
	}
}

func (c *cli) orgViewCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "view [org]",
		Short: "Show an organization",
		Long: `Show an organization: name, plan, status, members and domains.

Without an argument it shows the credential's organization. Otherwise name it by its slug (the part after /o/ in the
app's address, as in https://app.neomcps.com/o/acme) or its id. A sign-in or an API key belongs to one organization
and only sees that one; any other answers "not found".`,
		Example: `  neomcps org view
  neomcps org view acme --json`,
		Args: maxArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, creds, err := c.client()
			if err != nil {
				return err
			}
			org := ""
			if len(args) == 1 {
				org = args[0]
			} else if org, err = orgID(cmd.Context(), client, creds); err != nil {
				return err
			}
			o, resp, err := client.GetOrganization(cmd.Context(), org)
			if err != nil {
				return err
			}
			if asJSON {
				return writeBody(c.o.Stdout, resp.Body)
			}
			return printOrganization(c.o.Stdout, o, client.BaseURL())
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print neo's JSON answer")
	return cmd
}

// orgID is the id of the credential's organization: the profile's, or what neo says an API key belongs to.
func orgID(ctx context.Context, client *api.Client, creds *auth.Credentials) (string, error) {
	if creds.Profile != nil {
		return creds.Profile.OrgID, nil
	}
	a, err := currentAccess(ctx, client)
	if err != nil {
		return "", err
	}
	return a.Organization.ID, nil
}

// printOrganization writes o as "key: value" lines; empty values are left out.
func printOrganization(w io.Writer, o *api.Organization, base *url.URL) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	row := func(k, v string) {
		if strings.TrimSpace(v) != "" {
			_, _ = fmt.Fprintf(tw, "%s:\t%s\n", k, v)
		}
	}
	row("Name", o.Name)
	row("Slug", o.Slug)
	row("ID", o.ID)
	row("Status", o.Status)
	row("Plan", firstNonEmpty(o.PlanName, o.PlanID))
	row("Members", fmt.Sprint(o.MembersCount))
	row("Domains", fmt.Sprint(o.DomainsCount))
	row("Created", formatTime(o.CreatedAt))
	row("Deleted", formatTime(o.DeletedAt))
	row("Restorable until", formatTime(o.PurgeAfter))
	if o.Slug != "" && base != nil {
		row("App", (&url.URL{Scheme: base.Scheme, Host: base.Host, Path: "/o/" + o.Slug}).String())
	}
	return tw.Flush()
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
