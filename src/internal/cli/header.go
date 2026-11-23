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
// is worth more than an early one; on a terminal the waiting is shown by the
// live line instead (see progress.go), which erases itself before this one is
// written.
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
	live   *live
	// final is false for a header that exists only to carry the live line,
	// because the command reports what it did in a summary of its own.
	final bool
}

// startHeader begins the line for work done by asking activedns.net. result
// is where the records go, which the live line needs in order to keep off
// them; status is standard error.
func startHeader(result, status io.Writer, quiet bool, doing string, args ...any) *header {
	return begin(result, status, quiet, true, "# ActiveDNS (activedns.net): ", doing, args...)
}

// startLocalHeader begins the line for work done here, with no request.
func startLocalHeader(result, status io.Writer, quiet bool, doing string, args ...any) *header {
	return begin(result, status, quiet, true, "# ActiveDNS: ", doing, args...)
}

// startProgress is the live line alone, with no line left behind. It is for
// the commands that already print a summary of what they did: generate and
// markov-train say more than a status line could, and a second line saying it
// again is the bloat the one line exists to avoid.
func startProgress(result, status io.Writer, quiet bool, doing string, args ...any) *header {
	return begin(result, status, quiet, false, "", doing, args...)
}

func begin(result, status io.Writer, quiet bool, final bool, prefix, doing string, args ...any) *header {
	if quiet {
		return nil
	}
	return &header{
		w:      status,
		prefix: prefix,
		doing:  fmt.Sprintf(doing, args...),
		start:  time.Now(),
		live:   newLive(result, status, quiet),
		final:  final,
	}
}

// step offers the live line a new frame. It is cheap to call often: the line
// decides for itself how often to draw, and off a terminal there is no line
// and nothing happens.
func (h *header) step(p progress) {
	if h == nil {
		return
	}
	h.live.show(h.doing, p)
}

// waiting shows that the command is waiting for an answer it knows nothing
// about yet: a spinner and the time, and no counts, until end is called. It
// must be ended before anything is written to the records.
func (h *header) waiting() *phase {
	if h == nil {
		return nil
	}
	return h.phase(h.doing, nil)
}

// guard wraps the writer the records go to, so that writing to a terminal the
// live line is on erases the line first. Everywhere else it hands back the
// same writer.
func (h *header) guard(w io.Writer) io.Writer {
	if h == nil || h.live == nil || !h.live.shared {
		return w
	}
	return eraser{w: w, l: h.live}
}

// erase takes the live line off the screen without ending the header, for a
// command that is about to write its own summary.
func (h *header) erase() {
	if h == nil {
		return
	}
	h.live.erase()
}

// end writes the line: what was asked, and what came back or the fact that
// the command did not get there. A failure is never finished off as "done",
// and a reader that closed the pipe is not a failure.
//
// A nil header is the quiet case and writes nothing, so a caller needs no
// condition around it, and a progress-only header leaves the screen as it
// found it.
func (h *header) end(n int, noun string, pages int, err error) {
	if h == nil {
		return
	}
	h.live.erase()
	if !h.final {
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

func since(start time.Time) string { return took(time.Since(start)) }

func took(d time.Duration) string {
	switch {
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
