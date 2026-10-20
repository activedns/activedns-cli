package cli

import (
	"fmt"
	"io"
	"time"
)

// A header is the one line of status a command writes to standard error:
//
//	# ActiveDNS (activedns.net): querying *.example.com ... done (37 records, 18 ms)
//
// It is held until the work is over and then written in one piece. Writing the
// first half early would say sooner that something is being waited for, but
// the records go to standard output, and when both streams are the same
// terminal the first record lands in the middle of the line. One intact line
// is worth more than an early one.
//
// -q leaves it out. It is status and never result: standard output carries the
// records and nothing else, so a pipe is unaffected either way.
//
// The site is named only when the work was a request to it. A local run says
// "# ActiveDNS:" alone, because nothing was asked of activedns.net and a
// status line is no place to suggest otherwise.
type header struct {
	w      io.Writer
	prefix string
	doing  string
	start  time.Time
}

// startHeader begins the line for work done by asking activedns.net.
func startHeader(w io.Writer, quiet bool, doing string, args ...any) *header {
	return begin(w, quiet, "# ActiveDNS (activedns.net): ", doing, args...)
}

// startLocalHeader begins the line for work done here, with no request.
func startLocalHeader(w io.Writer, quiet bool, doing string, args ...any) *header {
	return begin(w, quiet, "# ActiveDNS: ", doing, args...)
}

func begin(w io.Writer, quiet bool, prefix, doing string, args ...any) *header {
	if quiet {
		return nil
	}
	return &header{w: w, prefix: prefix, doing: fmt.Sprintf(doing, args...), start: time.Now()}
}

// end writes the line: what was asked, and what came back or the fact that
// the command did not get there. A failure is never finished off as "done",
// and a reader that closed the pipe is not a failure.
//
// A nil header is the quiet case and writes nothing, so a caller needs no
// condition around it.
func (h *header) end(n int, noun string, pages int, err error) {
	if h == nil {
		return
	}
	var outcome string
	switch {
	case err == nil:
		outcome = fmt.Sprintf("done (%s, %s)", describe(n, noun, pages), since(h.start))
	case isBrokenPipe(err):
		outcome = fmt.Sprintf("stopped (%s, %s)", describe(n, noun, pages), since(h.start))
	default:
		outcome = fmt.Sprintf("failed after %s", since(h.start))
	}
	fmt.Fprintf(h.w, "%s%s ... %s\n", h.prefix, h.doing, outcome)
}

// describe is the count, and the pages it took when it took more than one.
func describe(n int, noun string, pages int) string {
	s := plural(n, noun)
	if pages > 1 {
		s += ", " + plural(pages, "page")
	}
	return s
}

func since(start time.Time) string {
	switch d := time.Since(start); {
	case d < time.Millisecond:
		return "<1 ms"
	case d < time.Second:
		return fmt.Sprintf("%d ms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1f s", d.Seconds())
	default:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
}
