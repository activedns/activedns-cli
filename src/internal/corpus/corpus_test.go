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
