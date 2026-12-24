package auth

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// The variables that name the command opening a page for the person, first set wins: neomcps's own, then the one
// every tool that opens a browser reads (gh reads GH_BROWSER, then BROWSER, the same way).
const (
	EnvBrowser       = "NEOMCPS_BROWSER"
	EnvSharedBrowser = "BROWSER"
)

// openerGrace is how long OpenBrowser waits for the opener to exit. Openers that hand the URL to a desktop exit at
// once, and their status says whether a browser opened; xdg-open without a desktop environment runs the browser
// itself and exits only when it closes, so an opener still running after this has started one. A variable for the
// tests.
var openerGrace = 3 * time.Second

// OpenBrowser opens url for the person. The command NEOMCPS_BROWSER names, else BROWSER, runs with url as its last
// argument and its output on output; without either the system's default browser opens. getenv reads the
// environment. It fails when the command cannot be started or exits with an error within a few seconds (as does the
// system's opener, and there is no display on Linux), so login signs in with a code instead.
func OpenBrowser(getenv func(string) string, output io.Writer, url string) error {
	words, from, err := BrowserCommand(getenv)
	if err != nil {
		return err
	}
	if words == nil {
		cmd, err := systemOpener(getenv, url)
		if err != nil {
			return err
		}
		return startAndWait(cmd)
	}
	cmd := exec.Command(words[0], append(words[1:], url)...)
	cmd.Stdout, cmd.Stderr = output, output
	if err := startAndWait(cmd); err != nil {
		return fmt.Errorf("%s: %w", from, err)
	}
	return nil
}

// BrowserCommand is the command that opens a page for the person, as words, and the variable that named it:
// NEOMCPS_BROWSER, else BROWSER. A value is split into words the way gh splits its browser variables (SplitWords),
// and no shell runs it. words is nil when neither variable names a command, for the system's default browser.
func BrowserCommand(getenv func(string) string) (words []string, from string, err error) {
	for _, name := range []string{EnvBrowser, EnvSharedBrowser} {
		words, err := SplitWords(getenv(name))
		if err != nil {
			return nil, name, fmt.Errorf("%s: %w", name, err)
		}
		if len(words) > 0 {
			return words, name, nil
		}
	}
	return nil, "", nil
}

// SplitWords splits s into words as a POSIX shell would, and as gh does (google/shlex): space, tab and newline
// separate words; single quotes keep everything inside them; double quotes keep everything but a backslash, which
// keeps the character after it; outside quotes a backslash keeps the character after it; a # that starts a word
// comments out the rest of the line. Nothing is expanded. It fails on an unclosed quote or a trailing backslash.
func SplitWords(s string) ([]string, error) {
	const (
		none = iota
		single
		double
	)
	var (
		words   []string
		word    strings.Builder
		inWord  bool
		quote   = none
		escaped bool
		comment bool
	)
	for _, r := range s {
		switch {
		case comment:
			comment = r != '\n'
		case escaped:
			word.WriteRune(r)
			escaped = false
		case quote == single:
			if r == '\'' {
				quote = none
			} else {
				word.WriteRune(r)
			}
		case quote == double:
			switch r {
			case '"':
				quote = none
			case '\\':
				escaped = true
			default:
				word.WriteRune(r)
			}
		case r == ' ' || r == '\t' || r == '\r' || r == '\n':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		case r == '#' && !inWord:
			comment = true
		default:
			inWord = true
			switch r {
			case '\\':
				escaped = true
			case '\'':
				quote = single
			case '"':
				quote = double
			default:
				word.WriteRune(r)
			}
		}
	}
	switch {
	case quote != none:
		return nil, errors.New("a quote is not closed")
	case escaped:
		return nil, errors.New("it ends with a backslash")
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}

// systemOpener is the command that hands url to the system's default browser.
func systemOpener(getenv func(string) string, url string) (*exec.Cmd, error) {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url), nil
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url), nil
	}
	if getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" {
		return nil, errors.New("no graphical display")
	}
	return exec.Command("xdg-open", url), nil
}

// startAndWait starts cmd and waits openerGrace for it to exit: its error then, or nil when it is still running.
func startAndWait(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t := time.NewTimer(openerGrace)
	defer t.Stop()
	select {
	case err := <-exited:
		return err
	case <-t.C:
		return nil
	}
}
