package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/store"
)

// config is what one run is given.
type config struct {
	host, cli, sdk, node, org string
	wait                      time.Duration
	// environ is the person's environment: the browser variables and NEOMCPS_API_KEY are read from it, and every
	// command the suite runs gets it without the variables that would choose a credential or a configuration.
	environ []string
	out     io.Writer
}

// usageError is a mistake in what the suite was given.
type usageError struct{ error }

// suite is one run: its configuration, the temporary directory, and the tally.
type suite struct {
	config
	ctx    context.Context
	origin *url.URL
	// tmp holds everything the run creates; home is the XDG_CONFIG_HOME of the sign-ins.
	tmp, home string
	getenv    func(string) string
	base      []string
	apiKey    string
	http      *http.Client

	mu                      sync.Mutex
	passed, failed, skipped int
}

// commandTimeout bounds a command that waits for nobody.
const commandTimeout = 2 * time.Minute

// Variables the suite never passes on: they would choose a credential, a host or a configuration other than the
// run's own. The browser variables are passed on; they decide who approves.
var dropped = []string{auth.EnvAPIKey, auth.EnvHost, "NEOMCPS_MCP_KEY", "XDG_CONFIG_HOME"}

// runSuite runs every check against c.host and returns how many failed. Its error is a usageError for a mistake in c,
// or the temporary directory's.
func runSuite(ctx context.Context, c config) (int, error) {
	if !strings.Contains(c.host, "://") {
		return 0, usageError{fmt.Errorf("HOST is neo's app URL with its scheme, such as http://app.neo.localhost:24030, "+
			"not %q", c.host)}
	}
	origin, err := auth.ParseHost(c.host)
	if err != nil {
		return 0, usageError{err}
	}
	if c.wait <= 0 {
		return 0, usageError{errors.New("the wait for an approval must be positive")}
	}
	tmp, err := os.MkdirTemp("", "neomcps-live-")
	if err != nil {
		return 0, err
	}
	s := &suite{config: c, ctx: ctx, origin: origin, tmp: tmp, home: filepath.Join(tmp, "config"),
		http: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	env := map[string]string{}
	for _, kv := range c.environ {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
		if !slices.Contains(dropped, k) {
			s.base = append(s.base, kv)
		}
	}
	s.getenv = func(k string) string { return env[k] }
	s.apiKey = strings.TrimSpace(env[auth.EnvAPIKey])

	s.note("checking the neomcps CLI and the Node SDK against %s", origin)
	s.note("sign-ins are kept in %s (XDG_CONFIG_HOME, --insecure-storage), ended at neo and removed at the end", s.home)
	s.note("approvals: %s; each waits up to %s", s.approver(), c.wait)
	if s.preflight() && s.build() {
		s.browserSignIn()
		s.deviceSignIn()
		s.withAPIKey()
	}
	s.cleanup()
	s.note("%d passed, %d failed, %d skipped", s.passed, s.failed, s.skipped)
	return s.failed, nil
}

// approver says who approves the sign-ins.
func (s *suite) approver() string {
	words, from, err := auth.BrowserCommand(s.getenv)
	switch {
	case err != nil:
		return err.Error() + " (the sign-ins will fail)"
	case words == nil:
		return "you, in the system's browser (set NEOMCPS_BROWSER to name a command that approves)"
	}
	return "the command in " + from
}

// env is the environment of a command the suite runs: the person's, without the dropped variables, with the run's
// configuration directory and extra.
func (s *suite) env(extra ...string) []string {
	return append(slices.Concat(s.base, []string{"XDG_CONFIG_HOME=" + s.home}), extra...)
}

// Reporting. Every line goes through redact, so no token or key reaches the output even by mistake.

func (s *suite) write(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = io.WriteString(s.out, s.redact(text))
}

func (s *suite) note(format string, args ...any) {
	s.write("live: " + fmt.Sprintf(format, args...) + "\n")
}

// report writes a check's line: PASS, FAIL, SKIP or WAIT, the check's name and the detail; further lines of the
// detail are indented.
func (s *suite) report(kind, name, detail string) {
	first, rest, _ := strings.Cut(strings.TrimRight(detail, "\n"), "\n")
	var b strings.Builder
	fmt.Fprintf(&b, "%-4s  %s: %s\n", kind, name, first)
	for line := range strings.Lines(rest) {
		b.WriteString("      " + line)
	}
	if rest != "" && !strings.HasSuffix(rest, "\n") {
		b.WriteString("\n")
	}
	s.write(b.String())
}

// echo writes a line a command printed, indented under the check that ran it.
func (s *suite) echo(line string) { s.write("      | " + line + "\n") }

func (s *suite) count(kind string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch kind {
	case "PASS":
		s.passed++
	case "FAIL":
		s.failed++
	case "SKIP":
		s.skipped++
	}
}

// check runs one check and reports it: PASS with the detail f returns, FAIL with its error. It reports whether the
// check passed.
func (s *suite) check(name string, f func() (string, error)) bool {
	if s.ctx.Err() != nil {
		s.skip(name, "the run was interrupted")
		return false
	}
	detail, err := f()
	if err != nil {
		s.count("FAIL")
		s.report("FAIL", name, err.Error())
		return false
	}
	s.count("PASS")
	s.report("PASS", name, detail)
	return true
}

func (s *suite) skip(name, why string) {
	s.count("SKIP")
	s.report("SKIP", name, why)
}

// skipAll skips the checks named, which need one that did not pass.
func (s *suite) skipAll(names []string, why string) {
	if s.ctx.Err() != nil {
		why = "the run was interrupted"
	}
	for _, name := range names {
		s.skip(name, why)
	}
}

// tokenPattern matches neo's tokens and keys: access, refresh, code and device code tokens, personal and service keys.
var tokenPattern = regexp.MustCompile(`neo_(oat|ort|oac|odc|pat|sa)_[A-Za-z0-9_-]+`)

// redact hides every token and key in text.
func (s *suite) redact(text string) string {
	if s.apiKey != "" {
		text = strings.ReplaceAll(text, s.apiKey, "[NEOMCPS_API_KEY]")
	}
	return tokenPattern.ReplaceAllString(text, "neo_${1}_[redacted]")
}

// leaks says what in the output of r is a secret: a token or key anywhere but in the standard output of a command
// that prints one.
func (s *suite) leaks(r result) error {
	for _, out := range []struct{ name, text string }{{"standard output", r.stdout}, {"standard error", r.stderr}} {
		if out.name == "standard output" && r.secret {
			continue
		}
		if s.apiKey != "" && strings.Contains(out.text, s.apiKey) {
			return r.fail("it printed NEOMCPS_API_KEY on %s", out.name)
		}
		if m := tokenPattern.FindStringSubmatch(out.text); m != nil {
			return r.fail("it printed a token (neo_%s_...) on %s", m[1], out.name)
		}
	}
	return nil
}

// preflight checks that HOST answers as neo before anything else runs.
func (s *suite) preflight() bool {
	return s.check("preflight", func() (string, error) {
		u := s.origin.JoinPath("/.well-known/oauth-protected-resource")
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		resp, err := s.http.Do(req)
		if err != nil {
			return "", fmt.Errorf("neo does not answer at %s: %w", s.origin, err)
		}
		defer func() { _ = resp.Body.Close() }()
		var meta struct {
			Resource string `json:"resource"`
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &meta) != nil {
			return "", fmt.Errorf("%s answered %s, not neo's protected resource metadata", u, resp.Status)
		}
		if meta.Resource != s.origin.String() {
			return "", fmt.Errorf("%s describes the resource %q, not %s: point HOST at neo's app address", u,
				meta.Resource, s.origin)
		}
		return "neo answers at " + s.origin.String(), nil
	})
}

// build builds the CLI into the temporary directory, unless -cli names a binary, and runs `neomcps version`.
func (s *suite) build() bool {
	if s.cli == "" {
		ok := s.check("cli build", func() (string, error) {
			bin := filepath.Join(s.tmp, "bin", "neomcps")
			if filepath.Separator == '\\' {
				bin += ".exe"
			}
			ctx, cancel := context.WithTimeout(s.ctx, 10*time.Minute)
			defer cancel()
			cmd := commandContext(ctx, "go", "build", "-o", bin, "github.com/Neomcps-Devs/neomcps-tools/cli/cmd/neomcps")
			cmd.Env = s.base
			out, err := cmd.CombinedOutput()
			if err != nil {
				return "", fmt.Errorf("go build: %v\n%s", err, out)
			}
			s.cli = bin
			return "built ./cmd/neomcps into " + bin, nil
		})
		if !ok {
			return false
		}
	}
	return s.check("cli version", func() (string, error) {
		r := s.neomcps(s.env(), "version")
		if r.code != 0 || !strings.HasPrefix(r.stdout, "neomcps ") {
			return "", r.fail("neomcps version did not print the version")
		}
		return strings.TrimSpace(r.stdout), nil
	})
}

// cleanup ends every sign-in a failed check left in the configuration directory, then removes the temporary
// directory.
func (s *suite) cleanup() {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), commandTimeout)
	defer cancel()
	if left := s.signIns(); len(left) > 0 && s.cli != "" {
		r := s.neomcpsContext(ctx, s.env(), "logout", "--all")
		if r.code == 0 {
			s.count("PASS")
			s.report("PASS", "cleanup", "signed out of "+strings.Join(left, ", ")+", which failed checks left")
		} else {
			s.count("FAIL")
			s.report("FAIL", "cleanup", r.fail("could not sign out of %s: disconnect them in the app under "+
				"Account, Integrations", strings.Join(left, ", ")).Error())
		}
	}
	if err := os.RemoveAll(s.tmp); err != nil {
		s.count("FAIL")
		s.report("FAIL", "cleanup", fmt.Sprintf("removing %s: %v", s.tmp, err))
		return
	}
	s.note("removed %s", s.tmp)
}

// signIns are the names of the profiles in the run's config.toml.
func (s *suite) signIns() []string {
	cfg, err := store.NewDir(filepath.Join(s.home, "neomcps")).LoadConfig()
	if err != nil {
		return nil
	}
	return cfg.Names()
}

// lines splits what a command writes into lines and hands each to fn, without its line break; Flush hands over a
// last line without one.
type lines struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	fn   func(string)
	text strings.Builder
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf.Write(p)
	l.text.Write(p)
	for {
		i := bytes.IndexByte(l.buf.Bytes(), '\n')
		if i < 0 {
			return len(p), nil
		}
		line := string(bytes.TrimRight(l.buf.Next(i+1), "\r\n"))
		l.fn(line)
	}
}

// Flush hands a last line without a line break to fn, and returns everything written.
func (l *lines) Flush() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buf.Len() > 0 {
		l.fn(l.buf.String())
		l.buf.Reset()
	}
	return l.text.String()
}
