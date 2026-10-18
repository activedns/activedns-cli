package tokenizer

import (
	"slices"
	"strings"
	"testing"
)

// build makes a tokenizer from a hand written merge table, which is how the
// exact tokenization is tested. The BPE algorithm itself is tested separately
// on a corpus with enough support behind it, because a small arbitrary fixture
// is not expected to learn any particular word.
func build(t *testing.T, merges []Merge, fams *Families) *Tokenizer {
	t.Helper()
	v := NewVocab()
	for _, s := range BaseLiterals() {
		v.Add(Token{Kind: KindLiteral, Literal: s})
	}
	for _, w := range fams.Widths() {
		v.Add(Token{Kind: KindNumeric, Width: w})
	}
	for _, m := range merges {
		v.Add(Token{Kind: KindLiteral, Literal: m.Result()})
	}
	return New(v, merges, fams)
}

func tokens(t *testing.T, tk *Tokenizer, label string) string {
	t.Helper()
	enc, err := tk.EncodeLabel(label)
	if err != nil {
		t.Fatalf("EncodeLabel(%q): %v", label, err)
	}
	return enc.String(tk.Vocab())
}

var wordMerges = []Merge{
	{"f", "t"}, {"ft", "p"}, // ftp
	{"p", "r"}, {"pr", "o"}, {"pro", "d"}, // prod
	{"w", "w"}, {"ww", "w"}, // www
	{"b", "a"}, {"ba", "c"}, {"bac", "k"}, {"back", "u"}, {"backu", "p"}, // backup
}

func TestEncodeLabel(t *testing.T) {
	fams := AnalyzeFamilies([]string{"www-01", "www-02", "web-prod-01", "web-prod-02"}, 2, 3)
	tk := build(t, wordMerges, fams)

	tests := []struct{ label, want string }{
		{"ftp", "[ftp]"},
		{"ftp-prod", "[ftp] [-] [prod]"},
		{"backupx", "[backup] [x]"},
		{"www-01", "[www] [-] {N2}"},
		{"www-99", "[www] [-] {N2}"}, // a value never seen still maps to the family
		{"ipv6", "[i] [p] [v] [6]"},  // no family, so the digit stays literal
		{"q", "[q]"},                 // a character the merges never touched
	}
	for _, tt := range tests {
		if got := tokens(t, tk, tt.label); got != tt.want {
			t.Errorf("EncodeLabel(%q) = %s, want %s", tt.label, got, tt.want)
		}
	}
}

// TestEncodeLabelProtectsBoundaries checks that a merge can never cross a
// hyphen or a digit span, even when the merge table names such a pair.
func TestEncodeLabelProtectsBoundaries(t *testing.T) {
	fams := AnalyzeFamilies([]string{"www-01", "www-02"}, 2, 3)
	merges := append(slices.Clone(wordMerges),
		Merge{"ftp", "prod"}, // across a hyphen
		Merge{"www", "0"},    // into a digit span
		Merge{"0", "1"},      // inside a digit span
	)
	tk := build(t, merges, fams)

	if got := tokens(t, tk, "ftp-prod"); got != "[ftp] [-] [prod]" {
		t.Errorf("a merge crossed the hyphen: %s", got)
	}
	if got := tokens(t, tk, "www-01"); got != "[www] [-] {N2}" {
		t.Errorf("a merge reached into the pattern: %s", got)
	}
	// With no family the digits stay literal, one token each, and the merge
	// naming the digit pair still does not apply.
	plain := build(t, merges, AnalyzeFamilies(nil, 2, 3))
	if got := tokens(t, plain, "www01"); got != "[www] [0] [1]" {
		t.Errorf("a merge joined two digits: %s", got)
	}
}

// TestBaseCharactersSurvive checks that every single character is still a
// token of its own after merging, so a learned word never removes the
// characters it was built from.
func TestBaseCharactersSurvive(t *testing.T) {
	tk := build(t, wordMerges, AnalyzeFamilies(nil, 2, 3))
	for _, s := range BaseLiterals() {
		if _, ok := tk.Vocab().LiteralID(s); !ok {
			t.Errorf("the base character %q is missing from the vocabulary", s)
		}
	}
}

func TestEncodeLabelRejectsOutsideProfile(t *testing.T) {
	tk := build(t, nil, AnalyzeFamilies(nil, 2, 3))
	for _, label := range []string{"", "_tcp", "www.example.com", "-ftp", "xn--blbr-rrad", strings.Repeat("a", 64)} {
		if _, err := tk.EncodeLabel(label); err == nil {
			t.Errorf("EncodeLabel(%q) was accepted", label)
		}
	}
}

func TestMakeSketch(t *testing.T) {
	tests := []struct {
		label  string
		parts  string
		values string
	}{
		{"www-01", "www-|", "01"},
		{"www1", "www|", "1"},
		{"mail", "mail", ""},
		{"01a", "|a", "01"},
		{"a1b2c", "a|b|c", "1,2"},
	}
	for _, tt := range tests {
		s := MakeSketch(tt.label)
		if got := strings.Join(s.Parts, "|"); got != tt.parts {
			t.Errorf("MakeSketch(%q).Parts = %q, want %q", tt.label, got, tt.parts)
		}
		if got := strings.Join(s.Values, ","); got != tt.values {
			t.Errorf("MakeSketch(%q).Values = %q, want %q", tt.label, got, tt.values)
		}
	}
	// Width is part of a sketch's identity: 01 and 1 are different value
	// spaces and must never share a family.
	if MakeSketch("www-01").Key() == MakeSketch("www-1").Key() {
		t.Error("www-01 and www-1 share a sketch key")
	}
}

func TestAnalyzeFamilies(t *testing.T) {
	tests := []struct {
		name     string
		labels   []string
		minSup   uint64
		maxWidth uint8
		want     []string // Family.String of each family
	}{
		{
			name:   "two values of the same shape become a family",
			labels: []string{"www-01", "www-02"}, minSup: 2, maxWidth: 3,
			want: []string{"www-{N2}"},
		},
		{
			name:   "one isolated digit span does not generalize",
			labels: []string{"ipv6"}, minSup: 1, maxWidth: 3,
			want: nil,
		},
		{
			name:   "one value repeated is still one value",
			labels: []string{"www-01"}, minSup: 1, maxWidth: 3,
			want: nil,
		},
		{
			name:   "different widths are different families",
			labels: []string{"www1", "www2", "www01", "www02"}, minSup: 2, maxWidth: 3,
			want: []string{"www{N1}", "www{N2}"},
		},
		{
			name:   "support below the threshold does not generalize",
			labels: []string{"www-01", "www-02"}, minSup: 3, maxWidth: 3,
			want: nil,
		},
		{
			name:   "a width over the maximum stays literal",
			labels: []string{"www-01", "www-02"}, minSup: 2, maxWidth: 1,
			want: nil,
		},
		{
			name:   "patterns turned off entirely",
			labels: []string{"www-01", "www-02"}, minSup: 2, maxWidth: 0,
			want: nil,
		},
		{
			name:   "each slot is judged on its own",
			labels: []string{"a1b1", "a1b2"}, minSup: 2, maxWidth: 3,
			// The first slot was seen with one value only, so it stays
			// literal; the second has two and generalizes.
			want: []string{"a(N1)b{N1}"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := AnalyzeFamilies(tt.labels, tt.minSup, tt.maxWidth)
			var got []string
			for _, f := range fs.All() {
				got = append(got, f.String())
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("families = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAnalyzeFamiliesOrderIndependent(t *testing.T) {
	a := AnalyzeFamilies([]string{"www-01", "www-02", "mail1", "mail2"}, 2, 3)
	b := AnalyzeFamilies([]string{"mail2", "www-02", "mail1", "www-01"}, 2, 3)
	var sa, sb []string
	for _, f := range a.All() {
		sa = append(sa, f.String())
	}
	for _, f := range b.All() {
		sb = append(sb, f.String())
	}
	if strings.Join(sa, ",") != strings.Join(sb, ",") {
		t.Errorf("%v and %v differ", sa, sb)
	}
}

func TestNewFamiliesRejectsBadWidths(t *testing.T) {
	for _, f := range []*Family{
		{Parts: []string{"www", ""}, Widths: []uint8{0}, Generalized: []bool{true}, Support: 2},
		{Parts: []string{"www", ""}, Widths: []uint8{MaxNumericWidth + 1}, Generalized: []bool{true}, Support: 2},
		{Parts: []string{"www"}, Widths: nil, Generalized: nil, Support: 2},
		{Parts: []string{"www", ""}, Widths: []uint8{2}, Generalized: []bool{false}, Support: 2},
		{Parts: []string{"www"}, Widths: []uint8{2}, Generalized: []bool{true}, Support: 2},
	} {
		if _, err := NewFamilies([]*Family{f}); err == nil {
			t.Errorf("NewFamilies accepted %+v", f)
		}
	}
}

func spansOf(labels []string) [][]string {
	out := make([][]string, len(labels))
	for i, l := range labels {
		out[i] = LetterSpans(l)
	}
	return out
}

func mergeNames(merges []Merge) string {
	parts := make([]string, len(merges))
	for i, m := range merges {
		parts[i] = m.Left + "+" + m.Right
	}
	return strings.Join(parts, " ")
}

func TestTrainBPE(t *testing.T) {
	// Each of these entries is one source unit, and a pair gets one vote per
	// unit. (p,r) is in four of them, so it is merged first.
	labels := []string{"prod", "prod-01", "production", "proxy", "api", "apid"}
	merges := TrainBPE(spansOf(labels), 2, 2)
	if len(merges) != 2 {
		t.Fatalf("merges = %s, want 2", mergeNames(merges))
	}
	if merges[0] != (Merge{"p", "r"}) {
		t.Errorf("the first merge is %v, want p+r, the best supported pair", merges[0])
	}
}

// TestTrainBPEStopsAtSupport checks that a small corpus does not get
// artificial tokens just to reach the vocabulary budget.
func TestTrainBPEStopsAtSupport(t *testing.T) {
	merges := TrainBPE(spansOf([]string{"abc", "xyz"}), 100, 2)
	if len(merges) != 0 {
		t.Errorf("merges = %s, want none: no pair has two entries behind it", mergeNames(merges))
	}
	merges = TrainBPE(spansOf([]string{"abc", "abd"}), 100, 2)
	if len(merges) != 1 || merges[0] != (Merge{"a", "b"}) {
		t.Errorf("merges = %s, want just a+b", mergeNames(merges))
	}
}

// TestTrainBPETieBreak checks the documented tie-break: equal support is
// resolved by the left token and then the right token, ascending.
func TestTrainBPETieBreak(t *testing.T) {
	// (c,d) and (a,b) both have two entries behind them.
	labels := []string{"cd", "cdx", "ab", "aby"}
	merges := TrainBPE(spansOf(labels), 1, 2)
	if len(merges) == 0 || merges[0] != (Merge{"a", "b"}) {
		t.Errorf("merges = %s, want a+b first", mergeNames(merges))
	}
}

// TestTrainBPEOverlappingPairs checks that overlapping occurrences are merged
// left to right and not doubled.
func TestTrainBPEOverlappingPairs(t *testing.T) {
	merges := TrainBPE(spansOf([]string{"aaa", "aaab"}), 1, 1)
	if len(merges) != 1 || merges[0] != (Merge{"a", "a"}) {
		t.Fatalf("merges = %s, want a+a", mergeNames(merges))
	}
	tk := build(t, merges, AnalyzeFamilies(nil, 2, 3))
	if got := tokens(t, tk, "aaa"); got != "[aa] [a]" {
		t.Errorf("EncodeLabel(aaa) = %s, want [aa] [a]", got)
	}
}

// TestTrainBPEOrderIndependent checks that reading the same corpus in another
// order gives the same merges, which is what makes a model reproducible.
func TestTrainBPEOrderIndependent(t *testing.T) {
	labels := []string{"prod", "prod-01", "production", "proxy", "api", "apid", "backup", "backup-prod"}
	a := TrainBPE(spansOf(labels), 16, 2)
	reversed := slices.Clone(labels)
	slices.Reverse(reversed)
	b := TrainBPE(spansOf(reversed), 16, 2)
	if mergeNames(a) != mergeNames(b) {
		t.Errorf("merges differ by input order:\n %s\n %s", mergeNames(a), mergeNames(b))
	}
}

func TestTrainBPEBudget(t *testing.T) {
	labels := []string{"production", "productive", "produce", "product", "produces"}
	for _, budget := range []int{0, 1, 3} {
		if got := TrainBPE(spansOf(labels), budget, 2); len(got) > budget {
			t.Errorf("budget %d gave %d merges: %s", budget, len(got), mergeNames(got))
		}
	}
}

func TestLetterSpans(t *testing.T) {
	tests := []struct{ label, want string }{
		{"ftp-prod", "ftp,prod"},
		{"www-01", "www"},
		{"web-prod-01", "web,prod"},
		{"01", ""},
		{"a1b", "a,b"},
	}
	for _, tt := range tests {
		if got := strings.Join(LetterSpans(tt.label), ","); got != tt.want {
			t.Errorf("LetterSpans(%q) = %q, want %q", tt.label, got, tt.want)
		}
	}
}

func TestVocabFromRejectsBadTables(t *testing.T) {
	good := NewVocab().Tokens()
	bad := [][]Token{
		nil,
		good[:3],
		{{Kind: KindEOS}, {Kind: KindBOS}, {Kind: KindLabelStart}, {Kind: KindLabelEnd}},
		append(slices.Clone(good), Token{Kind: KindLiteral}),
		append(slices.Clone(good), Token{Kind: KindNumeric, Width: 0}),
		append(slices.Clone(good), Token{Kind: KindNumeric, Width: MaxNumericWidth + 1}),
		append(slices.Clone(good), Token{Kind: KindNumeric, Width: 2, Literal: "x"}),
		append(slices.Clone(good), Token{Kind: KindBOS}),
		append(slices.Clone(good), Token{Kind: KindLiteral, Literal: "a"}, Token{Kind: KindLiteral, Literal: "a"}),
		append(slices.Clone(good), Token{Kind: Kind(99)}),
	}
	for i, tokens := range bad {
		if _, err := VocabFrom(tokens); err == nil {
			t.Errorf("case %d: VocabFrom accepted an invalid token table", i)
		}
	}
	if _, err := VocabFrom(slices.Clone(good)); err != nil {
		t.Errorf("VocabFrom rejected a valid table: %v", err)
	}
}
