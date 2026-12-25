package commands

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/neotest"
)

var (
	// scanned matches the time of the Scanned row, which is when the synthetic neo finished the scan.
	scanned = regexp.MustCompile(`(?m)^Scanned:    \d{4}-\d{2}-\d{2} \d{2}:\d{2} UTC$`)
	// reusedNote is the last line of a scan that neo answered with a scan that already existed.
	reusedNote = regexp.MustCompile(`(?m)^neo reused a recent scan of this site instead of starting another\. A ` +
		`fresh scan is possible from \d{4}-\d{2}-\d{2} \d{2}:\d{2} UTC\.\n\z`)
	// joinedNote is the last line of a scan that neo answered with a scan of the site already running.
	joinedNote = regexp.MustCompile(`(?m)^neo joined the scan of this site that was already running instead of ` +
		`starting another\.\n\z`)
)

// scanSummary is what scan prints for a scan of host on srv, with the Scanned row's time left out.
func scanSummary(srv *neotest.Server, host string) string {
	return "Domain:     " + host + "\n" +
		"Score:      72 out of 100\n" +
		"Grade:      B (Competitive)\n" +
		"Discovery:  14 out of 20\n" +
		"Access:     21 out of 30\n" +
		"Usability:  37 out of 40\n" +
		"Payments:   not applicable\n" +
		"Scanned:    <time>\n" +
		"Report:     " + srv.URL + "/score/" + host + "\n"
}

// withKey is an invocation against srv with an API key the synthetic neo accepts.
func withKey(srv *neotest.Server, in invocation) invocation {
	srv.APIKeys = map[string][]string{testKey: neotest.ReadOnly}
	in.env[auth.EnvAPIKey] = testKey
	return in
}

func TestScanWithASignIn(t *testing.T) {
	srv, in, _ := neo(t)
	mustRun(t, in, "login")
	r := mustRun(t, in, "scan", "https://Shop.Wrenslot.test/en")
	if got := scanned.ReplaceAllString(r.stdout, "Scanned:    <time>"); got != scanSummary(srv, "shop.wrenslot.test") {
		t.Fatalf("stdout =\n%s\nwant\n%s", r.stdout, scanSummary(srv, "shop.wrenslot.test"))
	}
	if r.stderr != "" {
		t.Fatalf("stderr is not a terminal, yet it shows %q", r.stderr)
	}
	// Scans are public: a sign-in for an organization names none, as neo refuses org_id from every credential.
	reqs := srv.ScanRequests()
	if len(reqs) != 1 || len(reqs[0]) != 1 || reqs[0]["url"] != "https://Shop.Wrenslot.test/en" {
		t.Fatalf("StartScan bodies = %v", reqs)
	}
}

func TestScanWithAnAPIKey(t *testing.T) {
	srv, in, _ := neo(t)
	r := mustRun(t, withKey(srv, in), "scan", "docs.wrenslot.test")
	if !strings.HasPrefix(r.stdout, "Domain:     docs.wrenslot.test\nScore:      72 out of 100\n") {
		t.Fatalf("stdout = %q", r.stdout)
	}
	if reqs := srv.ScanRequests(); len(reqs) != 1 || reqs[0]["orgId"] != nil || reqs[0]["force"] != nil {
		t.Fatalf("StartScan bodies = %v", reqs)
	}
}

func TestScanReusesARecentScan(t *testing.T) {
	srv, in, _ := neo(t)
	in = withKey(srv, in)
	first := mustRun(t, in, "scan", "shop.wrenslot.test")
	if strings.Contains(first.stdout, "reused") {
		t.Fatalf("a fresh scan says it was reused: %q", first.stdout)
	}
	r := mustRun(t, in, "scan", "https://shop.wrenslot.test")
	if !strings.HasPrefix(r.stdout, "Domain:     shop.wrenslot.test\n") || !reusedNote.MatchString(r.stdout) {
		t.Fatalf("stdout = %q", r.stdout)
	}
	if reqs := srv.ScanRequests(); len(reqs) != 2 {
		t.Fatalf("StartScan bodies = %v", reqs)
	}
}

func TestScanJoinsAScanInFlight(t *testing.T) {
	srv, in, _ := neo(t)
	in = withKey(srv, in)
	if r := in.run(t, "scan", "shop.wrenslot.test", "--wait", "1ns"); r.code != 1 {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	// The scan the first command left running is shared: the second waits for it, and says it joined it.
	r := mustRun(t, in, "scan", "shop.wrenslot.test")
	if !strings.Contains(r.stdout, "Score:      72 out of 100\n") || !joinedNote.MatchString(r.stdout) ||
		strings.Contains(r.stdout, "reused") {
		t.Fatalf("stdout = %q", r.stdout)
	}
	// Once it has finished it is a recent scan, reused.
	if r := mustRun(t, in, "scan", "shop.wrenslot.test"); !reusedNote.MatchString(r.stdout) {
		t.Fatalf("stdout = %q", r.stdout)
	}
}

func TestScanShowsProgressOnATerminal(t *testing.T) {
	srv, in, _ := neo(t)
	srv.ScanReads = 3
	in = withKey(srv, in)
	in.terminal = true
	r := mustRun(t, in, "scan", "shop.wrenslot.test")
	want := "\rWaiting for the scan of shop.wrenslot.test to start" +
		"\rScanning shop.wrenslot.test: 13 of 40 checks       " +
		"\rScanning shop.wrenslot.test: 26 of 40 checks" +
		"\r" + strings.Repeat(" ", len("Scanning shop.wrenslot.test: 26 of 40 checks")) + "\r"
	if r.stderr != want {
		t.Fatalf("stderr = %q, want %q", r.stderr, want)
	}
	if !strings.HasPrefix(r.stdout, "Domain:     shop.wrenslot.test\n") {
		t.Fatalf("stdout = %q", r.stdout)
	}
}

func TestScanJSON(t *testing.T) {
	srv, in, _ := neo(t)
	r := mustRun(t, withKey(srv, in), "scan", "shop.wrenslot.test", "--json")
	var scan struct {
		Domain, Status, Grade, GradeLabel string
		Score, MaxScore                   int
		Layers                            []map[string]any
	}
	if err := json.Unmarshal([]byte(r.stdout), &scan); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, r.stdout)
	}
	if scan.Domain != "shop.wrenslot.test" || scan.Status != "succeeded" || scan.Score != 72 || scan.MaxScore != 100 ||
		scan.Grade != "B" || scan.GradeLabel != "Competitive" || len(scan.Layers) != 4 {
		t.Fatalf("scan = %+v", scan)
	}
	if !strings.HasPrefix(r.stdout, "{\n  \"") || r.stderr != "" {
		t.Fatalf("stdout %q, stderr %q", r.stdout, r.stderr)
	}
}

// TestScanJSONIsNeosLastAnswer: --json prints neo's last answer as it is, so reused is in it only when StartScan
// answered with a finished scan; a scan joined while it runs ends with GetScan's answer, which never has it.
func TestScanJSONIsNeosLastAnswer(t *testing.T) {
	srv, in, _ := neo(t)
	in = withKey(srv, in)
	reused := func(r result) any {
		t.Helper()
		var scan map[string]any
		if err := json.Unmarshal([]byte(r.stdout), &scan); err != nil {
			t.Fatalf("stdout is not JSON: %v\n%s", err, r.stdout)
		}
		if scan["status"] != "succeeded" {
			t.Fatalf("scan = %v", scan)
		}
		return scan["reused"]
	}
	if got := reused(mustRun(t, in, "scan", "shop.wrenslot.test", "--json")); got != nil {
		t.Fatalf("a fresh scan: reused = %v", got)
	}
	if got := reused(mustRun(t, in, "scan", "shop.wrenslot.test", "--json")); got != true {
		t.Fatalf("a recent scan neo reused: reused = %v", got)
	}
	if r := in.run(t, "scan", "docs.wrenslot.test", "--wait", "1ns"); r.code != 1 {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	if got := reused(mustRun(t, in, "scan", "docs.wrenslot.test", "--json")); got != nil {
		t.Fatalf("a scan joined while it ran: reused = %v", got)
	}
}

func TestScanThatFails(t *testing.T) {
	srv, in, _ := neo(t)
	srv.ScanError = "The site did not answer within 30 seconds."
	in = withKey(srv, in)
	r := in.run(t, "scan", "shop.wrenslot.test")
	want := "neomcps: the scan of shop.wrenslot.test failed: The site did not answer within 30 seconds.\n"
	if r.code != 1 || r.stdout != "" || r.stderr != want {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	r = in.run(t, "scan", "docs.wrenslot.test", "--json")
	if r.code != 1 || !strings.Contains(r.stdout, `"status": "failed"`) || !strings.Contains(r.stderr, "failed") {
		t.Fatalf("--json: code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestScanQuota(t *testing.T) {
	srv, in, _ := neo(t)
	srv.ScanQuota = 2
	in = withKey(srv, in)
	mustRun(t, in, "scan", "shop.wrenslot.test")
	mustRun(t, in, "scan", "docs.wrenslot.test")
	// A recent scan is reused without counting.
	mustRun(t, in, "scan", "shop.wrenslot.test")
	r := in.run(t, "scan", "blog.wrenslot.test")
	want := "neomcps: You have started 2 new scans in the last hour, the most one visitor can start. You can start " +
		"another in about 20 minutes. (HTTP 429, resource_exhausted)\nTry again in 20m0s.\n"
	if r.code != 1 || r.stdout != "" || r.stderr != want {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestScanWaitsUpToWait(t *testing.T) {
	srv, in, _ := neo(t)
	srv.ScanReads = 1 << 20
	r := withKey(srv, in).run(t, "scan", "shop.wrenslot.test", "--wait", "1ms")
	want := "neomcps: the scan of shop.wrenslot.test is still running after 1ms: follow it at " + srv.URL +
		"/score/shop.wrenslot.test?scan=0193f6a2-5c00-7000-8000-000000000001\n"
	if r.code != 1 || r.stdout != "" || r.stderr != want {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestScanUsageErrors(t *testing.T) {
	srv, in, _ := neo(t)
	in = withKey(srv, in)
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"scan"}, "accepts 1 arg(s), received 0"},
		{[]string{"scan", "shop.wrenslot.test", "docs.wrenslot.test"}, "accepts 1 arg(s), received 2"},
		{[]string{"scan", " "}, "name the site to scan"},
		{[]string{"scan", "shop.wrenslot.test", "--wait", "0s"}, "--wait must be longer than 0s"},
		{[]string{"scan", "shop.wrenslot.test", "--force"}, "unknown flag: --force"},
	}
	for _, tc := range cases {
		r := in.run(t, tc.args...)
		if r.code != 1 || !strings.Contains(r.stderr, tc.want) ||
			!strings.Contains(r.stderr, "Run 'neomcps scan --help' for usage.") {
			t.Errorf("%v: code %d, stderr %q, want %q", tc.args, r.code, r.stderr, tc.want)
		}
	}
	if reqs := srv.ScanRequests(); len(reqs) != 0 {
		t.Fatalf("a usage error started a scan: %v", reqs)
	}
}
