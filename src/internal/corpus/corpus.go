// Package corpus reads the training input. The first delivery takes a plain
// wordlist with one DNS label per line; the Sample type below is the seam a
// later DNS export plugs into without changing the generator.
package corpus

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/activedns/activedns-cli/internal/hostname"
)

// DefaultMaxLineBytes is the longest input line the parser accepts. A longer
// line is reported and skipped, never silently truncated into a different
// valid label.
const DefaultMaxLineBytes = 4096

// reasonLongLine is the skip reason for a line over the size limit.
const reasonLongLine = "line longer than the input limit"

// Kind says what a model was trained on. It is stored in the model so that a
// plain dictionary is never presented as DNS observations.
type Kind string

const (
	// KindLabelDictionary is single labels only, with no learned DNS hierarchy.
	KindLabelDictionary Kind = "label_dictionary"
	// KindRelativePrefix is a relative multi-level corpus. Not produced yet.
	KindRelativePrefix Kind = "relative_prefixes"
	// KindScopedDNS is observations with a real registrable domain as the
	// support unit. Not produced yet.
	KindScopedDNS Kind = "scoped_dns"
)

// SampleKind distinguishes a single label from a relative multi-level prefix.
type SampleKind uint8

const (
	SampleLabel SampleKind = iota
	SampleRelativePrefix
)

// A Sample is one training unit from a source adapter. UnitID identifies the
// source unit that supports a feature, and what it means is the adapter's to
// describe: a unique dictionary entry here, a registrable domain in a later
// DNS export.
type Sample struct {
	UnitID string
	Text   string
	Kind   SampleKind
}

// Stats counts what the parser did with the input.
type Stats struct {
	Lines   int            // lines read, excluding nothing
	Valid   int            // lines that normalized to a label
	Unique  int            // distinct normalized labels
	Skipped int            // lines dropped, with a reason
	Reasons map[string]int // skip reason to count
}

// ReasonsSorted returns the skip reasons, most frequent first, then by reason.
func (s Stats) ReasonsSorted() []string {
	reasons := make([]string, 0, len(s.Reasons))
	for r := range s.Reasons {
		reasons = append(reasons, r)
	}
	slices.SortFunc(reasons, func(a, b string) int {
		if s.Reasons[a] != s.Reasons[b] {
			return s.Reasons[b] - s.Reasons[a]
		}
		return strings.Compare(a, b)
	})
	return reasons
}

// ReadLabels reads a wordlist and returns its distinct labels, sorted.
//
// A line is stripped of a UTF-8 BOM on the first line and of surrounding ASCII
// whitespace, including a CR of a CRLF ending. Empty lines and whole-line
// comments starting with '#' are ignored; inline comments are not supported. A
// line that does not normalize to a single label is counted by reason and
// skipped, or, with strict, returned as an error. Identical labels count once:
// a repeated word in a file is not a second observation.
func ReadLabels(ctx context.Context, r io.Reader, strict bool, maxLine int) ([]string, Stats, error) {
	if maxLine <= 0 {
		maxLine = DefaultMaxLineBytes
	}
	st := Stats{Reasons: make(map[string]int)}
	seen := make(map[string]struct{})
	br := bufio.NewReaderSize(r, 64<<10)

	for {
		if st.Lines%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, st, err
			}
		}
		line, long, err := readLine(br, maxLine)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, st, fmt.Errorf("reading input: %w", err)
		}
		st.Lines++
		if st.Lines == 1 {
			line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
		}
		if long {
			st.Skipped++
			st.Reasons[reasonLongLine]++
			if strict {
				return nil, st, fmt.Errorf("line %d: longer than %d bytes", st.Lines, maxLine)
			}
			continue
		}
		s := strings.TrimFunc(string(line), isASCIISpace)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		label, err := hostname.NormalizeLabel(s)
		if err != nil {
			st.Skipped++
			reason := string(hostname.ReasonOf(err))
			if reason == "" {
				reason = err.Error()
			}
			st.Reasons[reason]++
			if strict {
				return nil, st, fmt.Errorf("line %d: %w", st.Lines, err)
			}
			continue
		}
		st.Valid++
		seen[label] = struct{}{}
	}

	labels := make([]string, 0, len(seen))
	for l := range seen {
		labels = append(labels, l)
	}
	slices.Sort(labels)
	st.Unique = len(labels)
	return labels, st, nil
}

// readLine returns the next line without its newline. A line over max bytes is
// drained and reported as long with no content, so that parsing continues at
// the next line instead of stopping on a buffer error. io.EOF means there was
// no further line.
func readLine(br *bufio.Reader, max int) (line []byte, long bool, err error) {
	for {
		chunk, rerr := br.ReadSlice('\n')
		if rerr == nil {
			chunk = chunk[:len(chunk)-1] // drop the newline
		}
		if !long && len(line)+len(chunk) > max {
			long, line = true, nil
		}
		if !long {
			line = append(line, chunk...)
		}
		switch rerr {
		case nil:
			return line, long, nil
		case bufio.ErrBufferFull:
			continue
		case io.EOF:
			if len(line) == 0 && !long {
				return nil, false, io.EOF
			}
			return line, long, nil
		default:
			return nil, false, rerr
		}
	}
}

func isASCIISpace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	return false
}
