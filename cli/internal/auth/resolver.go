package auth

import (
	"errors"
	"fmt"
	"net/url"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/store"
)

// ProfileName is the name of the profile of the organization slug on host: the slug on neo's own host, otherwise
// <slug>@<host and port>, so one slug on two stacks never collides.
func ProfileName(slug string, host *url.URL) string {
	if host.String() == DefaultHost {
		return slug
	}
	return slug + "@" + host.Host
}

// LoginCommand is the command that signs in to the organization slug on host.
func LoginCommand(slug string, host *url.URL) string {
	cmd := "neomcps login"
	if slug != "" {
		cmd += " --org " + slug
	}
	if host.String() != DefaultHost {
		cmd += " --host " + host.String()
	}
	return cmd
}

// Selection is what the command line names: --host, and --profile or --org.
type Selection struct {
	Host    string
	Profile string
	Org     string
}

// Credentials is the credential an invocation uses and the host it goes to.
type Credentials struct {
	Host     *url.URL
	Provider Provider
	// Profile is the sign-in the credential comes from; nil for NEOMCPS_API_KEY.
	Profile *store.Profile
}

// Resolver finds the credential of an invocation in the order of spec/credentials.md: an explicit --profile or
// --org, then NEOMCPS_API_KEY, then the current profile. The first present is used and nothing later is read. The
// host is --host, then NEOMCPS_HOST, then the profile's host (not with NEOMCPS_API_KEY), then DefaultHost; a
// profile is only used on the host that issued it.
type Resolver struct {
	// Getenv reads the environment (os.Getenv; a map lookup in tests).
	Getenv func(string) string
	// Dir is the configuration directory.
	Dir store.Dir
	// OAuth renews sign-ins.
	OAuth *OAuthClient
}

// Host is the host s names: --host, else NEOMCPS_HOST, else nil.
func (r Resolver) Host(s Selection) (*url.URL, error) {
	raw := s.Host
	if raw == "" {
		raw = r.Getenv(EnvHost)
	}
	if raw == "" {
		return nil, nil
	}
	return ParseHost(raw)
}

// HostOrDefault is Host, or DefaultHost when s names none.
func (r Resolver) HostOrDefault(s Selection) (*url.URL, error) {
	h, err := r.Host(s)
	if err != nil || h != nil {
		return h, err
	}
	return ParseHost(DefaultHost)
}

// Resolve returns the credential of s, or an error matching ErrNoCredentials when there is none.
func (r Resolver) Resolve(s Selection) (*Credentials, error) {
	if s.Profile != "" && s.Org != "" {
		return nil, errors.New("--profile and --org both choose a sign-in: give one of them")
	}
	explicit, err := r.Host(s)
	if err != nil {
		return nil, err
	}
	if s.Profile != "" || s.Org != "" {
		host, err := r.HostOrDefault(s)
		if err != nil {
			return nil, err
		}
		name := s.Profile
		if name == "" {
			name = ProfileName(s.Org, host)
		}
		cfg, err := r.Dir.LoadConfig()
		if err != nil {
			return nil, err
		}
		p, ok := cfg.Profile(name)
		if !ok {
			return nil, &NoCredentialsError{Host: host.String(), Detail: fmt.Sprintf("there is no sign-in %s: run `%s`",
				name, LoginCommand(s.Org, host))}
		}
		return r.session(p, explicit)
	}
	if key := r.Getenv(EnvAPIKey); key != "" {
		k, err := NewAPIKey(key, EnvAPIKey)
		if err != nil {
			return nil, err
		}
		host, err := r.HostOrDefault(s)
		if err != nil {
			return nil, err
		}
		return &Credentials{Host: host, Provider: k}, nil
	}
	cfg, err := r.Dir.LoadConfig()
	if err != nil {
		return nil, err
	}
	p, ok := cfg.Profile(cfg.Current())
	if !ok {
		host, err := r.HostOrDefault(s)
		if err != nil {
			return nil, err
		}
		return nil, &NoCredentialsError{Host: host.String()}
	}
	return r.session(p, explicit)
}

// session is the credential of profile p; explicit is the host the command line named, if any.
func (r Resolver) session(p store.Profile, explicit *url.URL) (*Credentials, error) {
	host, err := ParseHost(p.Host)
	if err != nil {
		return nil, fmt.Errorf("profile %s in %s: %w", p.Name, r.Dir.File(store.ConfigFile), err)
	}
	if explicit != nil && explicit.String() != host.String() {
		return nil, &NoCredentialsError{Host: explicit.String(), Detail: fmt.Sprintf(
			"the sign-in %s is for %s: run `%s`, or choose another sign-in with --profile", p.Name, host,
			LoginCommand(p.OrgSlug, explicit))}
	}
	tokens, err := r.Dir.Tokens(p.Storage)
	if err != nil {
		return nil, err
	}
	return &Credentials{Host: host, Provider: NewSession(p, host, r.Dir, tokens, r.OAuth), Profile: &p}, nil
}
