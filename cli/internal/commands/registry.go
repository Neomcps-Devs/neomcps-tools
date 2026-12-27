package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/api"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
)

// registryPollInterval is how often a listing neo is working on is read again, as the console does while the worker
// is busy.
const registryPollInterval = 3 * time.Second

// A listing's states (RegistryListing.state); neo's worker moves a listing through the busy ones on its own.
const (
	registryOff        = "off"
	registryPreparing  = "preparing"
	registryWaitingDNS = "waiting_for_dns"
	registryPublishing = "publishing"
	registryListed     = "listed"
	registryPaused     = "paused"
	registryRetiring   = "retiring"
)

// registryBusy reports whether neo's worker is still working on a listing (making its key, publishing, retiring).
func registryBusy(state string) bool {
	return state == registryPreparing || state == registryPublishing || state == registryRetiring
}

// registryPending is whether neo's worker has yet to finish with the listing l: it is busy with it, or the check
// that answered queued (a new run) has not run, so the listing was not checked after before, the listing as it
// stood ahead of the check. neo queues a check and answers the listing as it stands; its worker runs it a moment
// later and moves checkedAt.
func registryPending(before, queued *api.RegistryListing) func(*api.RegistryListing) bool {
	return func(l *api.RegistryListing) bool {
		if registryBusy(l.State) {
			return true
		}
		return queued != nil && queued.RunID != "" && queued.RunID != before.RunID &&
			!l.CheckedAt.After(before.CheckedAt)
	}
}

func (c *cli) domainsRegistryCmd() *cobra.Command {
	var on, acceptTerms, off, check, asJSON bool
	var wait time.Duration
	cmd := &cobra.Command{
		Use:   "registry [domain]",
		Short: "Show or change a domain's listing in the MCP Registry",
		Long: `Show a domain's listing in the official MCP Registry, or turn it on or off. neo publishes the listing under
the domain's own name (com.example/mcp for example.com), with the domain's agent address as its endpoint, and keeps it
current. The domain proves the name with a DNS TXT record, which this command prints while neo waits for it.

Name the domain by its host, its agent address name or its id; without one, the sign-in's default domain is used.

Turning the listing on (--on) publishes it for the domain's business and accepts the registry's terms on its
behalf: what is published is public and cannot be withdrawn. It needs --accept-terms and a sign-in (neomcps login),
since only a person can accept the terms; an API key can show, check and turn a listing off, never on. Turning it on
or off and checking it need the permission domain.live.toggle (owners and admins); showing it, domain.connect.read.

With --wait, the command waits for neo to finish what it is doing (making the listing's key, checking the DNS record
and the registry, publishing, removing it) and then prints the listing, such as the TXT record to add.`,
		Example: `  neomcps domains registry shop.wrenslot.test
  neomcps domains registry shop.wrenslot.test --on --accept-terms --wait 2m
  neomcps domains registry shop.wrenslot.test --check --wait 2m
  neomcps domains registry shop.wrenslot.test --off`,
		Args: maxArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if n := countTrue(on, off, check); n > 1 {
				return usageError{cmd: cmd, err: errors.New("choose one of --on, --off and --check")}
			}
			if acceptTerms && !on {
				return usageError{cmd: cmd, err: errors.New("--accept-terms goes with --on")}
			}
			if wait < 0 {
				return usageError{cmd: cmd, err: errors.New("--wait cannot be negative")}
			}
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
				return usageError{cmd: cmd, err: errors.New("name the domain: neomcps domains list shows them")}
			}
			if on && creds.Profile == nil {
				return errors.New("turning a listing on accepts the registry's terms for the business, which only a " +
					"person can do: sign in with neomcps login and run the command again (an API key can show, " +
					"check and turn a listing off)")
			}
			ctx := cmd.Context()
			domain, err := c.findDomain(ctx, client, creds, want)
			if err != nil {
				return err
			}
			l, resp, err := client.GetRegistryListing(ctx, domain.Slug)
			if err != nil {
				return err
			}
			before := l
			switch {
			case on && !acceptTerms:
				return errors.New(termsNotice(domain.Host, l.TermsURL))
			case on:
				l, resp, err = client.UpdateRegistryListing(ctx, domain.Slug,
					&api.UpdateRegistryListingBody{Enabled: api.Ptr(true), AcceptTerms: api.Ptr(true)}, nil)
			case off:
				l, resp, err = client.UpdateRegistryListing(ctx, domain.Slug,
					&api.UpdateRegistryListingBody{Enabled: api.Ptr(false)}, nil)
			case check:
				l, resp, err = client.CheckRegistryListing(ctx, domain.Slug, &api.CheckRegistryListingBody{}, nil)
			}
			if err != nil {
				return err
			}
			body := resp.Body
			var queued *api.RegistryListing
			if check {
				queued = l
			}
			if pending := registryPending(before, queued); wait > 0 && pending(l) {
				if l, body, err = c.waitForListing(ctx, client, domain, l, wait, pending); err != nil {
					return err
				}
			}
			if asJSON {
				return writeBody(c.o.Stdout, body)
			}
			return printListing(c.o.Stdout, domain, l)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&on, "on", false, "turn the listing on (with --accept-terms)")
	f.BoolVar(&acceptTerms, "accept-terms", false, "accept the registry's terms on the business's behalf")
	f.BoolVar(&off, "off", false, "turn the listing off: neo removes it from the registry")
	f.BoolVar(&check, "check", false, "read the DNS record and the registry again now")
	f.DurationVar(&wait, "wait", 0, "wait up to this long for neo to finish what it is doing (0: do not wait)")
	f.BoolVar(&asJSON, "json", false, "print neo's JSON listing")
	return cmd
}

// countTrue is how many of bs are set.
func countTrue(bs ...bool) int {
	n := 0
	for _, b := range bs {
		if b {
			n++
		}
	}
	return n
}

// termsNotice is what turning a listing on means, said before the person accepts it (the console's consent dialog).
func termsNotice(host, termsURL string) string {
	terms := "Read the registry's terms" + termsAt(termsURL)
	return fmt.Sprintf("turning the listing on publishes it for %s and accepts the registry's terms on its behalf. "+
		"What is published is public and cannot be withdrawn: the registry keeps it under a public-domain dedication. "+
		"%s, and only continue if you can agree to this for %s: run the command again with --accept-terms",
		host, terms, host)
}

// termsAt is " at <url>" for the registry's terms, "" without one.
func termsAt(termsURL string) string {
	if termsURL == "" {
		return ""
	}
	return " at " + termsURL
}

// findDomain is the domain of the credential's organization that want names: its host, agent address name (front
// slug) or id. Drafts are never listed.
func (c *cli) findDomain(ctx context.Context, client *api.Client, creds *auth.Credentials, want string) (*api.Domain,
	error) {
	org, err := orgID(ctx, client, creds)
	if err != nil {
		return nil, err
	}
	params := &api.ListDomainsParams{}
	for {
		page, _, err := client.ListDomains(ctx, org, params)
		if err != nil {
			return nil, err
		}
		for i, d := range page.Domains {
			if d.ID == want || strings.EqualFold(d.Host, want) || d.Slug == want {
				return &page.Domains[i], nil
			}
		}
		if page.NextPageToken == "" || page.NextPageToken == params.PageToken {
			break
		}
		params.PageToken = page.NextPageToken
	}
	return nil, fmt.Errorf("the credential does not reach the domain %s: neomcps domains list shows the ones it does",
		want)
}

// waitForListing reads the listing while pending says neo's worker is not done with it, up to wait, and returns its
// last answer. Its progress is shown on standard error when that is a terminal.
func (c *cli) waitForListing(ctx context.Context, client *api.Client, domain *api.Domain, l *api.RegistryListing,
	wait time.Duration, pending func(*api.RegistryListing) bool) (*api.RegistryListing, []byte, error) {
	var p *progress
	if c.o.IsTerminal(c.o.Stderr) {
		p = &progress{w: c.o.Stderr}
	}
	defer p.clear()
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var body []byte
	for pending(l) {
		p.show(listingHeadline(domain, l))
		err := c.o.Sleep(waitCtx, registryPollInterval)
		var next *api.RegistryListing
		var resp *api.Response
		if err == nil {
			next, resp, err = client.GetRegistryListing(waitCtx, domain.Slug)
		}
		if err != nil {
			if ctx.Err() == nil && errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				return nil, nil, fmt.Errorf("neo is still working on the listing of %s after %s (%s): run neomcps "+
					"domains registry %s to see it", domain.Host, wait, stillDoing(l), domain.Host)
			}
			return nil, nil, err
		}
		l, body = next, resp.Body
	}
	return l, body, nil
}

// stillDoing is what neo's worker has yet to finish with l, for a wait that ran out: its state while it is busy,
// otherwise the check it has not run.
func stillDoing(l *api.RegistryListing) string {
	if registryBusy(l.State) {
		return l.State
	}
	return "the check has not run yet"
}

// listingHeadline is the listing's state in words, as the console says it.
func listingHeadline(domain *api.Domain, l *api.RegistryListing) string {
	switch {
	case !l.Available && !l.Enabled:
		return "Registry listings are not available here yet."
	case l.State == registryOff:
		return "Not listed."
	case l.State == registryPreparing:
		return "Preparing your DNS record."
	case l.State == registryWaitingDNS:
		return "Waiting for the DNS record. Changes can take a few minutes to show."
	case l.State == registryPublishing:
		return "Publishing your listing."
	case l.State == registryListed:
		out := "Listed as " + l.ServerName
		if l.PublishedVersion != "" {
			out += ", version " + l.PublishedVersion
		}
		if !l.PublishedAt.IsZero() {
			out += ", published " + l.PublishedAt.UTC().Format("2006-01-02 15:04 UTC")
		}
		return out + "."
	case l.State == registryRetiring:
		return "Removing your listing. Keep the DNS record until this is done."
	case l.State == registryPaused:
		return "Paused: the listing is marked unavailable in the registry."
	default:
		return "The listing is " + strings.ReplaceAll(l.State, "_", " ") + "."
	}
}

// registryReason is a listing's reason in words, as the console says it; "" for none.
func registryReason(domain *api.Domain, l *api.RegistryListing) string {
	switch l.Reason {
	case "":
		return ""
	case "address_off":
		return "Not listed while your agent address is turned off."
	case "mcp_off":
		return "Not listed while MCP is turned off in Actions."
	case "no_tools":
		return "Not listed until your MCP server has at least one tool."
	case "description_missing":
		return "Add a description to your MCP server in Actions to list it."
	case "not_verified":
		return "Verify " + domain.Host + " to list it."
	case "dns_name_is_alias":
		return l.DNSName + " points to another service, so it cannot hold this record. Verify the whole domain to " +
			"list it."
	case "dns_record_missing":
		return "The DNS record is gone, so neo cannot update the listing. Add it again to continue."
	case "publish_delayed":
		return "Your listing is in line and will be published soon."
	case "registry_unavailable":
		return "The registry could not be reached. neo will try again."
	case "registry_refused":
		out := "The registry did not accept the listing."
		if l.RegistryCode != "" {
			out += " Its code: " + l.RegistryCode + "."
		}
		return out
	case "name_taken":
		return l.ServerName + " is already published in the registry by someone else with access to your DNS. neo " +
			"will not change it."
	case "removed_by_registry":
		return "The registry removed this listing. neo will not publish it again. Contact the registry to ask why."
	case "registry_hold":
		return "The registry put this listing on hold. neo cannot change it."
	case "namespace_blocked":
		return "The registry does not accept listings for " + domain.Host + "."
	case "sync_failed":
		return "neo could not finish checking your listing. It will try again."
	default:
		return "Reason: " + l.Reason + "."
	}
}

// printListing writes the listing in words: its state, what it says, and the DNS records to add or remove.
func printListing(w io.Writer, domain *api.Domain, l *api.RegistryListing) error {
	pf := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	pf("MCP Registry listing of %s: %s\n", domain.Host, listingHeadline(domain, l))
	if r := registryReason(domain, l); r != "" {
		pf("%s\n", r)
	}
	if !l.Available && !l.Enabled {
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	row := func(k, v string) {
		if v != "" {
			_, _ = fmt.Fprintf(tw, "  %s\t%s\n", k, v)
		}
	}
	row("Name", l.ServerName)
	row("Title", l.Title)
	row("Description", l.Description)
	row("Endpoint", l.RemoteURL)
	if l.RegistryURL != "" {
		row("In the registry", l.RegistryURL)
	}
	if !l.CheckedAt.IsZero() {
		row("Checked", l.CheckedAt.UTC().Format("2006-01-02 15:04 UTC"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	record := func(title, value string) {
		pf("\n%s\n", title)
		rec := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		name := l.DNSName
		if l.DNSAtRoot {
			name += " (the domain itself; most DNS providers call it @)"
		}
		_, _ = fmt.Fprintf(rec, "  Type\tTXT\n  Name\t%s\n  Value\t%s\n", name, value)
		_ = rec.Flush()
	}
	switch {
	case l.State == registryWaitingDNS && l.DNSValue != "":
		record("Add this TXT record to "+l.DNSName+", then check it with: neomcps domains registry "+domain.Host+
			" --check", l.DNSValue)
	case l.State == registryOff && l.Available:
		pf("\nTo list it, read the registry's terms%s, then: neomcps domains registry %s --on --accept-terms\n",
			termsAt(l.TermsURL), domain.Host)
	}
	switch l.KeyRotation {
	case registryPreparing:
		pf("\nKey replacement: making the new key.\n")
	case registryWaitingDNS:
		record("Key replacement: add this second TXT record to "+l.DNSName+". Keep the current record until neo "+
			"confirms the new key.", l.NextDNSValue)
	case "remove_old":
		record("The new key is in use. Remove this old TXT record from "+l.DNSName+":", l.OldDNSValue)
	}
	return nil
}
