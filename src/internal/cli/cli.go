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
  markov-train    train a local hostname model from a wordlist
  generate        stream ranked hostname candidates from a model
  markov-inspect  show what a trained model contains
  zones <domain>  list the zones a domain delegates
  version         print the version

Environment:
  ACTIVEDNS_TOKEN  your own API token; without it the CLI's public token is used

Every command writes one line of status to standard error, with progress while
it works when that is a terminal, and -q leaves both out. Run 'activedns
<command> -h' for the options of a command.

markov-train and markov-inspect never reach the network, and neither does
generate unless -subzones asks for the zones a domain delegates. -offline
forbids every call. A model score ranks how the model would generate a name;
it is not a probability that the host exists.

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
	case "markov-train":
		err = runMarkovTrain(ctx, rest, stdout, stderr)
	case "generate":
		err = runGenerate(ctx, rest, stdout, stderr)
	case "markov-inspect":
		err = runMarkovInspect(ctx, rest, stdout, stderr)
	case "zones":
		err = runZones(ctx, rest, stdout, stderr)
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
	case isBrokenPipe(err):
		// A reader that closed the pipe ended the run on purpose.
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

// newClient builds the API client. It is a variable so that a test can prove
// a command never asks for one: markov-train, markov-inspect and an offline
// generate must reach no network at all.
var newClient = func() (*activedns.Client, error) {
	return activedns.NewClient("activedns-cli/"+version.Version, activedns.WithToken(token()))
}
