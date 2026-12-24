// Package buildinfo describes the running binary: the version, commit and build date that main receives from the
// linker (-ldflags "-X main.version=... -X main.commit=... -X main.date=...") and hands to the commands.
package buildinfo

import "fmt"

// Info is the binary's build metadata. The zero value is a development build.
type Info struct {
	Version string
	Commit  string
	Date    string
}

// Normalize fills the fields a development build leaves empty.
func (i Info) Normalize() Info {
	if i.Version == "" {
		i.Version = "dev"
	}
	if i.Commit == "" {
		i.Commit = "none"
	}
	if i.Date == "" {
		i.Date = "unknown"
	}
	return i
}

// UserAgent is the User-Agent neomcps sends: neomcps-cli/<version>.
func (i Info) UserAgent() string { return "neomcps-cli/" + i.Normalize().Version }

// String is the line `neomcps version` prints.
func (i Info) String() string {
	n := i.Normalize()
	return fmt.Sprintf("neomcps version %s (commit %s, built %s)", n.Version, n.Commit, n.Date)
}
