package cli

// publicToken is the CLI's own public API token, used unless ACTIVEDNS_TOKEN
// is set. It is not a secret: it identifies this program to the API, and its
// limits are shared by everyone using the CLI without a token of their own.
const publicToken = "bd81c6da-e51a-4a0c-87bd-29d8ec78e330"

// exit codes
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)
