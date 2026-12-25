package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/api"
)

const (
	// scanPollInterval is how often a running scan is read again, as the score page does while a scan settles.
	scanPollInterval = 2 * time.Second
	// defaultScanWait bounds how long scan waits for a scan to finish.
	defaultScanWait = 10 * time.Minute
)

// A scan's status (Scan.status): queued and running are active, succeeded and failed are finished.
const (
	scanQueued    = "queued"
	scanRunning   = "running"
	scanSucceeded = "succeeded"
)

func (c *cli) scanCmd() *cobra.Command {
	var asJSON bool
	var wait time.Duration
	cmd := &cobra.Command{
		Use:   "scan <domain or URL>",
		Short: "Scan a site for AI-agent readiness and print its score",
		Long: `Scan a site for AI-agent readiness and print its score: the score out of 100, the grade, the points of each
layer, and the link to the full report. Name the site by its domain (shop.wrenslot.test) or a URL.

Scans are public, like the score page: the score is the one <host>/score/<domain> shows. While the site's latest scan
is recent, neo answers with that scan instead of starting another, and the command says so and from when a fresh
scan is possible; a scan of the site that is already running is shared, and the command says it joined that scan.
A fresh scan counts toward neo's limit of new scans from one address; past it, the command says when another can
start.

The command waits for the scan to finish, up to --wait, and shows its progress on standard error when that is a
terminal. It needs a sign-in ("neomcps login") or NEOMCPS_API_KEY; no permission is needed, so a read-only sign-in
is enough.`,
		Example: `  neomcps scan shop.wrenslot.test
  neomcps scan https://shop.wrenslot.test/en --json`,
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := strings.TrimSpace(args[0])
			if target == "" {
				return usageError{cmd: cmd, err: errors.New("name the site to scan: a domain such as " +
					"shop.wrenslot.test, or a URL")}
			}
			if wait <= 0 {
				return usageError{cmd: cmd, err: errors.New("--wait must be longer than 0s")}
			}
			client, _, err := c.client()
			if err != nil {
				return err
			}
			scan, resp, err := client.StartScan(cmd.Context(), &api.StartScanRequest{URL: api.Ptr(target)}, nil)
			if err != nil {
				return err
			}
			// Only StartScan's answer says whether neo reused or shared a scan (GetScan's never has reused), so the
			// note is taken from it before waiting.
			note, body := startNote(scan, time.Now()), resp.Body
			if scanActive(scan.Status) {
				if scan, body, err = c.waitForScan(cmd.Context(), client, scan, wait); err != nil {
					return err
				}
			}
			if asJSON {
				if err := writeBody(c.o.Stdout, body); err != nil {
					return err
				}
			} else if scan.Status == scanSucceeded {
				if err := printScan(c.o.Stdout, scan, note, client.BaseURL()); err != nil {
					return err
				}
			}
			if scan.Status != scanSucceeded {
				return scanFailed(scan)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print neo's last answer, the finished scan, as JSON; it has reused "+
		"only when neo answered with a scan that had already finished")
	cmd.Flags().DurationVar(&wait, "wait", defaultScanWait, "how long to wait for the scan to finish")
	return cmd
}

// waitForScan reads scan until it finishes, up to wait, and returns its last answer. Its progress is shown on
// standard error when that is a terminal.
func (c *cli) waitForScan(ctx context.Context, client *api.Client, scan *api.Scan, wait time.Duration) (*api.Scan,
	[]byte, error) {
	var p *progress
	if c.o.IsTerminal(c.o.Stderr) {
		p = &progress{w: c.o.Stderr}
	}
	defer p.clear()
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var body []byte
	for scanActive(scan.Status) {
		p.show(scanProgress(scan))
		err := c.o.Sleep(waitCtx, scanPollInterval)
		var next *api.Scan
		var resp *api.Response
		if err == nil {
			next, resp, err = client.GetScan(waitCtx, scan.ID)
		}
		if err != nil {
			if ctx.Err() == nil && errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				return nil, nil, fmt.Errorf("the scan of %s is still running after %s: follow it at %s",
					scanName(scan), wait, reportURL(client.BaseURL(), scan))
			}
			return nil, nil, err
		}
		scan, body = next, resp.Body
	}
	return scan, body, nil
}

// scanActive reports whether a scan has yet to finish.
func scanActive(status string) bool { return status == scanQueued || status == scanRunning }

// scanName is the site a scan is of: its domain, else its address.
func scanName(s *api.Scan) string { return firstNonEmpty(s.Domain, s.URL) }

// scanProgress is the line that shows how far a running scan is.
func scanProgress(s *api.Scan) string {
	switch {
	case s.Status == scanQueued:
		return "Waiting for the scan of " + scanName(s) + " to start"
	case s.ChecksTotal > 0:
		return fmt.Sprintf("Scanning %s: %d of %d checks", scanName(s), s.ChecksDone, s.ChecksTotal)
	}
	return "Scanning " + scanName(s)
}

// scanFailed is the error of a scan that finished without a score.
func scanFailed(s *api.Scan) error {
	if s.Error != "" {
		return fmt.Errorf("the scan of %s failed: %s", scanName(s), s.Error)
	}
	return fmt.Errorf("the scan of %s ended without a score (status %s)", scanName(s), firstNonEmpty(s.Status,
		"unknown"))
}

// reportURL is the score page of the scan's domain in the app, and of the scan itself while it runs.
func reportURL(base *url.URL, s *api.Scan) string {
	u := url.URL{Scheme: base.Scheme, Host: base.Host, Path: "/score/" + scanName(s)}
	if scanActive(s.Status) && s.ID != "" {
		u.RawQuery = url.Values{"scan": {s.ID}}.Encode()
	}
	return u.String()
}

// startNote is the line that says how neo answered StartScan with s: nothing for a scan it started, that it joined a
// scan of the site already running, or that it reused a finished one, with from when a fresh scan is possible.
func startNote(s *api.Scan, now time.Time) string {
	switch {
	case !s.Reused:
		return ""
	case scanActive(s.Status):
		return "neo joined the scan of this site that was already running instead of starting another."
	}
	note := "neo reused a recent scan of this site instead of starting another."
	if s.NextFreshScanAt.After(now) {
		note += " A fresh scan is possible from " + formatTime(s.NextFreshScanAt) + "."
	}
	return note
}

// printScan writes a finished scan as "key: value" lines: the domain, the score, the grade, each layer's points and
// the report link, then note (startNote) when there is one.
func printScan(w io.Writer, s *api.Scan, note string, base *url.URL) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	row := func(k, v string) {
		if strings.TrimSpace(v) != "" {
			_, _ = fmt.Fprintf(tw, "%s:\t%s\n", k, v)
		}
	}
	maxScore := s.MaxScore
	if maxScore == 0 {
		maxScore = 100
	}
	row("Domain", scanName(s))
	row("Score", fmt.Sprintf("%d out of %d", s.Score, maxScore))
	grade := s.Grade
	if s.GradeLabel != "" {
		grade += " (" + s.GradeLabel + ")"
	}
	row("Grade", grade)
	for _, l := range s.Layers {
		points := fmt.Sprintf("%d out of %d", l.Points, l.Weight)
		if l.Na {
			points = "not applicable"
		}
		row(firstNonEmpty(l.Name, l.ID), points)
	}
	row("Scanned", formatTime(s.ScannedAt))
	row("Report", reportURL(base, s))
	if err := tw.Flush(); err != nil {
		return err
	}
	if note == "" {
		return nil
	}
	_, err := fmt.Fprintln(w, note)
	return err
}

// progress is the one line a waiting command keeps up to date on standard error. A nil progress shows nothing.
type progress struct {
	w     io.Writer
	shown string
}

// show replaces the line with text.
func (p *progress) show(text string) {
	if p == nil || text == p.shown {
		return
	}
	pad := utf8.RuneCountInString(p.shown) - utf8.RuneCountInString(text)
	_, _ = fmt.Fprintf(p.w, "\r%s%s", text, strings.Repeat(" ", max(pad, 0)))
	p.shown = text
}

// clear removes the line, so what is printed next starts at the beginning of an empty line.
func (p *progress) clear() {
	if p == nil || p.shown == "" {
		return
	}
	_, _ = io.WriteString(p.w, "\r"+strings.Repeat(" ", utf8.RuneCountInString(p.shown))+"\r")
	p.shown = ""
}
