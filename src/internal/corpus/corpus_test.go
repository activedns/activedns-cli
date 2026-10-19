package corpus

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func read(t *testing.T, in string, strict bool, maxLine int) ([]string, Stats, error) {
	t.Helper()
	return ReadLabels(context.Background(), strings.NewReader(in), strict, maxLine)
}

func TestReadLabels(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    []string
		skipped int
	}{
		{name: "empty file", in: ""},
		{name: "only invalid", in: "ftp.example.com\n_tcp\n", skipped: 2},
		{
			name: "crlf, bom, blanks and comments",
			in:   "\xef\xbb\xbfftp\r\n\r\n# a comment\n  prod  \n\tapi\t\n",
			want: []string{"api", "ftp", "prod"},
		},
		{
			name: "case folding and duplicates in either order",
			in:   "FTP\nftp\nProd\nPROD\nprod\n",
			want: []string{"ftp", "prod"},
		},
		{
			name: "last line without a newline",
			in:   "ftp\nprod",
			want: []string{"ftp", "prod"},
		},
		{
			name:    "an inline comment is not supported",
			in:      "ftp # the ftp host\n",
			skipped: 1,
		},
		{
			name:    "a dotted name is not a label",
			in:      "ftp\nwww.example.com\n",
			want:    []string{"ftp"},
			skipped: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, st, err := read(t, tt.in, false, 0)
			if err != nil {
				t.Fatalf("ReadLabels: %v", err)
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("labels = %v, want %v", got, tt.want)
			}
			if st.Skipped != tt.skipped {
				t.Errorf("skipped %d lines, want %d (reasons %v)", st.Skipped, tt.skipped, st.Reasons)
			}
			if st.Unique != len(tt.want) {
				t.Errorf("Unique = %d, want %d", st.Unique, len(tt.want))
			}
		})
	}
}

// TestReadLabelsOrderIndependent checks that reordering the input gives the
// same corpus, which is what makes training reproducible.
func TestReadLabelsOrderIndependent(t *testing.T) {
	a, _, err := read(t, "ftp\nprod\napi\nwww-01\n", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := read(t, "www-01\napi\nprod\nftp\n", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(a, ",") != strings.Join(b, ",") {
		t.Errorf("%v and %v differ", a, b)
	}
}

func TestReadLabelsLabelLengths(t *testing.T) {
	ok := strings.Repeat("a", 63)
	tooLong := strings.Repeat("b", 64)
	got, st, err := read(t, ok+"\n"+tooLong+"\n", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != ok {
		t.Errorf("labels = %v, want just the 63 byte label", got)
	}
	if st.Reasons["label longer than 63 bytes"] != 1 {
		t.Errorf("reasons = %v, want the 64 byte label reported as too long", st.Reasons)
	}
}

// TestReadLabelsLongLine checks that a line over the limit is reported and
// skipped, and that parsing continues with the next line rather than stopping
// on a buffer error.
func TestReadLabelsLongLine(t *testing.T) {
	in := "ftp\n" + strings.Repeat("x", 100) + "\nprod\n"
	got, st, err := read(t, in, false, 32)
	if err != nil {
		t.Fatalf("ReadLabels: %v", err)
	}
	if strings.Join(got, ",") != "ftp,prod" {
		t.Errorf("labels = %v, want ftp and prod", got)
	}
	if st.Skipped != 1 || st.Reasons[reasonLongLine] != 1 {
		t.Errorf("skipped = %d, reasons = %v, want one over-long line", st.Skipped, st.Reasons)
	}
	if st.Lines != 3 {
		t.Errorf("Lines = %d, want 3", st.Lines)
	}
}

func TestReadLabelsStrict(t *testing.T) {
	if _, _, err := read(t, "ftp\n_tcp\nprod\n", true, 0); err == nil {
		t.Error("strict mode accepted an unusable line")
	} else if !strings.Contains(err.Error(), "line 2") {
		t.Errorf("error %q does not name the line", err)
	}
	if _, _, err := read(t, "ftp\n"+strings.Repeat("x", 100)+"\n", true, 32); err == nil {
		t.Error("strict mode accepted an over-long line")
	}
}

// failingReader fails part way through, as a truncated pipe or a disk error
// would.
type failingReader struct {
	data string
	at   int
}

func (f *failingReader) Read(p []byte) (int, error) {
	if f.at >= len(f.data) {
		return 0, errors.New("read error half way through")
	}
	n := copy(p, f.data[f.at:])
	f.at += n
	return n, nil
}

func TestReadLabelsReadError(t *testing.T) {
	_, _, err := ReadLabels(context.Background(), &failingReader{data: "ftp\nprod\n"}, false, 0)
	if err == nil {
		t.Fatal("a read error was not reported")
	}
	if errors.Is(err, io.EOF) {
		t.Errorf("a read error was reported as end of input: %v", err)
	}
}

func TestReadLabelsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := ReadLabels(ctx, strings.NewReader("ftp\n"), false, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestReasonsSorted(t *testing.T) {
	s := Stats{Reasons: map[string]int{"b": 2, "a": 2, "c": 5}}
	got := strings.Join(s.ReasonsSorted(), ",")
	if got != "c,a,b" {
		t.Errorf("ReasonsSorted = %q, want %q", got, "c,a,b")
	}
}

func readEntries(t *testing.T, in string) ([]Entry, Stats) {
	t.Helper()
	entries, st, err := ReadEntries(context.Background(), strings.NewReader(in), false, 0)
	if err != nil {
		t.Fatalf("ReadEntries: %v", err)
	}
	return entries, st
}

// TestReadCounts covers the counted format. TotalWeight is the weight of the
// corpus, not of the lines, so a repeated label contributes once unless its
// lines carried counts. The cases that matter are the two
// ways to get it wrong — the fields the other way round, and a label with a
// space in it — because both produce a line of two fields and only the reason
// tells them apart.
func TestReadCounts(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    []Entry
		counted int
		total   uint64
		reason  string
	}{
		{
			name:    "counts and labels",
			in:      "148302 www\n9014 mail\n",
			want:    []Entry{{"mail", 9014}, {"www", 148302}},
			counted: 2,
			total:   157316,
		},
		{
			name:  "a bare label weighs one",
			in:    "www\n",
			want:  []Entry{{"www", 1}},
			total: 1,
		},
		{
			name:    "the two forms mix",
			in:      "500 www\napi\n",
			want:    []Entry{{"api", 1}, {"www", 500}},
			counted: 1,
			total:   501,
		},
		{
			name:    "a repeated label sums its counts",
			in:      "300 www\n200 www\n",
			want:    []Entry{{"www", 500}},
			counted: 2,
			total:   500,
		},
		{
			name:    "a repeated bare label still weighs one",
			in:      "www\nwww\nWWW\n",
			want:    []Entry{{"www", 1}},
			counted: 0,
			total:   1,
		},
		{
			// The bare line is the same unit saying nothing about how often
			// it occurs, so it adds nothing to the count that was given.
			name:    "a counted label and a bare one",
			in:      "500 www\nwww\n",
			want:    []Entry{{"www", 500}},
			counted: 1,
			total:   500,
		},
		{
			// An all-digit label is a label, not a stray count: there is
			// only one field, so there is nothing to read as a count.
			name:    "a numeric label is a label",
			in:      "12345\n7 42\n",
			want:    []Entry{{"12345", 1}, {"42", 7}},
			counted: 1,
			total:   8,
		},
		{
			name:   "the fields the other way round",
			in:     "www 148302\n",
			reason: reasonNotACount,
		},
		{
			name:   "a count of zero",
			in:     "0 www\n",
			reason: reasonZeroCount,
		},
		{
			name:   "a count above the limit",
			in:     "1099511627777 www\n",
			reason: reasonHugeCount,
		},
		{
			name:   "a signed count",
			in:     "-5 www\n",
			reason: reasonNotACount,
		},
		{
			name:   "three fields",
			in:     "5 www example\n",
			reason: reasonExtraFields,
		},
		{
			name:    "whitespace between the fields",
			in:      "5\t\twww\n   9    mail   \n",
			want:    []Entry{{"mail", 9}, {"www", 5}},
			counted: 2,
			total:   14,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, st := readEntries(t, tt.in)
			if tt.reason != "" {
				if len(got) != 0 {
					t.Fatalf("got %v, want the line skipped", got)
				}
				if st.Reasons[tt.reason] != 1 {
					t.Errorf("reasons = %v, want one %q", st.Reasons, tt.reason)
				}
				return
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("entry %d = %v, want %v", i, got[i], tt.want[i])
				}
			}
			if st.Counted != tt.counted {
				t.Errorf("Counted = %d, want %d", st.Counted, tt.counted)
			}
			if st.TotalWeight != tt.total {
				t.Errorf("TotalWeight = %d, want %d", st.TotalWeight, tt.total)
			}
		})
	}
}

func TestWeightedAndMixed(t *testing.T) {
	cases := []struct {
		in       string
		weighted bool
		mixed    bool
	}{
		{in: "www\napi\n"},
		{in: "5 www\n9 api\n", weighted: true},
		{in: "5 www\napi\n", weighted: true, mixed: true},
		{in: ""},
	}
	for _, c := range cases {
		_, st := readEntries(t, c.in)
		if st.Weighted() != c.weighted {
			t.Errorf("%q: Weighted = %v, want %v", c.in, st.Weighted(), c.weighted)
		}
		if st.Mixed() != c.mixed {
			t.Errorf("%q: Mixed = %v, want %v", c.in, st.Mixed(), c.mixed)
		}
	}
}

// TestReadLabelsDropsCounts checks that the label-only reader accepts the
// counted format, since a caller that works on the word set should not have to
// care which format the file is in.
func TestReadLabelsDropsCounts(t *testing.T) {
	got, st, err := read(t, "500 www\n9 api\nftp\n", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"api", "ftp", "www"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %v, want %v", got, want)
	}
	if st.Counted != 2 {
		t.Errorf("Counted = %d, want 2", st.Counted)
	}
}

func TestStrictRejectsABadCount(t *testing.T) {
	_, _, err := ReadEntries(context.Background(), strings.NewReader("www 5\n"), true, 0)
	if err == nil {
		t.Fatal("strict mode accepted a reversed line")
	}
	if !strings.Contains(err.Error(), reasonNotACount) {
		t.Errorf("error %q does not say what was wrong", err)
	}
}

func TestUnweightedAndLabels(t *testing.T) {
	entries := Unweighted([]string{"www", "api"})
	for _, e := range entries {
		if e.Weight != 1 {
			t.Errorf("%q weighs %d, want 1", e.Label, e.Weight)
		}
	}
	if got := strings.Join(Labels(entries), ","); got != "www,api" {
		t.Errorf("Labels = %q, want the labels in order", got)
	}
}
