package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
)

// result is what one run of neomcps did.
type result struct {
	args           []string
	code           int
	stdout, stderr string
	// secret marks a standard output that holds a token (auth token): it is never shown.
	secret bool
}

// fail is an error about r that shows what it printed (never a secret standard output).
func (r result) fail(format string, args ...any) error {
	var b strings.Builder
	b.WriteString(fmt.Sprintf(format, args...))
	fmt.Fprintf(&b, "\nneomcps %s: exit status %d", strings.Join(r.args, " "), r.code)
	for _, out := range []struct{ name, text string }{{"standard output", r.stdout}, {"standard error", r.stderr}} {
		switch {
		case out.text == "":
		case out.name == "standard output" && r.secret:
			b.WriteString("\n" + out.name + ": (not shown: it holds a token)")
		default:
			b.WriteString("\n" + out.name + ":\n  " + strings.ReplaceAll(strings.TrimRight(out.text, "\n"), "\n", "\n  "))
		}
	}
	return errors.New(b.String())
}

// commandContext is exec.CommandContext whose cancellation interrupts the command, as Ctrl-C would, so neomcps and
// Node end their sign-ins; one that is still running 10 seconds later is killed.
func commandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	return cmd
}

// exitCode is the exit status of cmd after Run or Wait returned err; -1 when it did not run or a signal ended it.
func exitCode(cmd *exec.Cmd, err error) int {
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}

// neomcps runs the CLI with env and args, waiting for nobody.
func (s *suite) neomcps(env []string, args ...string) result {
	return s.neomcpsContext(s.ctx, env, args...)
}

func (s *suite) neomcpsContext(ctx context.Context, env []string, args ...string) result {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := commandContext(ctx, s.cli, args...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	r := result{args: args, code: exitCode(cmd, err), stdout: stdout.String(), stderr: stderr.String()}
	if cmd.ProcessState == nil && err != nil {
		r.stderr += err.Error()
	}
	return r
}

// errNoApproval ends a sign-in nobody approved in time.
var errNoApproval = errors.New("nobody approved the sign-in in time")

// login runs `neomcps login` against the host, with the tokens in the run's credentials.json, and plays its
// prompts: it echoes what the CLI says, and fails at once when a browser sign-in falls back to a code (the browser
// did not open). A sign-in with a code (device) hands the page that fills in the code to the browser command, or asks
// the person to open it. It waits up to s.wait for the approval.
func (s *suite) login(name string, device bool) (result, error) {
	args := []string{"login", "--read-only", "--insecure-storage", "--host", s.origin.String()}
	if s.org != "" {
		args = append(args, "--org", s.org)
	}
	if device {
		args = append(args, "--device")
	}
	waited, cancelWait := context.WithTimeoutCause(s.ctx, s.wait, errNoApproval)
	defer cancelWait()
	ctx, abort := context.WithCancelCause(waited)
	defer abort(nil)

	// The browser opens before the CLI says it is waiting (it waits up to 3 seconds for the opener first), and a
	// browser command may approve in that time: the wait is announced before the CLI starts. A sign-in with a code
	// announces it once the code is known (handOff).
	if !device {
		s.report("WAIT", name, fmt.Sprintf("approve the sign-in in the browser, up to %s", s.wait))
	}
	prompt := &devicePrompt{}
	var stdout bytes.Buffer
	r, err := s.interactive(ctx, s.cli, args, s.env(), &stdout, func(line string) {
		s.echo(line)
		switch {
		case device:
			if prompt.read(line) {
				s.handOff(name, prompt, abort)
			}
		case strings.HasPrefix(line, "No browser could be opened"):
			abort(fmt.Errorf("the browser did not open, so login fell back to a code: %s", line))
		}
	})
	r.stdout = stdout.String()
	if ctx.Err() != nil {
		cause := context.Cause(ctx)
		switch {
		case s.ctx.Err() != nil:
			cause = errors.New("the run was interrupted")
		case errors.Is(cause, errNoApproval):
			cause = fmt.Errorf("nobody approved the sign-in within %s", s.wait)
		}
		return r, r.fail("%v", cause)
	}
	if err != nil {
		return r, r.fail("%v", err)
	}
	return r, nil
}

// interactive runs name with args and env until it exits or ctx ends, its standard output to stdout, handing each
// line of its standard error to onLine as it comes. Standard error goes to a file, not a pipe: a browser command the
// program starts may keep it open after the program exits, and nothing waits for that.
func (s *suite) interactive(ctx context.Context, name string, args, env []string, stdout io.Writer,
	onLine func(string)) (result, error) {
	f, err := os.CreateTemp(s.tmp, "stderr-")
	if err != nil {
		return result{args: args, code: -1}, err
	}
	defer func() { _ = f.Close() }()
	cmd := commandContext(ctx, name, args...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = stdout, f
	if err := cmd.Start(); err != nil {
		return result{args: args, code: -1, stderr: err.Error()}, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	tail := &lines{fn: onLine}
	read, err := os.Open(f.Name())
	if err != nil {
		return result{args: args, code: -1}, err
	}
	defer func() { _ = read.Close() }()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for done := false; !done; {
		select {
		case err = <-exited:
			done = true
		case <-tick.C:
		}
		_, _ = io.Copy(tail, read)
	}
	r := result{args: args, code: exitCode(cmd, err), stderr: tail.Flush()}
	if cmd.ProcessState != nil {
		err = nil
	}
	return r, err
}

// devicePrompt reads what `neomcps login --device` prints, line by line: the verification page, the code, and the
// page that fills in the code.
type devicePrompt struct {
	uri, code, complete string
	next                string
	done                bool
}

// read takes one line of the prompt and reports, once, when the prompt is complete (the CLI waits for the approval).
func (p *devicePrompt) read(line string) bool {
	t := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(t, "To sign in, open this page in a browser"):
		p.next = "uri"
	case t == "and enter the code:":
		p.next = "code"
	case strings.HasPrefix(t, "Or open ") && strings.HasSuffix(t, ", which fills in the code."):
		p.complete = strings.TrimSuffix(strings.TrimPrefix(t, "Or open "), ", which fills in the code.")
	case strings.Contains(t, "Waiting for you to approve"):
		if !p.done && p.uri != "" && p.code != "" {
			p.done = true
			return true
		}
	case t == "":
	case p.next == "uri":
		p.uri, p.next = t, ""
	case p.next == "code":
		p.code, p.next = t, ""
	}
	return false
}

// handOff gives the person the device code: the page that fills it in goes to the browser command when the
// environment names one, as the CLI hands its sign-in page over; otherwise the person is asked to open the page and
// enter the code. A browser command that cannot start or fails ends the sign-in with its error.
func (s *suite) handOff(name string, p *devicePrompt, abort context.CancelCauseFunc) {
	words, from, err := auth.BrowserCommand(s.getenv)
	switch {
	case err != nil:
		abort(err)
		return
	case words == nil:
		s.report("WAIT", name, fmt.Sprintf("open %s and enter the code %s, up to %s", p.uri, p.code, s.wait))
		return
	case p.complete == "":
		s.report("WAIT", name, fmt.Sprintf("neo sent no page that fills in the code: open %s and enter the code %s, "+
			"up to %s", p.uri, p.code, s.wait))
		return
	}
	s.report("WAIT", name, fmt.Sprintf("approve the code in the browser (%s opens %s), up to %s", from, p.complete,
		s.wait))
	out := &lines{fn: s.echo}
	cmd := exec.Command(words[0], append(words[1:], p.complete)...)
	cmd.Env = s.env()
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Start(); err != nil {
		abort(fmt.Errorf("%s could not be started: %w", from, err))
		return
	}
	go func() {
		err := cmd.Wait()
		out.Flush()
		if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
			abort(fmt.Errorf("%s: %w", from, err))
		}
	}()
}

// files are the run's configuration files, read and written back whole.
type files map[string][]byte

// save reads the configuration directory's files.
func (s *suite) save() (files, error) {
	saved := files{}
	for _, name := range []string{"config.toml", "credentials.json"} {
		b, err := os.ReadFile(filepath.Join(s.home, "neomcps", name))
		if err != nil {
			return nil, err
		}
		saved[name] = b
	}
	return saved, nil
}

// restore writes saved back, readable by this user only.
func (s *suite) restore(saved files) error {
	for name, b := range saved {
		if err := os.WriteFile(filepath.Join(s.home, "neomcps", name), b, 0o600); err != nil {
			return err
		}
	}
	return nil
}
