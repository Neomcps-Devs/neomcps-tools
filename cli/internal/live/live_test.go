package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/neotest"
)

// envApprover makes the test binary the person who approves: run as the browser command, it opens its last argument
// at the synthetic neo, which approves at once.
const envApprover = "NEOMCPS_LIVE_TEST_APPROVER"

func TestHelperApprover(t *testing.T) {
	if os.Getenv(envApprover) == "" {
		t.Skip("run as NEOMCPS_BROWSER by TestSuiteAgainstASyntheticNeo")
	}
	args := flag.Args()
	if err := neotest.Approve(args[len(args)-1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// approverEnv makes the test binary the browser command, approving every sign-in at the synthetic neo.
func approverEnv() []string {
	approver := "'" + strings.ReplaceAll(os.Args[0], "'", `'\''`) + "' -test.run=^TestHelperApprover$ --"
	return []string{auth.EnvBrowser + "=" + approver, envApprover + "=1"}
}

// envCLI makes the test binary the neomcps the suite checks when it is run with neomcps's arguments rather than test
// flags (TestMain): it runs the binary envCLI names, and after logout --local prints one line more, so that check
// fails once the sign-in is deleted from this machine (TestSuiteEndsTheGrantWhenLogoutLocalFails).
const envCLI = "NEOMCPS_LIVE_TEST_CLI"

func TestMain(m *testing.M) {
	if cli := os.Getenv(envCLI); cli != "" && len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-test.") {
		os.Exit(faultyLogoutLocal(cli, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func faultyLogoutLocal(cli string, args []string) int {
	cmd := exec.Command(cli, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, envCLI+"=") })
	err := cmd.Run()
	if slices.Equal(args, []string{"logout", "--local"}) {
		fmt.Println("One line more.")
	}
	if cmd.ProcessState == nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return cmd.ProcessState.ExitCode()
}

// testKey has the shape of a neo personal access token; only the synthetic neo accepts it.
const testKey = "neo_pat_0123456789abcdefghijABCDEFGHIJ0123456789abc"

// sdkScript is the SDK part when the SDK is built and Node is installed; otherwise the SDK part is skipped.
func sdkScript(t *testing.T) string {
	script, _ := filepath.Abs("../../../sdk/node/scripts/live.mjs")
	if _, err := os.Stat(filepath.Join(filepath.Dir(script), "..", "dist", "esm", "index.js")); err != nil {
		t.Log("the SDK is not built (bun run build in sdk/node): its part is skipped")
		return ""
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Log("node is not installed: the SDK part is skipped")
		return ""
	}
	return script
}

func TestSuiteAgainstASyntheticNeo(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the CLI and signs in four times")
	}
	srv := neotest.New(t)
	srv.ConfirmDevice = true
	srv.DeviceInterval = 1
	srv.APIKeys = map[string][]string{testKey: neotest.ReadOnly}
	var out bytes.Buffer
	c := config{
		host: srv.URL, sdk: sdkScript(t), node: "node", wait: time.Minute, out: &out,
		environ: slices.Concat(os.Environ(), approverEnv(), []string{auth.EnvAPIKey + "=" + testKey,
			"XDG_CONFIG_HOME=/nonexistent/the-person's-own"}),
	}
	failed, err := runSuite(context.Background(), c)
	t.Log("\n" + out.String())
	if err != nil || failed != 0 {
		t.Fatalf("failed %d, err %v", failed, err)
	}
	text := out.String()
	for _, want := range []string{
		"PASS  preflight:", "PASS  cli build:", "PASS  cli login: Signed in as ana@wrenslot.test.",
		"PASS  cli api GET /v1/access/current:", "PASS  cli auth status:", "PASS  cli org list:",
		"PASS  cli domains list --json:", "PASS  cli auth token --json:", "PASS  cli missing permission:",
		"PASS  cli logout: neo ended the grant", "PASS  cli login --device:", "PASS  cli logout --local:",
		"PASS  cli api key: nothing to sign out:",
		"WAIT  cli login --device: approve the code in the browser (NEOMCPS_BROWSER opens " + srv.URL +
			"/device?user_code=" + neotest.UserCode + ")",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the output lacks %q", want)
		}
	}
	// The wait is announced before the approval, which the test's approver gives before the CLI says it waits.
	if wait, opened := strings.Index(text, "WAIT  cli login: approve the sign-in in the browser"),
		strings.Index(text, "| Opening your browser to sign in to "+srv.URL); wait < 0 || opened < 0 || wait > opened {
		t.Errorf("the WAIT line of cli login (at %d) does not come before the CLI opens the browser (at %d)", wait, opened)
	}
	if c.sdk != "" {
		for _, want := range []string{"PASS  sdk cliProfile:", "PASS  sdk loopback:", "PASS  sdk loopback sign-out:",
			"PASS  sdk device:", "PASS  sdk device sign-out:", "PASS  sdk apiKey:"} {
			if !strings.Contains(text, want) {
				t.Errorf("the output lacks %q", want)
			}
		}
	}
	if strings.Contains(text, testKey) || tokenPattern.MatchString(text) {
		t.Error("the output holds a token or the key")
	}
	// Every grant the run made was ended: the CLI's two, and the SDK's two when its part ran.
	made := 2
	if c.sdk != "" {
		made = 4
	}
	if live, revoked, reused := srv.Grants(); len(live) != 0 || reused || len(revoked) != made {
		t.Errorf("grants live %v, revoked %v, reused %v; want %d revoked", live, revoked, reused, made)
	}
	removed(t, text)
}

// A logout --local that fails its check after deleting the sign-in from this machine: the next check puts the
// sign-in back and ends it at neo, so no grant stays live.
func TestSuiteEndsTheGrantWhenLogoutLocalFails(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the CLI and signs in twice")
	}
	srv := neotest.New(t)
	srv.ConfirmDevice = true
	srv.DeviceInterval = 1
	cli := filepath.Join(t.TempDir(), "neomcps")
	if out, err := exec.Command("go", "build", "-o", cli, "github.com/Neomcps-Devs/neomcps-tools/cli/cmd/neomcps").
		CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	var out bytes.Buffer
	c := config{host: srv.URL, cli: os.Args[0], node: "node", wait: time.Minute, out: &out,
		environ: slices.Concat(os.Environ(), approverEnv(), []string{envCLI + "=" + cli})}
	failed, err := runSuite(context.Background(), c)
	t.Log("\n" + out.String())
	text := out.String()
	if err != nil || failed != 1 || !strings.Contains(text, "FAIL  cli logout --local: logout --local did not say") ||
		strings.Count(text, "PASS  cli logout: neo ended the grant") != 2 {
		t.Fatalf("failed %d, err %v", failed, err)
	}
	if live, revoked, _ := srv.Grants(); len(live) != 0 || len(revoked) != 2 {
		t.Errorf("grants live %v, revoked %v", live, revoked)
	}
	removed(t, text)
}

// removed checks that the run's temporary directory is gone.
func removed(t *testing.T, out string) {
	t.Helper()
	m := regexp.MustCompile(`(?m)^live: removed (.+)$`).FindStringSubmatch(out)
	if m == nil {
		t.Fatal("the run did not say it removed its directory")
	}
	if _, err := os.Stat(m[1]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s is still there: %v", m[1], err)
	}
}

func TestSuiteStopsWhenNeoDoesNotAnswer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := "http://" + ln.Addr().String()
	_ = ln.Close()
	var out bytes.Buffer
	failed, err := runSuite(context.Background(), config{host: host, wait: time.Minute, out: &out, environ: os.Environ()})
	if err != nil || failed != 1 || !strings.Contains(out.String(), "FAIL  preflight: neo does not answer at "+host) ||
		strings.Contains(out.String(), "cli build") {
		t.Fatalf("failed %d, err %v, output:\n%s", failed, err, out.String())
	}
	removed(t, out.String())
}

func TestSuiteRefusesAHostWithoutItsScheme(t *testing.T) {
	for _, host := range []string{"", "app.neo.localhost:24030", "http://wrenslot.test"} {
		_, err := runSuite(context.Background(), config{host: host, wait: time.Minute, out: &bytes.Buffer{}})
		var ue usageError
		if !errors.As(err, &ue) {
			t.Errorf("host %q: err = %v", host, err)
		}
	}
}

// The parser reads the prompt the CLI itself prints.
func TestDevicePrompt(t *testing.T) {
	srv := neotest.New(t)
	u, _ := auth.ParseHost(srv.URL)
	client := auth.NewOAuthClient(nil, "neomcps-live/test", 5*time.Second)
	m, err := client.Discover(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	var prompt bytes.Buffer
	if _, err := client.Login(context.Background(), m, auth.LoginOptions{Device: true, Prompt: &prompt,
		Sleep: func(context.Context, time.Duration) error { return nil }}); err != nil {
		t.Fatal(err)
	}
	p := &devicePrompt{}
	ready := 0
	for line := range strings.Lines(prompt.String()) {
		if p.read(strings.TrimRight(line, "\n")) {
			ready++
		}
	}
	if ready != 1 || p.uri != srv.URL+"/device" || p.code != neotest.UserCode ||
		p.complete != srv.URL+"/device?user_code="+neotest.UserCode {
		t.Fatalf("ready %d, prompt %+v, from:\n%s", ready, p, prompt.String())
	}
}

func TestRedactAndLeaks(t *testing.T) {
	s := &suite{apiKey: testKey}
	text := "key " + testKey + ", token neo_oat_abcDEF012, refresh neo_ort_x-y_z, service neo_sa_q1"
	if got := s.redact(text); got != "key [NEOMCPS_API_KEY], token neo_oat_[redacted], refresh neo_ort_[redacted], "+
		"service neo_sa_[redacted]" {
		t.Fatalf("redact = %q", got)
	}
	if err := s.leaks(result{stdout: "neo_oat_abc", secret: true}); err != nil {
		t.Fatalf("a command that prints a token: %v", err)
	}
	if err := s.leaks(result{stderr: "neo_oat_abc", secret: true}); err == nil ||
		!strings.Contains(err.Error(), "it printed a token (neo_oat_...) on standard error") {
		t.Fatalf("err = %v", err)
	}
	if err := s.leaks(result{stdout: "the key is " + testKey}); err == nil ||
		strings.Contains(err.Error(), testKey[8:]) && !strings.Contains(err.Error(), "NEOMCPS_API_KEY") {
		t.Fatalf("err = %v", err)
	}
}

func TestReportIndentsTheDetail(t *testing.T) {
	var out bytes.Buffer
	s := &suite{config: config{out: &out}}
	s.report("FAIL", "cli login", "nobody approved\nneomcps login: exit status 1\nstandard error:\n  Waiting")
	want := "FAIL  cli login: nobody approved\n      neomcps login: exit status 1\n      standard error:\n" +
		"        Waiting\n"
	if out.String() != want {
		t.Fatalf("report =\n%s\nwant\n%s", out.String(), want)
	}
}
