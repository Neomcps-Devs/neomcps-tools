// Command live checks the neomcps CLI and the Node SDK against a running neo, the way a person uses them: it signs in
// in the browser and with a code, reads what each sign-in reaches, is refused a permission the sign-in lacks, signs
// out, and does the same through the SDK under Node. `make live HOST=<app url>` at the repository root runs it.
//
// It never touches the person's own sign-ins. Everything it creates is in a temporary directory: the CLI's
// configuration (XDG_CONFIG_HOME) with the tokens in its credentials.json (--insecure-storage, never the keychain).
// Every sign-in it makes is ended at neo, and the directory is removed at the end. It prints no token or key.
//
// Who approves is the browser variable's choice, as for the CLI itself: without NEOMCPS_BROWSER or BROWSER the person
// approves in the system's browser; otherwise the command it names is run with the page's address as its last
// argument (docs/DEVELOPMENT.md, "Live checks", has the contract a driver implements).
//
// Each check prints one line, PASS, FAIL or SKIP, its name and what it found; WAIT lines say that an approval is
// awaited. The exit status is 0 when nothing failed, 1 when a check failed, 2 for a mistake in the command line.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	c := config{environ: os.Environ(), out: os.Stdout}
	flag.StringVar(&c.host, "host", "", "neo's app `URL`, such as http://app.neo.localhost:24030 (required)")
	flag.StringVar(&c.cli, "cli", "", "the neomcps `binary` to check (default: ./cmd/neomcps, built into the "+
		"temporary directory)")
	flag.StringVar(&c.sdk, "sdk", "", "the SDK part, sdk/node/scripts/live.mjs, run with -node (default: none, "+
		"the SDK part is skipped)")
	flag.StringVar(&c.node, "node", "node", "the Node `command` that runs the SDK part")
	flag.DurationVar(&c.wait, "wait", 5*time.Minute, "how long each sign-in waits for its approval")
	flag.StringVar(&c.org, "org", "", "the organization `slug` the consent screen preselects")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: live -host <app url> [flags]\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() > 0 {
		flag.Usage()
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	failed, err := runSuite(ctx, c)
	stop()
	var ue usageError
	switch {
	case errors.As(err, &ue):
		fmt.Fprintf(os.Stderr, "live: %v\n", err)
		os.Exit(2)
	case err != nil:
		fmt.Fprintf(os.Stderr, "live: %v\n", err)
		os.Exit(1)
	case failed > 0:
		os.Exit(1)
	}
}
