package cli

import (
	"errors"
	"io"
	"io/fs"
	"syscall"
)

// isBrokenPipe reports whether err is a downstream reader that went away, as
// happens with 'activedns generate ... | head'. That is a deliberate end to
// the run, so it gets no error message, no stack trace and no further work.
func isBrokenPipe(err error) bool {
	return errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, fs.ErrClosed)
}
