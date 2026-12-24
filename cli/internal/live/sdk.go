package main

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
)

// sdkPart runs the SDK's checks (sdk/node/scripts/live.mjs) under Node against the built package, with the run's
// configuration directory, so auth.cliProfile uses the browser sign-in when withCLI. The script prints its own
// PASS, FAIL, SKIP and WAIT lines, counted here; it signs out of every sign-in it makes.
func (s *suite) sdkPart(withCLI bool) {
	if s.sdk == "" {
		s.skip("sdk", "no -sdk script was given")
		return
	}
	if s.ctx.Err() != nil {
		s.skip("sdk", "the run was interrupted")
		return
	}
	args := []string{s.sdk, "--host", s.origin.String(), "--wait", strconv.Itoa(int(math.Ceil(s.wait.Seconds())))}
	if withCLI {
		args = append(args, "--cli", s.cli)
	}
	if s.org != "" {
		args = append(args, "--org", s.org)
	}
	env := s.env()
	if s.apiKey != "" {
		env = append(env, auth.EnvAPIKey+"="+s.apiKey)
	}
	ctx, cancel := context.WithTimeout(s.ctx, 3*s.wait+5*time.Minute)
	defer cancel()

	var failed atomic.Int32
	stdout := &lines{fn: func(line string) {
		kind, _, _ := strings.Cut(line, " ")
		switch kind {
		case "PASS", "FAIL", "SKIP":
			s.count(kind)
			if kind == "FAIL" {
				failed.Add(1)
			}
			s.write(line + "\n")
		case "WAIT":
			s.write(line + "\n")
		default:
			if strings.HasPrefix(line, "      ") || strings.HasPrefix(line, "sdk: ") {
				s.write(line + "\n")
			} else {
				s.echo(line)
			}
		}
	}}
	r, err := s.interactive(ctx, s.node, args, env, stdout, s.echo)
	stdout.Flush()
	switch {
	case err != nil:
		s.count("FAIL")
		s.report("FAIL", "sdk", fmt.Sprintf("%s could not run the SDK part: %v", s.node, err))
	case ctx.Err() != nil && s.ctx.Err() == nil:
		s.count("FAIL")
		s.report("FAIL", "sdk", fmt.Sprintf("the SDK part did not finish within %s", 3*s.wait+5*time.Minute))
	case r.code != 0 && failed.Load() == 0:
		s.count("FAIL")
		s.report("FAIL", "sdk", fmt.Sprintf("%s %s exited with status %d", s.node, s.sdk, r.code))
	}
}
