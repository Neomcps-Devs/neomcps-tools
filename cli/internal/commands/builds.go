package commands

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/api"
)

func (c *cli) buildsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "builds",
		Aliases: []string{"build"},
		Short:   "Build domains for agents",
	}
	cmd.AddCommand(c.buildsStartCmd())
	return cmd
}

func (c *cli) buildsStartCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "start [domain]",
		Short: "Start a build of a domain",
		Long: `Start a build of a domain: its agent pages, MCP server and front. Name the domain by its host or id; without
one, the sign-in's default domain is built (a sign-in that reaches exactly one domain has it as its default).

The build runs at neo; the command prints where to follow it. Building needs the permission domain.build.`,
		Example: `  neomcps builds start shop.wrenslot.test
  neomcps builds start --json`,
		Args: maxArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, creds, err := c.client()
			if err != nil {
				return err
			}
			want := ""
			if len(args) == 1 {
				want = strings.TrimSpace(args[0])
			} else if creds.Profile != nil {
				want = creds.Profile.DefaultDomain
			}
			if want == "" {
				return usageError{cmd: cmd, err: errors.New("name the domain to build: neomcps domains list shows them")}
			}
			a, err := currentAccess(cmd.Context(), client)
			if err != nil {
				return err
			}
			var domain *api.AccessDomain
			for i, d := range a.Domains {
				if d.Available && (d.ID == want || strings.EqualFold(d.Host, want)) {
					domain = &a.Domains[i]
				}
			}
			if domain == nil {
				return fmt.Errorf("the credential does not reach the domain %s: neomcps domains list shows the ones it "+
					"does", want)
			}
			b, resp, err := client.StartBuild(cmd.Context(), &api.StartBuildRequest{DomainID: api.Ptr(domain.ID)}, nil)
			if err != nil {
				return err
			}
			if asJSON {
				return writeBody(c.o.Stdout, resp.Body)
			}
			_, _ = fmt.Fprintf(c.o.Stdout, "Build %s of %s: %s.\n", b.ID, domain.Host, b.Status)
			if b.OrgSlug != "" && b.FrontSlug != "" {
				base := client.BaseURL()
				follow := url.URL{Scheme: base.Scheme, Host: base.Host, Path: "/o/" + b.OrgSlug + "/front/" + b.FrontSlug}
				_, _ = fmt.Fprintf(c.o.Stdout, "Follow it in the app: %s\n", follow.String())
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print neo's JSON answer")
	return cmd
}
