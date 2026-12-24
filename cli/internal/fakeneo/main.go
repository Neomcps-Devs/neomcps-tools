// Command fakeneo runs a command against a synthetic neo (cli/internal/neotest) and plays the person who approves,
// so the live suite runs end to end without a neo: `make live-fake` at the repository root is
// `fakeneo run -- make live`.
//
//	fakeneo run -- <command> [args...]
//		Starts the synthetic neo on 127.0.0.1 and runs the command with HOST set to its address, NEOMCPS_BROWSER to
//		`fakeneo approve` and NEOMCPS_API_KEY to an API key the synthetic neo accepts; stops it when the command
//		ends, and exits with the command's status. Device codes wait until their /device page is opened.
//	fakeneo approve <url>
//		The person: opens url, an authorization page or the /device page with a code, where the synthetic neo
//		approves at once, and follows the redirect to the client's listener. Exits 0 once approved, 1 otherwise.
//
// The synthetic neo's organization, people and domains are invented (Wrenslot).
package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/neotest"
)

const usage = `usage: fakeneo run -- <command> [args...]
       fakeneo approve <url>`

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	switch {
	case len(args) == 2 && args[0] == "approve":
		if err := neotest.Approve(args[1]); err != nil {
			fmt.Fprintf(os.Stderr, "fakeneo approve: %v\n", err)
			return 1
		}
		return 0
	case len(args) >= 3 && args[0] == "run" && args[1] == "--":
		code, err := serve(args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "fakeneo: %v\n", err)
		}
		return code
	}
	fmt.Fprintln(os.Stderr, usage)
	return 2
}

// serve runs command against a synthetic neo and returns its exit status.
func serve(command []string) (int, error) {
	self, err := os.Executable()
	if err != nil {
		return 1, err
	}
	srv := neotest.Start()
	defer srv.Close()
	key := auth.PersonalKeyPrefix + strings.ToLower(rand.Text() + rand.Text())[:43]
	srv.APIKeys = map[string][]string{key: neotest.ReadOnly}
	srv.ConfirmDevice = true
	srv.DeviceInterval = 1
	fmt.Fprintf(os.Stderr, "fakeneo: a synthetic neo at %s\n", srv.URL)

	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "HOST="+srv.URL, "NEOMCPS_BROWSER="+shellWord(self)+" approve",
		"NEOMCPS_API_KEY="+key)
	// An interrupt reaches the command from the terminal; the synthetic neo stays up while it signs out.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

// shellWord quotes s as one word of a browser variable: in single quotes, each single quote in s closing the
// quotes, escaped with a backslash, and opening them again.
func shellWord(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
