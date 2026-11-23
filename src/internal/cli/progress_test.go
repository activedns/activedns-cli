package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	activedns "github.com/activedns/activedns-go"
)

// TestRenderWide pins the shape of a frame when the terminal has room for all
// of it.
func TestRenderWide(t *testing.T) {
	p := progress{n: 183, noun: "record", total: 300, pages: 2}
	got := render("querying *.example.com", p, 900*time.Millisecond, 120, 0, true)
	const want = "querying *.example.com  [████████████░░░░░░░░] 61%  183/300 records  2 pages  900 ms"
	if got != want {
		t.Errorf("render =\n%q\nwant\n%q", got, want)
	}
}

// TestRenderPlainTerminal checks that a terminal without UTF-8 gets a meter
// it can draw.
func TestRenderPlainTerminal(t *testing.T) {
	p := progress{n: 50, noun: "record", total: 100}
	got := render("querying example.com", p, time.Second, 120, 0, false)
	if !strings.Contains(got, "[##########----------] 50%") {
		t.Errorf("render = %q, want an ASCII meter", got)
	}
	for _, r := range got {
		if r > 127 {
			t.Errorf("render = %q, which is not ASCII", got)
			break
		}
	}
}

// TestRenderSpinner checks the case where the end is not known: a spinner
// instead of a meter, and the count still reported.
func TestRenderSpinner(t *testing.T) {
	p := progress{n: 37, noun: "zone"}
	got := render("the zones gov.it delegates", p, 120*time.Millisecond, 80, 1, false)
	if !strings.HasPrefix(got, "/ the zones gov.it delegates") {
		t.Errorf("render = %q, want it to start with a spinner frame", got)
	}
	if !strings.Contains(got, "37 zones") || !strings.Contains(got, "120 ms") {
		t.Errorf("render = %q, want the count and the time", got)
	}
	if strings.Contains(got, "[") {
		t.Errorf("render = %q, want no meter when the total is unknown", got)
	}
}

// TestRenderKeepsTheCounts is the rule for a narrow terminal: the meter goes
// first and the description is shortened after it, because the counts are
// what the line is for. Nothing may reach the last column, where it would
// wrap and leave two lines behind instead of one.
func TestRenderKeepsTheCounts(t *testing.T) {
	p := progress{n: 183, noun: "record", total: 300, pages: 2}
	for _, width := range []int{200, 120, 100, 80, 70, 60, 50, 40, 30, 20, 10, 1} {
		got := render("querying *.very-long-name.example.com", p, 900*time.Millisecond, width, 0, true)
		if n := width2(got); width >= 20 && n > width-1 {
			t.Errorf("width %d: render = %q is %d columns wide", width, got, n)
		}
		if !strings.Contains(got, "183/300 records") {
			t.Errorf("width %d: render = %q dropped the counts", width, got)
		}
		if width >= 40 && !strings.Contains(got, "900 ms") {
			t.Errorf("width %d: render = %q dropped the time", width, got)
		}
	}
}

func TestRenderTruncatesTheDescription(t *testing.T) {
	p := progress{n: 1, noun: "record", total: 2}
	got := render("querying "+strings.Repeat("x", 200), p, time.Second, 60, 0, true)
	if !strings.Contains(got, "…") {
		t.Errorf("render = %q, want the description cut short with an ellipsis", got)
	}
	if !strings.Contains(got, "1/2 records") {
		t.Errorf("render = %q, want the counts kept", got)
	}
}

func TestRenderBytes(t *testing.T) {
	p := progress{n: 2 << 20, total: 8 << 20, bytes: true}
	got := render("reading words.txt", p, 3*time.Second, 120, 0, true)
	if !strings.Contains(got, "2.0 MiB of 8.0 MiB") {
		t.Errorf("render = %q, want byte counts", got)
	}
	if !strings.Contains(got, "25%") {
		t.Errorf("render = %q, want the share done", got)
	}
}

// TestRenderNoCounts is the markov-train case: training reports nothing as it
// goes, so the line is a spinner and the time, with no invented count.
func TestRenderNoCounts(t *testing.T) {
	got := render("training on 240 labels", progress{}, 2500*time.Millisecond, 80, 0, false)
	if got != "| training on 240 labels  2.5 s" {
		t.Errorf("render = %q", got)
	}
}

func TestCounts(t *testing.T) {
	tests := []struct {
		p    progress
		want string
	}{
		{p: progress{n: 37, noun: "record"}, want: "37 records"},
		{p: progress{n: 1, noun: "record"}, want: "1 record"},
		{p: progress{n: 5, noun: "record", total: 1}, want: "5/1 record"},
		{p: progress{n: 5, noun: "zone", total: 20}, want: "5/20 zones"},
		{p: progress{n: 5, noun: "zone", total: 20, approx: true}, want: "5/~20 zones"},
		{p: progress{n: 1024, bytes: true}, want: "1.0 KiB"},
		{p: progress{}, want: ""},
	}
	for _, tt := range tests {
		if got := tt.p.counts(); got != tt.want {
			t.Errorf("%+v.counts() = %q, want %q", tt.p, got, tt.want)
		}
	}
}

// TestTail is the order things are dropped in as the terminal narrows: the
// pages first, then the time, and the counts last of all.
func TestTail(t *testing.T) {
	p := progress{n: 5, noun: "record", total: 20, pages: 3}
	tests := []struct {
		room int
		want string
	}{
		{room: 80, want: "5/20 records  3 pages  900 ms"},
		{room: 29, want: "5/20 records  3 pages  900 ms"},
		{room: 28, want: "5/20 records  900 ms"},
		{room: 20, want: "5/20 records  900 ms"},
		{room: 19, want: "5/20 records"},
		{room: 8, want: "5/20 rec"},
	}
	for _, tt := range tests {
		if got := p.tail(900*time.Millisecond, tt.room); got != tt.want {
			t.Errorf("tail in %d columns = %q, want %q", tt.room, got, tt.want)
		}
	}
	// With nothing to count, the time is the whole of it.
	if got := (progress{}).tail(2500*time.Millisecond, 80); got != "2.5 s" {
		t.Errorf("tail with no counts = %q", got)
	}
}

func TestFraction(t *testing.T) {
	tests := []struct {
		p    progress
		want float64
	}{
		{p: progress{n: 1, total: 4}, want: 0.25},
		{p: progress{n: 0, total: 4}, want: 0},
		{p: progress{n: -1, total: 4}, want: 0},
		{p: progress{n: 9, total: 4}, want: 1}, // an estimated total can be passed
		{p: progress{n: 9}, want: 0},
	}
	for _, tt := range tests {
		if got := tt.p.fraction(); got != tt.want {
			t.Errorf("%+v.fraction() = %v, want %v", tt.p, got, tt.want)
		}
	}
}

// TestNoLiveLineOffATerminal is what keeps a pipe and a log file clean: there
// is no live line unless standard error is a terminal.
func TestNoLiveLineOffATerminal(t *testing.T) {
	var buf bytes.Buffer
	if l := newLive(&buf, &buf, false); l != nil {
		t.Errorf("newLive on a buffer = %+v, want nil", l)
	}
	if l := newLive(io.Discard, io.Discard, false); l != nil {
		t.Errorf("newLive on a discard = %+v, want nil", l)
	}
	if l := newLive(os.Stdout, os.Stderr, true); l != nil {
		t.Errorf("newLive with -q = %+v, want nil", l)
	}
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if l := newLive(f, f, false); l != nil {
		t.Errorf("newLive on a file = %+v, want nil", l)
	}
}

// testLive is a live line writing to a plain file, which is the only way to
// read back what a terminal would have been sent. The clock is set back so
// that the first frame is not held for settleTime.
func testLive(t *testing.T, shared bool) (*live, func() string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "tty")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	long := time.Now().Add(-time.Second)
	return &live{tty: f, shared: shared, start: long, last: long}, func() string {
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

const erase = "\r\x1b[K"

func TestLiveDrawsAndErases(t *testing.T) {
	l, read := testLive(t, false)
	l.show("querying example.com", progress{n: 2, noun: "record", total: 4})
	got := read()
	if !strings.HasPrefix(got, erase) {
		t.Errorf("frame = %q, want it to start by clearing the line", got)
	}
	if !strings.Contains(got, "querying example.com") || !strings.Contains(got, "2/4 records") {
		t.Errorf("frame = %q", got)
	}
	if strings.Contains(got, "\n") {
		t.Errorf("frame = %q, want no newline: the line is redrawn, not added to", got)
	}
	l.erase()
	if got := read(); !strings.HasSuffix(got, erase) {
		t.Errorf("after erase = %q, want it to end by clearing the line", got)
	}
	before := read()
	l.erase()
	if read() != before {
		t.Error("erase wrote something a second time")
	}
}

// TestLiveWaitsForWork checks that a command which finishes quickly draws
// nothing at all: a bar that flashes for 40 ms is noise.
func TestLiveWaitsForWork(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "tty")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	l := &live{tty: f, start: time.Now(), last: time.Now()}
	l.show("querying example.com", progress{n: 2, noun: "record", total: 4})
	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 0 {
		t.Errorf("drew %q before %s had passed", b, settleTime)
	}
	l.erase()
	if b, _ := os.ReadFile(f.Name()); len(b) != 0 {
		t.Errorf("erased a line that was never drawn: %q", b)
	}
}

func TestLiveThrottles(t *testing.T) {
	l, read := testLive(t, false)
	for i := 0; i < 100; i++ {
		l.show("querying example.com", progress{n: i, noun: "record", total: 100})
	}
	if n := strings.Count(read(), erase); n != 1 {
		t.Errorf("%d frames in a row, want 1 per %s", n, frameTime)
	}
}

// TestGuardErasesBeforeARecord is the rule that keeps the result readable
// when it goes to the same terminal as the line: the bar is always the bottom
// line, and never has a record written through it.
func TestGuardErasesBeforeARecord(t *testing.T) {
	l, read := testLive(t, true)
	h := &header{w: io.Discard, live: l}
	var records bytes.Buffer
	w := h.guard(&records)
	l.show("querying example.com", progress{n: 2, noun: "record", total: 4})
	if _, err := io.WriteString(w, "www.example.com 192.0.2.1\n"); err != nil {
		t.Fatal(err)
	}
	if got := read(); !strings.HasSuffix(got, erase) {
		t.Errorf("terminal = %q, want the line cleared before the record", got)
	}
	if records.String() != "www.example.com 192.0.2.1\n" {
		t.Errorf("records = %q, want them untouched", records.String())
	}
}

// TestGuardLeavesOtherWritersAlone: there is nothing to clear when the result
// is not going to the terminal the line is on, so the writer is handed back
// as it came.
func TestGuardLeavesOtherWritersAlone(t *testing.T) {
	var records bytes.Buffer
	l, _ := testLive(t, false)
	if w := (&header{live: l}).guard(&records); w != io.Writer(&records) {
		t.Errorf("guard wrapped the writer of a result that goes elsewhere")
	}
	if w := (&header{}).guard(&records); w != io.Writer(&records) {
		t.Errorf("guard wrapped the writer with no live line")
	}
	var h *header
	if w := h.guard(&records); w != io.Writer(&records) {
		t.Errorf("guard wrapped the writer under -q")
	}
}

func TestPhaseTicksUntilItEnds(t *testing.T) {
	l, read := testLive(t, false)
	h := &header{w: io.Discard, live: l}
	var calls int
	ph := h.phase("training on 240 labels", func() progress {
		calls++
		return progress{}
	})
	time.Sleep(3 * frameTime)
	ph.end()
	got := read()
	if calls == 0 {
		t.Error("the phase never asked for progress")
	}
	if !strings.Contains(got, "training on 240 labels") {
		t.Errorf("terminal = %q, want the phase drawn", got)
	}
	if !strings.HasSuffix(got, erase) {
		t.Errorf("terminal = %q, want the line cleared when the phase ends", got)
	}
	before := read()
	ph.end() // a defer and the ordinary path may both end a phase
	if read() != before {
		t.Error("ending a phase twice wrote something")
	}
}

// TestPhaseWithoutALiveLine covers -q and every pipe: there is no phase to
// run, and ending the nil one is safe.
func TestPhaseWithoutALiveLine(t *testing.T) {
	var buf bytes.Buffer
	h := startProgress(&buf, &buf, false, "")
	ph := h.phase("training", func() progress { t.Error("asked for progress with no line to draw"); return progress{} })
	ph.end()
	var quiet *header
	quiet.phase("training", nil).end()
	if buf.Len() != 0 {
		t.Errorf("wrote %q", buf.String())
	}
}

// TestProgressHeaderLeavesNoLine: generate and markov-train report what they
// did themselves, so their header is the live line and nothing else.
func TestProgressHeaderLeavesNoLine(t *testing.T) {
	var buf bytes.Buffer
	h := startProgress(&buf, &buf, false, "generating names for %s", "example.com")
	h.step(progress{n: 5, noun: "candidate", total: 10})
	h.erase()
	h.end(5, "candidate", 0, nil)
	if buf.Len() != 0 {
		t.Errorf("wrote %q, want nothing", buf.String())
	}
}

func TestCountingReader(t *testing.T) {
	c := &countingReader{r: strings.NewReader("www.example.com\nmail.example.com\n")}
	b, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	if int(c.n.Load()) != len(b) {
		t.Errorf("counted %d bytes of %d", c.n.Load(), len(b))
	}
}

// TestExpected is the total the meter aims at: the smaller of what matches
// and what -limit allows, and whether that number can be trusted.
func TestExpected(t *testing.T) {
	tests := []struct {
		name   string
		limit  int
		page   activedns.Page
		total  int
		approx bool
	}{
		{name: "count below the limit", limit: 100, page: activedns.Page{Count: 37}, total: 37},
		{name: "limit below the count", limit: 100, page: activedns.Page{Count: 5000}, total: 100},
		{name: "no count", limit: 100, page: activedns.Page{}, total: 100, approx: true},
		{name: "no limit", limit: 0, page: activedns.Page{Count: 5000}, total: 5000},
		{name: "estimated count", limit: 0, page: activedns.Page{Count: 5000, CountEstimated: true}, total: 5000, approx: true},
		{name: "capped count", limit: 0, page: activedns.Page{Count: 10000, CountCapped: true}, total: 10000, approx: true},
		{name: "limit below a capped count", limit: 50, page: activedns.Page{Count: 10000, CountCapped: true}, total: 50},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := &output{limit: tt.limit}
			total, approx := o.expected(&tt.page)
			if total != tt.total || approx != tt.approx {
				t.Errorf("expected = %d, %v, want %d, %v", total, approx, tt.total, tt.approx)
			}
		})
	}
}

func TestUTF8Terminal(t *testing.T) {
	for _, tt := range []struct {
		lcAll, lcCtype, lang string
		want                 bool
	}{
		{lang: "en_US.UTF-8", want: true},
		{lang: "nb_NO.utf8", want: true},
		{lang: "C", want: false},
		{lang: "POSIX", want: false},
		{want: false},
		{lcAll: "C", lang: "en_US.UTF-8", want: false},   // LC_ALL decides
		{lcCtype: "C", lang: "en_US.UTF-8", want: false}, // then LC_CTYPE
		{lcCtype: "en_US.UTF-8", lang: "C", want: true},
	} {
		t.Setenv("LC_ALL", tt.lcAll)
		t.Setenv("LC_CTYPE", tt.lcCtype)
		t.Setenv("LANG", tt.lang)
		if got := utf8Terminal(); got != tt.want {
			t.Errorf("LC_ALL=%q LC_CTYPE=%q LANG=%q: utf8Terminal = %v, want %v",
				tt.lcAll, tt.lcCtype, tt.lang, got, tt.want)
		}
	}
}

func TestSpinnerWraps(t *testing.T) {
	for _, frame := range []int{0, 1, 3, 4, 9, 10, 1000} {
		if s := spinner(frame, true); width2(s) != 1 {
			t.Errorf("spinner(%d) = %q, want one column", frame, s)
		}
		if s := spinner(frame, false); width2(s) != 1 {
			t.Errorf("spinner(%d) plain = %q, want one column", frame, s)
		}
	}
}

func TestBar(t *testing.T) {
	tests := []struct {
		cells int
		frac  float64
		want  string
	}{
		{cells: 4, frac: 0, want: "[----]"},
		{cells: 4, frac: 0.5, want: "[##--]"},
		{cells: 4, frac: 1, want: "[####]"},
		{cells: 4, frac: 2, want: "[####]"},
		{cells: 4, frac: -1, want: "[----]"},
		{cells: 0, frac: 1, want: "[#]"},
	}
	for _, tt := range tests {
		if got := bar(tt.cells, tt.frac, false); got != tt.want {
			t.Errorf("bar(%d, %v) = %q, want %q", tt.cells, tt.frac, got, tt.want)
		}
	}
}

// TestMeterIn is what the meter gives up as the columns run out: the
// percentage first, then the meter itself.
func TestMeterIn(t *testing.T) {
	tests := []struct {
		spare int
		want  string
	}{
		{spare: 40, want: "[##########----------] 50%"},
		{spare: 26, want: "[##########----------] 50%"},
		{spare: 20, want: "[#######-------] 50%"},
		{spare: 14, want: "[####----] 50%"},
		{spare: 13, want: "[######-----]"},
		{spare: 10, want: "[####----]"},
		{spare: 9, want: ""},
		{spare: 0, want: ""},
	}
	for _, tt := range tests {
		if got := meterIn(tt.spare, 0.5, false); got != tt.want {
			t.Errorf("meterIn(%d) = %q, want %q", tt.spare, got, tt.want)
		}
		if n := width2(meterIn(tt.spare, 0.5, false)); n > tt.spare {
			t.Errorf("meterIn(%d) is %d columns wide", tt.spare, n)
		}
	}
	if got := meterIn(40, 1, false); got != "[####################] 100%" {
		t.Errorf("meterIn at the end = %q", got)
	}
}

// TestRenderMeterAtEightyColumns: the common terminal is 80 columns, and the
// longest thing generate says must still leave room for a meter there.
func TestRenderMeterAtEightyColumns(t *testing.T) {
	p := progress{n: 14336, noun: "candidate", total: 20000}
	got := render("generating names for example.com", p, 254*time.Millisecond, 80, 0, true)
	if !strings.Contains(got, "[") {
		t.Errorf("render = %q, want a meter in 80 columns", got)
	}
	if !strings.Contains(got, "14336/20000 candidates") || !strings.Contains(got, "254 ms") {
		t.Errorf("render = %q", got)
	}
	if n := width2(got); n > 79 {
		t.Errorf("render = %q is %d columns wide", got, n)
	}
}

// TestNoEscapeSequencesOffATerminal is the promise a log file and a pipe
// depend on: with standard error anywhere but a terminal, no command writes a
// cursor movement or an erase to either stream.
func TestNoEscapeSequencesOffATerminal(t *testing.T) {
	chain := trainFixture(t)
	words := "testdata/words.txt"
	for _, args := range [][]string{
		{"markov-train", "-input", words, "-output", filepath.Join(t.TempDir(), "p.mc")},
		{"markov-inspect", "-chain", chain},
		{"generate", "-chain", chain, "-zone", "example.com", "-offline", "-limit", "50"},
		{"generate", "-chain", chain, "-words", "-offline", "-limit", "50"},
		{"zones", "-zones-file", "testdata/zones.txt", "-offline", "example.com"},
	} {
		t.Run(args[0]+" "+strings.Join(args[1:], " "), func(t *testing.T) {
			code, stdout, stderr := cli(t, args...)
			if code != exitOK {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			for name, s := range map[string]string{"stdout": stdout, "stderr": stderr} {
				if strings.ContainsAny(s, "\x1b\r") {
					t.Errorf("%s carries a terminal escape or a carriage return: %q", name, s)
				}
			}
		})
	}
}
