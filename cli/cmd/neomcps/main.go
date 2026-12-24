// Command neomcps is the command line for neo (https://neomcps.com).
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/buildinfo"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/commands"
)

// Set by the linker: -ldflags "-X main.version=... -X main.commit=... -X main.date=..." (.goreleaser.yaml).
var (
	version = ""
	commit  = ""
	date    = ""
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := commands.Run(ctx, commands.Options{
		Build: buildinfo.Info{Version: version, Commit: commit, Date: date},
	}, os.Args[1:])
	stop()
	os.Exit(code)
}
