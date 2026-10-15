// Package cli implements the activedns command line interface.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	activedns "github.com/activedns/activedns-go"

	"github.com/activedns/activedns-cli/internal/version"
)

const usage = `Usage: activedns <command> [options]

Commands:
  query <query>   search by domain, wildcard (*.example.com), address, network or AS number
  combined        search by domain together with a network or AS number (needs a token)
  version         print the version

Environment:
  ACTIVEDNS_TOKEN  your own API token; without it the CLI's public token is used

Run 'activedns <command> -h' for the options of a command.

Powered by https://activedns.net/
`

// Run executes the command line in args (without the program name) and
// returns the process exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}

	var err error
	switch cmd, rest := args[0], args[1:]; cmd {
	case "query":
		err = runQuery(ctx, rest, stdout, stderr)
	case "combined":
		err = runCombined(ctx, rest, stdout, stderr)
	case "version", "-version", "--version":
		fmt.Fprintf(stdout, "activedns %s (commit %s, built %s, activedns-go %s)\n",
			version.Version, version.Commit, version.Date, activedns.Version)
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
	default:
		fmt.Fprintf(stderr, "activedns: unknown command %q\n\n%s", cmd, usage)
		return exitUsage
	}

	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, flag.ErrHelp):
		return exitOK
	case errors.As(err, new(usageError)):
		fmt.Fprintf(stderr, "activedns: %v\n", err)
		return exitUsage
	default:
		// errors from the SDK already start with "activedns: "
		fmt.Fprintf(stderr, "activedns: %s\n", strings.TrimPrefix(err.Error(), "activedns: "))
		return exitError
	}
}

// usageError is a mistake in the command line.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

// token returns the API token to use: ACTIVEDNS_TOKEN, or the public one.
func token() string {
	if t := os.Getenv("ACTIVEDNS_TOKEN"); t != "" {
		return t
	}
	return publicToken
}

func newClient() (*activedns.Client, error) {
	return activedns.NewClient("activedns-cli/"+version.Version, activedns.WithToken(token()))
}
