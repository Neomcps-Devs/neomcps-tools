package commands

import (
	"encoding/json"
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/api"
)

func (c *cli) domainsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "domains",
		Aliases: []string{"domain"},
		Short:   "Work with the organization's domains",
	}
	cmd.AddCommand(c.domainsListCmd(), c.domainsRegistryCmd())
	return cmd
}

func (c *cli) domainsListCmd() *cobra.Command {
	var asJSON, drafts bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the domains the credential reaches",
		Long: `List the domains of the credential's organization that it reaches: every domain for a sign-in approved for
all domains, otherwise the ones chosen on the consent screen. Verified domains only, unless --drafts.`,
		Example: `  neomcps domains list
  neomcps domains list --drafts --json`,
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, creds, err := c.client()
			if err != nil {
				return err
			}
			org, err := orgID(cmd.Context(), client, creds)
			if err != nil {
				return err
			}
			var domains []api.Domain
			var raw []json.RawMessage
			params := &api.ListDomainsParams{IncludeDrafts: drafts}
			for {
				page, resp, err := client.ListDomains(cmd.Context(), org, params)
				if err != nil {
					return err
				}
				var body struct {
					Domains []json.RawMessage `json:"domains"`
				}
				if err := json.Unmarshal(resp.Body, &body); err != nil {
					return err
				}
				domains, raw = append(domains, page.Domains...), append(raw, body.Domains...)
				if page.NextPageToken == "" {
					break
				}
				if page.NextPageToken == params.PageToken {
					return fmt.Errorf("neo answered the page %q again", page.NextPageToken)
				}
				params.PageToken = page.NextPageToken
			}
			if asJSON {
				b, err := json.Marshal(map[string]any{"domains": append([]json.RawMessage{}, raw...)})
				if err != nil {
					return err
				}
				return writeBody(c.o.Stdout, b)
			}
			if len(domains) == 0 {
				_, _ = fmt.Fprintln(c.o.Stderr, "The credential reaches no domains.")
				return nil
			}
			tw := tabwriter.NewWriter(c.o.Stdout, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "HOST\tNAME\tVERIFICATION\tLIVE\tSCORE\tADDRESS\tID")
			for _, d := range domains {
				live := "no"
				if d.Live {
					live = "yes"
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", d.Host, d.Name, d.Verification, live, d.Score,
					d.Address, d.ID)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print neo's JSON domains, every page in one list")
	cmd.Flags().BoolVar(&drafts, "drafts", false, "include your drafts")
	return cmd
}
