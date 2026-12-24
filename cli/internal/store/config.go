package store

import (
	"fmt"
	"slices"
	"time"
)

// configHeader opens every config.toml neomcps writes.
const configHeader = "# Written by neomcps. Tokens are not in this file.\n"

// Profile is one sign-in: a [profiles.<name>] table of config.toml. It holds no secret; the tokens are in the store
// Storage names, under Item().
type Profile struct {
	// Name is the table's name: the organization's slug, or <slug>@<host:port> on another host than neo's.
	Name string
	// Host is the origin the grant was issued by.
	Host string
	// OrgID, OrgSlug and OrgName are the grant's organization (GET /v1/access/current).
	OrgID   string
	OrgSlug string
	OrgName string
	// Account is the person the grant acts as.
	Account string
	// GrantID is the connection's id; the person sees it under Account, Integrations.
	GrantID string
	// ClientID is the client that signed in, sent again on refresh and revoke.
	ClientID string
	// Audience is api: the REST API.
	Audience string
	// Scopes are the approved permission ids.
	Scopes []string
	// AllDomains and Domains are what the grant reaches, as approved on the consent screen.
	AllDomains bool
	Domains    []string
	// DefaultDomain is the domain product commands use when none is given.
	DefaultDomain string
	// ExpiresAt is the grant's fixed expiry; refreshing never extends it.
	ExpiresAt time.Time
	// Storage is where the tokens are: StorageKeychain or StorageFile.
	Storage string
}

// Item is the name the profile's tokens are stored under.
func (p Profile) Item() string { return Item(p.Host, p.OrgID) }

// Config is config.toml: the selected profile and the profiles. Keys neomcps does not know are kept when it writes
// the file again.
type Config struct {
	doc      *tomlTable
	current  string
	profiles map[string]Profile
}

// LoadConfig reads config.toml; a missing file is an empty configuration.
func (d Dir) LoadConfig() (*Config, error) {
	c := &Config{doc: newTable(), profiles: map[string]Profile{}}
	b, err := d.readFile(ConfigFile)
	if err != nil || b == nil {
		return c, err
	}
	bad := func(err error) (*Config, error) { return nil, fmt.Errorf("%s: %w", d.File(ConfigFile), err) }
	if c.doc, err = parseTOML(b); err != nil {
		return bad(err)
	}
	if v, ok := c.doc.get("current"); ok {
		s, ok := v.(string)
		if !ok {
			return bad(fmt.Errorf("current is not a string"))
		}
		c.current = s
	}
	v, ok := c.doc.get("profiles")
	if !ok {
		return c, nil
	}
	profiles, ok := v.(*tomlTable)
	if !ok {
		return bad(fmt.Errorf("profiles is not a table"))
	}
	for _, name := range profiles.keys {
		t, ok := profiles.vals[name].(*tomlTable)
		if !ok {
			return bad(fmt.Errorf("profiles.%s is not a table", quoteKey(name)))
		}
		p, err := decodeProfile(name, t)
		if err != nil {
			return bad(err)
		}
		c.profiles[name] = p
	}
	return c, nil
}

// SaveConfig writes c to config.toml atomically. Hold Dir.Lock around the load, the change and the save.
func (d Dir) SaveConfig(c *Config) error {
	if c.current == "" {
		c.doc.remove("current")
	} else {
		c.doc.set("current", c.current)
	}
	var profiles *tomlTable
	if v, ok := c.doc.get("profiles"); ok {
		profiles = v.(*tomlTable)
	} else {
		profiles = newTable()
		c.doc.set("profiles", profiles)
	}
	for _, name := range slices.Clone(profiles.keys) {
		if _, ok := c.profiles[name]; !ok {
			profiles.remove(name)
		}
	}
	for _, name := range c.Names() {
		t, ok := profiles.vals[name].(*tomlTable)
		if !ok {
			t = newTable()
			profiles.set(name, t)
		}
		encodeProfile(t, c.profiles[name])
	}
	if len(profiles.keys) == 0 {
		c.doc.remove("profiles")
	}
	return d.writeAtomic(ConfigFile, encodeTOML(c.doc, configHeader))
}

// Current is the selected profile's name ("" when none is).
func (c *Config) Current() string { return c.current }

// SetCurrent selects a profile; "" selects none.
func (c *Config) SetCurrent(name string) { c.current = name }

// Names are the profiles' names, sorted.
func (c *Config) Names() []string {
	names := make([]string, 0, len(c.profiles))
	for n := range c.profiles {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// Profile returns the profile named name.
func (c *Config) Profile(name string) (Profile, bool) {
	p, ok := c.profiles[name]
	return p, ok
}

// SetProfile adds p, or replaces the profile of the same name.
func (c *Config) SetProfile(p Profile) { c.profiles[p.Name] = p }

// DeleteProfile removes a profile, and the selection when it was the selected one.
func (c *Config) DeleteProfile(name string) {
	delete(c.profiles, name)
	if c.current == name {
		c.current = ""
	}
}

func decodeProfile(name string, t *tomlTable) (Profile, error) {
	p := Profile{Name: name}
	var err error
	str := func(key string, dst *string) {
		if err != nil {
			return
		}
		if v, ok := t.get(key); ok {
			s, ok := v.(string)
			if !ok {
				err = fmt.Errorf("profiles.%s.%s is not a string", quoteKey(name), key)
			}
			*dst = s
		}
	}
	strs := func(key string, dst *[]string) {
		if err != nil {
			return
		}
		v, ok := t.get(key)
		if !ok {
			return
		}
		list, ok := v.([]any)
		if !ok {
			err = fmt.Errorf("profiles.%s.%s is not a list of strings", quoteKey(name), key)
			return
		}
		out := make([]string, 0, len(list))
		for _, e := range list {
			s, ok := e.(string)
			if !ok {
				err = fmt.Errorf("profiles.%s.%s is not a list of strings", quoteKey(name), key)
				return
			}
			out = append(out, s)
		}
		*dst = out
	}
	str("host", &p.Host)
	str("org_id", &p.OrgID)
	str("org_slug", &p.OrgSlug)
	str("org_name", &p.OrgName)
	str("account", &p.Account)
	str("grant_id", &p.GrantID)
	str("client_id", &p.ClientID)
	str("audience", &p.Audience)
	strs("scopes", &p.Scopes)
	strs("domains", &p.Domains)
	str("default_domain", &p.DefaultDomain)
	str("storage", &p.Storage)
	if err != nil {
		return Profile{}, err
	}
	if v, ok := t.get("all_domains"); ok {
		b, ok := v.(bool)
		if !ok {
			return Profile{}, fmt.Errorf("profiles.%s.all_domains is not true or false", quoteKey(name))
		}
		p.AllDomains = b
	}
	if v, ok := t.get("expires_at"); ok {
		var s string
		switch v := v.(type) {
		case string:
			s = v
		case tomlDatetime:
			s = string(v)
		default:
			return Profile{}, fmt.Errorf("profiles.%s.expires_at is not a time", quoteKey(name))
		}
		if s != "" {
			at, perr := time.Parse(time.RFC3339, s)
			if perr != nil {
				return Profile{}, fmt.Errorf("profiles.%s.expires_at: %w", quoteKey(name), perr)
			}
			p.ExpiresAt = at
		}
	}
	return p, nil
}

// encodeProfile writes p's keys into t in the order of spec/credentials.md; t's other keys stay.
func encodeProfile(t *tomlTable, p Profile) {
	list := func(ss []string) []any {
		out := make([]any, len(ss))
		for i, s := range ss {
			out[i] = s
		}
		return out
	}
	expires := ""
	if !p.ExpiresAt.IsZero() {
		expires = p.ExpiresAt.UTC().Format(time.RFC3339)
	}
	t.set("host", p.Host)
	t.set("org_id", p.OrgID)
	t.set("org_slug", p.OrgSlug)
	t.set("org_name", p.OrgName)
	t.set("account", p.Account)
	t.set("grant_id", p.GrantID)
	t.set("client_id", p.ClientID)
	t.set("audience", p.Audience)
	t.set("scopes", list(p.Scopes))
	t.set("all_domains", p.AllDomains)
	t.set("domains", list(p.Domains))
	t.set("default_domain", p.DefaultDomain)
	t.set("expires_at", expires)
	t.set("storage", p.Storage)
}
