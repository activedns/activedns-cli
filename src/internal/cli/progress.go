package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// The live line is the interactive half of the status line. When standard
// error is a terminal, a command redraws one line in place while it works:
//
//	querying *.example.com  [███████░░░░░] 61%  183/300 records  2 pages  0.9 s
//
// and erases it when the work is over, leaving exactly the one summary line a
// pipe or a log file gets. Nothing about standard output changes: the records
// are the same bytes either way, which is what makes this safe to do at all.
//
// Four rules keep it out of the way:
//
//   - It is drawn only when standard error is a terminal that can move the
//     cursor, and never under -q. A pipe, a file, TERM=dumb and a cron job
//     all get the plain line and nothing else.
//   - It waits settleTime for the first frame, so a command that finishes
//     quickly draws nothing at all instead of flashing a bar.
//   - When the result goes to that same terminal, every write to it erases
//     the line first (see header.guard), so a record never lands on top of a
//     bar and the bar is always the bottom line.
//   - It is status, so it goes nowhere near standard output, and it is never
//     the only place something is said: whatever the bar showed is in the
//     summary line that replaces it.
//
// One goroutine draws at a time. step is called by the goroutine doing the
// work; for work that reports no count of its own, a phase ticks instead and
// nothing else may draw while it runs.
const (
	// settleTime is how long work has to finish before anything is drawn.
	settleTime = 250 * time.Millisecond
	// frameTime is the shortest gap between two frames: 12 or so a second is
	// fast enough to look alive and slow enough to cost nothing.
	frameTime = 80 * time.Millisecond
	// defaultWidth is the assumed terminal width when the real one is unknown.
	defaultWidth = 80
	// barCells is the widest meter drawn, and the narrowest worth drawing.
	maxBarCells = 20
	minBarCells = 8
)

// live is the state of the line being redrawn on a terminal.
type live struct {
	tty    *os.File
	shared bool // the result goes to this same terminal
	fancy  bool // the terminal takes UTF-8
	start  time.Time
	last   time.Time
	drawn  bool
	frame  int
}

// newLive decides whether there is a live line at all: status must be a
// terminal that can erase a line, and quiet must be off. result is where the
// records go, so that a terminal shared with them can be cleared before each
// write.
func newLive(result, status io.Writer, quiet bool) *live {
	if quiet {
		return nil
	}
	f, ok := status.(*os.File)
	if !ok {
		return nil
	}
	if _, ok := ttySize(f); !ok {
		return nil
	}
	// A terminal that cannot move its cursor would collect one line per frame
	// instead of redrawing one, which is worse than no progress at all.
	switch os.Getenv("TERM") {
	case "", "dumb":
		return nil
	}
	now := time.Now()
	return &live{tty: f, shared: sameTerminal(result, f), fancy: utf8Terminal(), start: now, last: now}
}

// show redraws the line, at most one frame per frameTime and nothing before
// settleTime.
func (l *live) show(doing string, p progress) {
	if l == nil {
		return
	}
	now := time.Now()
	switch {
	case !l.drawn && now.Sub(l.start) < settleTime:
		return
	case l.drawn && now.Sub(l.last) < frameTime:
		return
	}
	width, ok := ttySize(l.tty)
	if !ok {
		width = defaultWidth
	}
	// Writing the carriage return and the erase first means a frame is one
	// write: a signal between them would leave half a line on the screen.
	fmt.Fprint(l.tty, "\r\x1b[K"+render(doing, p, now.Sub(l.start), width, l.frame, l.fancy))
	l.drawn, l.last, l.frame = true, now, l.frame+1
}

// erase takes the line off the screen, so that whatever comes next starts on
// a clean one: the summary at the end, or a record on a shared terminal.
func (l *live) erase() {
	if l == nil || !l.drawn {
		return
	}
	fmt.Fprint(l.tty, "\r\x1b[K")
	l.drawn = false
}

// progress is how far along a command is. total is 0 when the end is not
// known, which is the difference between a bar and a spinner; approx marks a
// total the API only estimates or has stopped counting.
type progress struct {
	n      int
	noun   string
	total  int
	approx bool
	pages  int
	bytes  bool // n and total are byte counts, not a count of noun
}

// tail is the right-hand half of the line: what has been done, over how many
// pages, and the time it has taken. In room columns or fewer: the pages go
// first when the terminal is narrow and the time after them, because how far
// along the work is matters more than either. Work that reports no count of
// its own is left with the time, which is still worth more than nothing.
func (p progress) tail(d time.Duration, room int) string {
	counts, pages, elapsed := p.counts(), "", took(d)
	if p.pages > 1 {
		pages = plural(p.pages, "page")
	}
	for _, parts := range [][]string{{counts, pages, elapsed}, {counts, elapsed}, {counts}} {
		if s := spaced(parts...); s != "" && width2(s) <= room {
			return s
		}
	}
	return clip(spaced(counts, pages, elapsed), room)
}

// spaced joins the parts that are there, two spaces apart: one space is not
// enough to read a row of numbers by.
func spaced(parts ...string) string {
	kept := parts[:0]
	for _, s := range parts {
		if s != "" {
			kept = append(kept, s)
		}
	}
	return strings.Join(kept, "  ")
}

// counts is the part of the line that says what has been done so far, or
// nothing at all when there is nothing to count.
func (p progress) counts() string {
	var s string
	switch {
	case p.bytes && p.total > 0:
		s = fmt.Sprintf("%s of %s", humanBytes(int64(p.n)), humanBytes(int64(p.total)))
	case p.bytes:
		s = humanBytes(int64(p.n))
	case p.total > 0 && p.approx:
		s = fmt.Sprintf("%d/~%d %s", p.n, p.total, nounOf(p.total, p.noun))
	case p.total > 0:
		s = fmt.Sprintf("%d/%d %s", p.n, p.total, nounOf(p.total, p.noun))
	case p.noun != "":
		s = plural(p.n, p.noun)
	}
	return s
}

// fraction is how much of the work is done, for the meter. An estimated total
// can be passed, so it is clamped.
func (p progress) fraction() float64 {
	switch {
	case p.total <= 0:
		return 0
	case p.n >= p.total:
		return 1
	case p.n <= 0:
		return 0
	}
	return float64(p.n) / float64(p.total)
}

// render builds one frame: what is being done, a meter when the end is known
// and a spinner when it is not, the counts, and the time so far. The counts
// are what the line is for, so when the terminal is too narrow for all of it
// the meter goes first and the description is shortened after that.
func render(doing string, p progress, d time.Duration, width, frame int, fancy bool) string {
	if width < 20 {
		width = 20
	}
	room := width - 1 // leave the last column alone: a full line would wrap
	tail := p.tail(d, room)
	if p.total <= 0 {
		return fit(spinner(frame, fancy)+" "+doing, tail, room)
	}
	meter := meterIn(room-width2(doing)-width2(tail)-4, p.fraction(), fancy)
	if meter == "" {
		// No room for a meter worth looking at. The counts say the same
		// thing in fewer columns, and they are already there.
		return fit(doing, tail, room)
	}
	return fit(doing+"  "+meter, tail, room)
}

// fit joins the two halves, shortening the left one when the line is too long:
// the counts on the right are the point of the line, and a query can be any
// length.
func fit(head, tail string, width int) string {
	if n := width - width2(tail) - 2; width2(head) > n {
		if n < 4 {
			return clip(tail, width)
		}
		head = clip(head, n-1) + "…"
	}
	return head + "  " + tail
}

func clip(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// width2 is the column count of s. Everything drawn here is ASCII apart from
// the meter and the spinner, which are single width, so runes are columns.
func width2(s string) int { return len([]rune(s)) }

// meterIn is the meter for the columns there are to spare: as wide as fits up
// to maxBarCells, with the percentage after it when that fits too, and
// nothing at all below minBarCells. The percentage goes before the meter
// does, because the meter is the part that can be read at a glance.
func meterIn(spare int, fraction float64, fancy bool) string {
	pct := fmt.Sprintf(" %d%%", int(fraction*100))
	switch {
	case spare >= minBarCells+2+width2(pct):
		return bar(min(spare-2-width2(pct), maxBarCells), fraction, fancy) + pct
	case spare >= minBarCells+2:
		return bar(min(spare-2, maxBarCells), fraction, fancy)
	}
	return ""
}

// bar is the meter: cells filled in proportion, in blocks where the terminal
// takes UTF-8 and in ASCII where it does not.
func bar(cells int, fraction float64, fancy bool) string {
	full, empty := "#", "-"
	if fancy {
		full, empty = "█", "░"
	}
	if cells < 1 {
		cells = 1
	}
	n := int(fraction*float64(cells) + 0.5)
	if n > cells {
		n = cells
	}
	if n < 0 {
		n = 0
	}
	return "[" + strings.Repeat(full, n) + strings.Repeat(empty, cells-n) + "]"
}

func spinner(frame int, fancy bool) string {
	frames := []string{"|", "/", "-", "\\"}
	if fancy {
		frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	}
	return frames[((frame%len(frames))+len(frames))%len(frames)]
}

// A phase is a live line for work that reports no count as it goes: it ticks
// a spinner, and whatever its snapshot function returns, until end is called.
// The ticker is the only goroutine drawing while a phase runs, so phases may
// not overlap each other or a step.
type phase struct {
	h       *header
	doing   string
	stop    chan struct{}
	done    chan struct{}
	stopped bool
}

// phase starts one. snap may be nil, and is called from the ticker goroutine,
// so what it reads must be safe to read there. A nil header, which is what -q
// and a pipe give, starts nothing.
func (h *header) phase(doing string, snap func() progress) *phase {
	if h == nil || h.live == nil {
		return nil
	}
	p := &phase{h: h, doing: doing, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(p.done)
		t := time.NewTicker(frameTime)
		defer t.Stop()
		for {
			select {
			case <-p.stop:
				return
			case <-t.C:
				var pr progress
				if snap != nil {
					pr = snap()
				}
				h.live.show(doing, pr)
			}
		}
	}()
	return p
}

// end stops the ticker and leaves the screen clean. It may be called twice,
// so that a defer can cover the error paths and the ordinary one can end the
// phase where it really ends; both calls come from the goroutine that started
// the phase.
func (p *phase) end() {
	if p == nil || p.stopped {
		return
	}
	p.stopped = true
	close(p.stop)
	<-p.done
	p.h.live.erase()
}

// A snapshot is a progress value that one goroutine writes and the drawing
// goroutine reads: work that is one blocking call reports where it has got to
// as it goes, and the phase's ticker draws whatever it finds here. Having a
// single drawer is what keeps two writers off the same line.
type snapshot struct{ v atomic.Pointer[progress] }

func (s *snapshot) set(p progress) { s.v.Store(&p) }

func (s *snapshot) get() progress {
	if p := s.v.Load(); p != nil {
		return *p
	}
	return progress{}
}

// countingReader counts the bytes that pass through, for a phase that reads a
// file of known size. The count is atomic because the ticker reads it.
type countingReader struct {
	r io.Reader
	n atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// eraser clears the live line before letting anything through to the terminal
// the line is on. Every write to the result passes through it, so no call site
// has to remember the rule.
type eraser struct {
	w io.Writer
	l *live
}

func (e eraser) Write(p []byte) (int, error) {
	e.l.erase()
	return e.w.Write(p)
}

// sameTerminal reports whether the result goes to the terminal tty, in which
// case writing to it moves the cursor off the live line.
func sameTerminal(result io.Writer, tty *os.File) bool {
	f, ok := result.(*os.File)
	if !ok {
		return false
	}
	a, err := f.Stat()
	if err != nil {
		return false
	}
	b, err := tty.Stat()
	if err != nil {
		return false
	}
	return os.SameFile(a, b)
}

// utf8Terminal reports whether the locale says the terminal takes UTF-8. The
// first variable that is set decides, as POSIX has it.
func utf8Terminal() bool {
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := os.Getenv(name); v != "" {
			v = strings.ToLower(v)
			return strings.Contains(v, "utf-8") || strings.Contains(v, "utf8")
		}
	}
	return false
}

// nounOf is the noun for a count, without the count itself.
func nounOf(n int, noun string) string {
	if n == 1 {
		return noun
	}
	return noun + "s"
}
