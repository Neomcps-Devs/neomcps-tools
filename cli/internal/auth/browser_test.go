package auth

import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/neotest"
)

func TestSplitWords(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"  \t\n", nil},
		{"firefox", []string{"firefox"}},
		{"  open  -a\tSafari ", []string{"open", "-a", "Safari"}},
		{`open -a "Google Chrome"`, []string{"open", "-a", "Google Chrome"}},
		{`'/Applications/Wrenslot Browser.app/run' --new-window`, []string{"/Applications/Wrenslot Browser.app/run", "--new-window"}},
		{`wrenslot\ browser`, []string{"wrenslot browser"}},
		{`"say \"hi\" \\ there"`, []string{`say "hi" \ there`}},
		{`'it'\''s'`, []string{"it's"}},
		{`a"b"'c'd`, []string{"abcd"}},
		{`a '' b`, []string{"a", "", "b"}},
		{`'$HOME' "$(date)" ~`, []string{"$HOME", "$(date)", "~"}},
		{"browse # the rest is a comment\nnext", []string{"browse", "next"}},
		{"a#b", []string{"a#b"}},
	} {
		got, err := SplitWords(c.in)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("SplitWords(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	for in, want := range map[string]string{
		`open "Google Chrome`: "a quote is not closed",
		`open 'Safari`:        "a quote is not closed",
		`open \`:              "it ends with a backslash",
	} {
		if _, err := SplitWords(in); err == nil || err.Error() != want {
			t.Errorf("SplitWords(%q) err = %v, want %q", in, err, want)
		}
	}
}

func env(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }

func TestBrowserCommandPrecedence(t *testing.T) {
	for _, c := range []struct {
		vars  map[string]string
		words []string
		from  string
	}{
		{map[string]string{}, nil, ""},
		{map[string]string{EnvSharedBrowser: "firefox --new-tab"}, []string{"firefox", "--new-tab"}, EnvSharedBrowser},
		{map[string]string{EnvBrowser: "wrenslot-approve", EnvSharedBrowser: "firefox"}, []string{"wrenslot-approve"}, EnvBrowser},
		{map[string]string{EnvBrowser: "  ", EnvSharedBrowser: "firefox"}, []string{"firefox"}, EnvSharedBrowser},
	} {
		words, from, err := BrowserCommand(env(c.vars))
		if err != nil || !slices.Equal(words, c.words) || from != c.from {
			t.Errorf("BrowserCommand(%v) = %q, %q, %v; want %q, %q", c.vars, words, from, err, c.words, c.from)
		}
	}
	_, _, err := BrowserCommand(env(map[string]string{EnvBrowser: `open "Google Chrome`, EnvSharedBrowser: "firefox"}))
	if err == nil || err.Error() != "NEOMCPS_BROWSER: a quote is not closed" {
		t.Fatalf("err = %v", err)
	}
}

// envBrowserHelper makes the test binary the person's browser command: approve follows the URL (the synthetic consent
// screen answers at once) to the sign-in's listener, fail exits with status 3, linger runs for 2 seconds.
const envBrowserHelper = "NEOMCPS_TEST_BROWSER"

func TestHelperBrowser(t *testing.T) {
	mode := os.Getenv(envBrowserHelper)
	if mode == "" {
		t.Skip("run as a browser command by the tests of OpenBrowser")
	}
	args := flag.Args()
	u := args[len(args)-1]
	fmt.Printf("browser %s got %d arguments\n", mode, len(args))
	switch mode {
	case "approve":
		if _, err := browse(u); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	case "fail":
		fmt.Fprintln(os.Stderr, "the browser could not open "+u)
		os.Exit(3)
	case "linger":
		time.Sleep(2 * time.Second)
	}
	os.Exit(0)
}

// helperBrowser is a browser variable's value that runs TestHelperBrowser in mode, with extra arguments before the
// URL; the test binary's path is quoted, as a path with spaces would need.
func helperBrowser(t *testing.T, mode string) string {
	t.Helper()
	t.Setenv(envBrowserHelper, mode)
	return "'" + strings.ReplaceAll(os.Args[0], "'", `'\''`) + "' -test.run=^TestHelperBrowser$ -test.count=1 --"
}

func TestOpenBrowserRunsTheNamedCommand(t *testing.T) {
	srv := testServer(t)
	var out strings.Builder
	prompt := &strings.Builder{}
	vars := map[string]string{EnvBrowser: helperBrowser(t, "approve"), EnvSharedBrowser: "/nonexistent/browser"}
	r, err := newTestClient().Login(context.Background(), discover(t, srv.URL), LoginOptions{
		OpenBrowser: func(u string) error { return OpenBrowser(env(vars), &out, u) },
		Prompt:      prompt,
	})
	if err != nil {
		t.Fatalf("login: %v\nbrowser output: %s\nprompt: %s", err, out.String(), prompt.String())
	}
	if r.Tokens.AccessToken == "" || len(srv.AuthorizeRequests()) != 1 {
		t.Fatalf("authorize requests %d", len(srv.AuthorizeRequests()))
	}
	// The command's own words, then the URL as the last argument; its output goes where OpenBrowser was told.
	if !strings.Contains(out.String(), "browser approve got 1 arguments\n") {
		t.Fatalf("browser output = %q", out.String())
	}
	if strings.Contains(prompt.String(), "No browser could be opened") {
		t.Fatalf("prompt = %q", prompt.String())
	}
}

func TestOpenBrowserReadsBrowserWithoutNeomcpsBrowser(t *testing.T) {
	srv := testServer(t)
	var out strings.Builder
	vars := map[string]string{EnvSharedBrowser: helperBrowser(t, "approve")}
	if _, err := newTestClient().Login(context.Background(), discover(t, srv.URL), LoginOptions{
		OpenBrowser: func(u string) error { return OpenBrowser(env(vars), &out, u) },
	}); err != nil {
		t.Fatalf("login: %v\nbrowser output: %s", err, out.String())
	}
	if len(srv.AuthorizeRequests()) != 1 {
		t.Fatalf("authorize requests %d", len(srv.AuthorizeRequests()))
	}
}

func TestLoginFallsBackToACodeWhenTheBrowserCommandFails(t *testing.T) {
	for _, c := range []struct {
		name, value, reason string
	}{
		{"exits with an error", "", "NEOMCPS_BROWSER: exit status 3"},
		{"cannot start", "/nonexistent/wrenslot-browser", "NEOMCPS_BROWSER: fork/exec /nonexistent/wrenslot-browser"},
		{"cannot be split", `open "Google Chrome`, "NEOMCPS_BROWSER: a quote is not closed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := testServer(t)
			value := c.value
			if value == "" {
				value = helperBrowser(t, "fail")
			}
			var out, prompt strings.Builder
			vars := map[string]string{EnvBrowser: value}
			_, err := newTestClient().Login(context.Background(), discover(t, srv.URL), LoginOptions{
				OpenBrowser: func(u string) error { return OpenBrowser(env(vars), &out, u) },
				Prompt:      &prompt,
				Sleep:       func(context.Context, time.Duration) error { return nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(prompt.String(), "No browser could be opened ("+c.reason) ||
				!strings.Contains(prompt.String(), "\n  "+neotest.UserCode+"\n") {
				t.Fatalf("prompt = %q", prompt.String())
			}
			if len(srv.AuthorizeRequests()) != 0 {
				t.Fatal("the failed browser reached neo")
			}
		})
	}
}

func TestOpenBrowserStopsWaitingForACommandThatKeepsRunning(t *testing.T) {
	grace := openerGrace
	openerGrace = 200 * time.Millisecond
	t.Cleanup(func() { openerGrace = grace })
	vars := map[string]string{EnvBrowser: helperBrowser(t, "linger")}
	start := time.Now()
	if err := OpenBrowser(env(vars), nil, "http://127.0.0.1:1/oauth/authorize"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 5*openerGrace {
		t.Fatalf("OpenBrowser waited %s", d)
	}
}

func TestOpenBrowserWithoutADisplay(t *testing.T) {
	if _, err := systemOpener(env(map[string]string{}), "http://127.0.0.1:1/"); err != nil {
		if err.Error() != "no graphical display" {
			t.Fatal(err)
		}
		return
	}
	// macOS and Windows hand the URL to the desktop, which has no display variables.
}
