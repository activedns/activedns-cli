// Package corpus reads the training input. A line is either a bare DNS label
// or a count and a label separated by whitespace, as in
//
//	148302 www
//	9014 mail
//	www-01
//
// A count is how much that label weighs in the transition probabilities, and a
// line without one weighs 1. The Sample type below is the seam a later DNS
// export plugs into without changing the generator.
package corpus

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/activedns/activedns-cli/internal/hostname"
)

// DefaultMaxLineBytes is the longest input line the parser accepts. A longer
// line is reported and skipped, never silently truncated into a different
// valid label.
const DefaultMaxLineBytes = 4096

// MaxWeight is the largest count a single line may carry. The limit is well
// below what a sum of them could overflow, so a file of counts cannot wrap a
// counter however many lines it has.
const MaxWeight = 1 << 40

// Skip reasons the weighted format adds. They name the mistake rather than
// only saying the line was not a label, because "www 42" and "42 www" are the
// same typo in opposite order and the reason is the only way to tell which.
const (
	reasonLongLine    = "line longer than the input limit"
	reasonNotACount   = "first field is not a count"
	reasonZeroCount   = "count is zero"
	reasonHugeCount   = "count above the limit"
	reasonExtraFields = "more than a count and a label"
)

// An Entry is one training unit: a label and how much it weighs. A weight is a
// count of observations, not a probability, and it scales the label's
// contribution to the transition counts.
type Entry struct {
	Label  string
	Weight uint64
}

// Unweighted turns plain labels into entries that each weigh 1, which is what
// training on a wordlist with no counts does.
func Unweighted(labels []string) []Entry {
	out := make([]Entry, len(labels))
	for i, l := range labels {
		out[i] = Entry{Label: l, Weight: 1}
	}
	return out
}

// Labels returns the labels of entries, in their order.
func Labels(entries []Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Label
	}
	return out
}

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
	Lines       int            // lines read, excluding nothing
	Valid       int            // lines that normalized to a label
	Unique      int            // distinct normalized labels
	Skipped     int            // lines dropped, with a reason
	Counted     int            // valid lines that carried a count
	TotalWeight uint64         // the weights of every valid line, summed
	Reasons     map[string]int // skip reason to count
}

// Weighted says whether the input carried counts at all, which is what decides
// whether a model records a weighting policy.
func (s Stats) Weighted() bool { return s.Counted > 0 }

// Mixed says whether some valid lines carried a count and others did not.
// That is usually a mistake in the file rather than an intention, so a caller
// is expected to say so rather than to quietly weigh the bare lines as 1.
func (s Stats) Mixed() bool { return s.Counted > 0 && s.Counted < s.Valid }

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

// ReadLabels reads the input and returns its distinct labels, sorted,
// discarding any counts. It is for callers that work on the word set itself.
func ReadLabels(ctx context.Context, r io.Reader, strict bool, maxLine int) ([]string, Stats, error) {
	entries, st, err := ReadEntries(ctx, r, strict, maxLine)
	if err != nil {
		return nil, st, err
	}
	return Labels(entries), st, nil
}

// ReadEntries reads the input and returns its distinct labels with their
// weights, sorted by label.
//
// A line is stripped of a UTF-8 BOM on the first line and of surrounding ASCII
// whitespace, including a CR of a CRLF ending. Empty lines and whole-line
// comments starting with '#' are ignored; inline comments are not supported.
//
// A line of two fields is a count and a label; a line of one field is a label
// weighing 1. A line that does not normalize to a single label, or whose first
// of two fields is not a usable count, is counted by reason and skipped, or,
// with strict, returned as an error.
//
// A repeated label is one entry whose weight is the sum of its lines, which is
// the only reading that makes a count mean what it says. Without counts that
// sum is the number of lines, and the entry still weighs 1: a word repeated in
// a wordlist is not a second observation.
func ReadEntries(ctx context.Context, r io.Reader, strict bool, maxLine int) ([]Entry, Stats, error) {
	if maxLine <= 0 {
		maxLine = DefaultMaxLineBytes
	}
	st := Stats{Reasons: make(map[string]int)}
	seen := make(map[string]uint64)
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
		word, weight, counted, reason := splitCount(s)
		if reason == "" {
			var err error
			word, err = hostname.NormalizeLabel(word)
			if err != nil {
				reason = string(hostname.ReasonOf(err))
				if reason == "" {
					reason = err.Error()
				}
			}
		}
		if reason != "" {
			st.Skipped++
			st.Reasons[reason]++
			if strict {
				return nil, st, fmt.Errorf("line %d: %s", st.Lines, reason)
			}
			continue
		}
		st.Valid++
		// Counts add up; bare lines do not. A label that appears twice with
		// a count was counted twice and means it, but a word repeated in a
		// plain wordlist is still one entry weighing 1, which is what the
		// unweighted format has always meant. A zero in the map is a label
		// seen only without a count.
		if counted {
			st.Counted++
			seen[word] += weight
		} else if _, ok := seen[word]; !ok {
			seen[word] = 0
		}
	}

	entries := make([]Entry, 0, len(seen))
	for l, w := range seen {
		if w == 0 {
			w = 1
		}
		entries = append(entries, Entry{Label: l, Weight: w})
		st.TotalWeight += w
	}
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(a.Label, b.Label) })
	st.Unique = len(entries)
	return entries, st, nil
}

// splitCount separates an optional leading count from the label. It reports
// the reason a line cannot be used rather than only that it cannot, because
// the two ways to get the format wrong — the fields the other way round, and
// a label with a space in it — look identical otherwise.
func splitCount(s string) (label string, weight uint64, counted bool, reason string) {
	i := strings.IndexFunc(s, isASCIISpace)
	if i < 0 {
		return s, 1, false, ""
	}
	first, rest := s[:i], strings.TrimLeftFunc(s[i:], isASCIISpace)
	if strings.IndexFunc(rest, isASCIISpace) >= 0 {
		return "", 0, false, reasonExtraFields
	}
	n, err := strconv.ParseUint(first, 10, 64)
	switch {
	case err != nil:
		return "", 0, false, reasonNotACount
	case n == 0:
		return "", 0, false, reasonZeroCount
	case n > MaxWeight:
		return "", 0, false, reasonHugeCount
	}
	return rest, n, true, ""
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
