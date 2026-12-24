package commands

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/store"
)

func (c *cli) logoutCmd() *cobra.Command {
	var all, local bool
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Sign out: end the sign-in and delete it from this machine",
		Long: `Sign out of the selected sign-in (or the one --profile or --org names), or of every sign-in with --all.

neomcps asks neo to end the sign-in, then deletes its tokens and its profile. When neo cannot be reached nothing is
deleted, so you can try again.

With --local neomcps deletes the sign-in from this machine without asking neo: use it for a host that no longer
answers. The connection then stays live in neo until it expires or you disconnect it in the app, under Account,
Integrations. NEOMCPS_API_KEY is not affected: an API key is revoked in the app.`,
		Example: `  neomcps logout
  neomcps logout --org wrenslot
  neomcps logout --all
  neomcps logout --local --profile wrenslot@app.neo.localhost:24030`,
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if all && (c.profile != "" || c.org != "") {
				return usageError{cmd: cmd, err: errors.New("--all signs out of every sign-in: leave out --profile " +
					"and --org")}
			}
			r, err := c.resolver()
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
			names := cfg.Names()
			if all && len(names) == 0 {
				_, _ = fmt.Fprintln(c.o.Stderr, "There are no sign-ins on this machine.")
				return nil
			}
			if !all {
				name, err := c.selectedProfile(r, cfg)
				if err != nil {
					return err
				}
				names = []string{name}
			}
			var errs []error
			for _, name := range names {
				p, _ := cfg.Profile(name)
				if local {
					if err := c.forget(r, p); err != nil {
						errs = append(errs, fmt.Errorf("deleting %s from this machine: %w", name, err))
						continue
					}
					cfg.DeleteProfile(name)
					_, _ = fmt.Fprintf(c.o.Stdout, "Deleted %s (%s on %s) from this machine. Its connection stays "+
						"live until it expires: disconnect it at %s/account/integrations.\n", name, p.OrgName, p.Host,
						p.Host)
					continue
				}
				if err := c.signOut(cmd, r, p); err != nil {
					errs = append(errs, fmt.Errorf("signing out of %s: %w; it is kept, so you can try again, or "+
						"delete it from this machine only with neomcps logout --local", name, err))
					continue
				}
				cfg.DeleteProfile(name)
				_, _ = fmt.Fprintf(c.o.Stdout, "Signed out of %s (%s on %s).\n", name, p.OrgName, p.Host)
			}
			if err := r.Dir.SaveConfig(cfg); err != nil {
				return err
			}
			return errors.Join(errs...)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "sign out of every sign-in on this machine")
	cmd.Flags().BoolVar(&local, "local", false, "delete the sign-in from this machine only, without asking neo to "+
		"end it")
	return cmd
}

// selectedProfile is the name of the profile --profile or --org names, else of the selected one.
func (c *cli) selectedProfile(r auth.Resolver, cfg *store.Config) (string, error) {
	host, err := r.HostOrDefault(c.selection())
	if err != nil {
		return "", err
	}
	name := c.profile
	switch {
	case name != "" && c.org != "":
		return "", errors.New("--profile and --org both choose a sign-in: give one of them")
	case c.org != "":
		name = auth.ProfileName(c.org, host)
	case name == "":
		name = cfg.Current()
	}
	if _, ok := cfg.Profile(name); !ok {
		detail := "there is no sign-in on this machine"
		if name != "" {
			detail = "there is no sign-in " + name + ": neomcps org list shows them"
		}
		return "", &auth.NoCredentialsError{Host: host.String(), Detail: detail}
	}
	return name, nil
}

func (c *cli) signOut(cmd *cobra.Command, r auth.Resolver, p store.Profile) error {
	tokens, err := r.Dir.Tokens(p.Storage)
	if err != nil {
		return err
	}
	return r.OAuth.SignOut(cmd.Context(), p, tokens)
}

// forget deletes a sign-in's tokens from this machine without asking neo to end it.
func (c *cli) forget(r auth.Resolver, p store.Profile) error {
	tokens, err := r.Dir.Tokens(p.Storage)
	if err != nil {
		return err
	}
	return tokens.Delete(p.Item())
}
