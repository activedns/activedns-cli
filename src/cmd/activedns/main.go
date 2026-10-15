// Use the GODEBUG defaults of the Go version in go.mod (current TLS and X.509
// behaviour), also when built without go.mod in GOPATH mode, as Debian's
// dh-golang does, which would otherwise get the insecure defaults of Go 1.20.
// Keep it equal to the go line in go.mod.
//
//go:debug default=go1.26

// Command activedns queries the ActiveDNS passive DNS database from the command line.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/activedns/activedns-cli/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
