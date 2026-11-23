package model

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/activedns/activedns-cli/internal/corpus"

	"github.com/activedns/activedns-cli/internal/tokenizer"
)

// TrainOptions is the training configuration. The defaults in the CLI are
// development starting points to be measured, not values this plan claims are
// optimal.
type TrainOptions struct {
	// CorpusKind says what the input was. A dictionary must not be recorded
	// as DNS observations.
	CorpusKind string
	// SupportKind is the unit a feature's support counts. For a wordlist it
	// is one unique entry, which is not a domain.
	SupportKind string

	MaxContext        int
	VocabSize         int
	MinPairSupport    uint64
	MinPatternSupport uint64
	MinContextSupport uint64
	NumericMaxWidth   uint8

	Tau     float64
	Alpha   float64
	Epsilon float64
}

// ErrNoData is returned when the input held no usable training data. No model
// file is written in that case.
var ErrNoData = errors.New("no valid training data")

// canonical sorts the entries by label, sums the weights of a repeated label
// and checks that every weight is usable. A zero weight is rejected rather
// than treated as 1: it would silently become a label the model can generate
// as if it had been observed.
func canonical(entries []corpus.Entry) ([]corpus.Entry, error) {
	if len(entries) == 0 {
		return nil, ErrNoData
	}
	out := slices.Clone(entries)
	slices.SortFunc(out, func(a, b corpus.Entry) int { return strings.Compare(a.Label, b.Label) })
	n := 0
	var total uint64
	for i, e := range out {
		switch {
		case e.Label == "":
			return nil, errors.New("an entry has no label")
		case e.Weight == 0:
			return nil, fmt.Errorf("entry %q has a weight of zero", e.Label)
		case e.Weight > corpus.MaxWeight:
			return nil, fmt.Errorf("entry %q has a weight above the limit of %d", e.Label, uint64(corpus.MaxWeight))
		}
		if total > math.MaxUint64-e.Weight {
			return nil, errors.New("the weights of the input sum beyond what a counter holds")
		}
		total += e.Weight
		if i > 0 && out[n-1].Label == e.Label {
			out[n-1].Weight += e.Weight
			continue
		}
		out[n] = e
		n++
	}
	return out[:n], nil
}

// Train builds a model from normalized entries.
//
// Each distinct label is one source unit, and a feature gets at most one vote
// per unit, so a feature repeated inside one label does not count twice. An
// entry's weight is what that one vote is worth, so a label the input counted
// 10 000 times pulls the transition probabilities ten thousand times as hard
// as one counted once.
//
// Weights move probabilities and nothing else. The numeric families, the BPE
// merges and a context's own support all go on counts of distinct units, so no
// single label, however frequent, can buy a sub-word, license a pattern or win
// the model's full trust in a context it is the only evidence for.
//
// The entries are sorted and deduplicated here rather than being assumed so:
// the same data in a different order has to give the same counters, byte for
// byte, and that guarantee should not rest on what the caller remembered to
// do. A repeated label has its weights summed.
//
// The steps are the numeric family analysis, the protected BPE training, the
// frozen vocabulary, and then the weighted n-gram and value counting over the
// canonical encoding of every entry.
func Train(ctx context.Context, entries []corpus.Entry, opt TrainOptions) (*Model, error) {
	entries, err := canonical(entries)
	if err != nil {
		return nil, err
	}
	labels := corpus.Labels(entries)
	if opt.MaxContext < 0 || opt.MaxContext > MaxContextTokens {
		return nil, fmt.Errorf("context %d is outside 0..%d", opt.MaxContext, MaxContextTokens)
	}
	if opt.NumericMaxWidth > tokenizer.MaxNumericWidth {
		return nil, fmt.Errorf("numeric width %d is above the limit of %d", opt.NumericMaxWidth, tokenizer.MaxNumericWidth)
	}
	if opt.MinContextSupport == 0 {
		opt.MinContextSupport = 1
	}

	fams := tokenizer.AnalyzeFamilies(labels, opt.MinPatternSupport, opt.NumericMaxWidth)

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spans := make([][]string, len(labels))
	for i, l := range labels {
		spans[i] = tokenizer.LetterSpans(l)
	}
	merges := tokenizer.TrainBPE(spans, opt.VocabSize, opt.MinPairSupport)

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	v := tokenizer.NewVocab()
	base := tokenizer.BaseLiterals()
	for _, s := range base {
		v.Add(tokenizer.Token{Kind: tokenizer.KindLiteral, Literal: s})
	}
	widths := fams.Widths()
	for _, w := range widths {
		v.Add(tokenizer.Token{Kind: tokenizer.KindNumeric, Width: w})
	}
	for _, mg := range merges {
		v.Add(tokenizer.Token{Kind: tokenizer.KindLiteral, Literal: mg.Result()})
	}
	tok := tokenizer.New(v, merges, fams)

	cnt, err := count(ctx, tok, entries, opt.MaxContext)
	if err != nil {
		return nil, err
	}

	m := &Model{
		FormatVersion: FormatVersion,
		Kind:          KindHybrid,
		Capabilities:  capabilities(widths),
		SupportKind:   opt.SupportKind,
		RankSemantics: RankBestPath,
		Profile:       ProfileASCIIHostname,
		NumericPolicy: NumericPolicySupportedFamilies,
		Training: Training{
			CorpusKind:        opt.CorpusKind,
			TokenizerKind:     TokenizerProtectedBPE,
			VocabPolicy:       VocabPolicyLearnedMerges,
			MaxContextTokens:  opt.MaxContext,
			NumericMaxWidth:   opt.NumericMaxWidth,
			VocabSize:         opt.VocabSize,
			MinPairSupport:    opt.MinPairSupport,
			MinPatternSupport: opt.MinPatternSupport,
			MinContextSupport: opt.MinContextSupport,
			WeightPolicy:      weightPolicy(entries),
			Tau:               opt.Tau,
			Alpha:             opt.Alpha,
			Epsilon:           opt.Epsilon,
		},
		Tokens:   v.Tokens(),
		Merges:   merges,
		Families: fams.All(),
	}
	m.Contexts, m.Transitions, m.PatternValues = cnt.tables(opt.MinContextSupport)
	m.Statistics = Statistics{
		Entries:          len(entries),
		TotalWeight:      cnt.weight,
		Tokens:           v.Len(),
		StructuralTokens: tokenizer.NumFixed,
		BaseLiterals:     len(base),
		NumericTokens:    len(widths),
		LearnedMerges:    len(merges),
		Families:         len(fams.All()),
		Contexts:         len(m.Contexts),
		Transitions:      countTransitions(m.Transitions),
		ValueSets:        len(m.PatternValues),
		TokensPerEntry:   float64(cnt.tokens) / float64(len(entries)),
	}
	m.CorpusFingerprint = fingerprintCorpus(entries)
	m.ConfigFingerprint = fingerprintConfig(m)

	if err := m.Prepare(); err != nil {
		return nil, fmt.Errorf("the trained model does not validate: %w", err)
	}
	if err := m.SetID(); err != nil {
		return nil, err
	}
	return m, nil
}

func capabilities(widths []uint8) []string {
	caps := []string{CapSingleLabel}
	if len(widths) > 0 {
		caps = append(caps, CapNumericPatterns)
	}
	return caps
}

func countTransitions(ts []Transition) int {
	n := 0
	for _, t := range ts {
		n += len(t.Next)
	}
	return n
}

// counter holds a feature's running total and the last source unit that added
// to it, which is how a feature repeated inside one unit is counted once.
type counter struct {
	total uint64
	last  int32
}

type counters struct {
	contexts map[string]counter
	trans    map[string]counter
	values   map[string]counter
	tokens   int
	weight   uint64
}

// count encodes every entry and counts the features it supports. A context
// gains one per unit and a transition or value gains that unit's weight: the
// two quantities answer different questions and only one of them is about how
// often a name occurs.
func count(ctx context.Context, tok *tokenizer.Tokenizer, entries []corpus.Entry, k int) (*counters, error) {
	c := &counters{
		contexts: make(map[string]counter),
		trans:    make(map[string]counter),
		values:   make(map[string]counter),
	}
	seq := make([]TokenID, 0, 72)
	key := make([]byte, 0, 32)
	for i, entry := range entries {
		if i%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		label := entry.Label
		enc, err := tok.EncodeLabel(label)
		if err != nil {
			return nil, fmt.Errorf("encoding %q: %w", label, err)
		}
		c.tokens += len(enc.Tokens)
		c.weight += entry.Weight

		seq = append(seq[:0], tokenizer.IDBOS, tokenizer.IDLabelStart)
		seq = append(seq, enc.Tokens...)
		seq = append(seq, tokenizer.IDLabelEnd, tokenizer.IDEOS)

		unit := int32(i) + 1 // 0 is "no unit yet"
		for pos := 1; pos < len(seq); pos++ {
			slotValue := ""
			if j := slices.Index(enc.Slots, pos-2); j >= 0 {
				slotValue = enc.Values[j]
			}
			for l := 0; l <= min(k, pos); l++ {
				hist := seq[pos-l : pos]
				key = appendHistKey(key[:0], hist)
				vote(c.contexts, string(key), unit, 1)
				n := len(key)
				key = binary.AppendUvarint(key, uint64(seq[pos]))
				vote(c.trans, string(key), unit, entry.Weight)
				if slotValue != "" {
					key = append(key[:n], tok.Vocab().Token(seq[pos]).Width)
					key = append(key, slotValue...)
					vote(c.values, string(key), unit, entry.Weight)
				}
			}
		}
	}
	return c, nil
}

// vote adds by to a feature's total, once for the given unit. The weights are
// bounded per entry and in total by canonical above, so the sum here cannot
// wrap: a feature's total is at most the total weight of the input.
func vote(m map[string]counter, key string, unit int32, by uint64) {
	c := m[key]
	if c.last == unit {
		return
	}
	c.last = unit
	c.total += by
	m[key] = c
}

// tables turns the counters into the model's sorted tables. A context below
// minSupport keeps its counts: the interpolation weight, not the table, is
// where the threshold applies, so a rare context can still back off cleanly.
func (c *counters) tables(minSupport uint64) ([]Context, []Transition, []ValueSet) {
	histories := make([]string, 0, len(c.contexts))
	for k := range c.contexts {
		histories = append(histories, k)
	}
	decoded := make(map[string][]TokenID, len(histories))
	for _, k := range histories {
		h, _ := decodeHistKey(k)
		decoded[k] = h
	}
	slices.SortFunc(histories, func(a, b string) int { return compareHist(decoded[a], decoded[b]) })

	contexts := make([]Context, 0, len(histories))
	for _, k := range histories {
		contexts = append(contexts, Context{History: decoded[k], Support: c.contexts[k].total})
	}

	byHistory := make(map[string][]Next, len(histories))
	for k, v := range c.trans {
		_, n := decodeHistKey(k)
		next, _ := uvarintAt(k, n)
		byHistory[k[:n]] = append(byHistory[k[:n]], Next{Token: TokenID(next), Weight: v.total})
	}
	transitions := make([]Transition, 0, len(byHistory))
	for _, k := range histories {
		next := byHistory[k]
		if len(next) == 0 {
			continue
		}
		slices.SortFunc(next, func(a, b Next) int { return int(a.Token) - int(b.Token) })
		transitions = append(transitions, Transition{History: decoded[k], Next: next})
	}

	type vkey struct {
		hist  string
		width uint8
	}
	byValue := make(map[vkey][]Value)
	for k, v := range c.values {
		_, n := decodeHistKey(k)
		width := k[n]
		byValue[vkey{k[:n], width}] = append(byValue[vkey{k[:n], width}], Value{Value: k[n+1:], Weight: v.total})
	}
	sets := make([]ValueSet, 0, len(byValue))
	for k, vals := range byValue {
		slices.SortFunc(vals, func(a, b Value) int {
			if a.Value < b.Value {
				return -1
			}
			if a.Value > b.Value {
				return 1
			}
			return 0
		})
		h, _ := decodeHistKey(k.hist)
		sets = append(sets, ValueSet{History: h, Width: k.width, Values: vals})
	}
	slices.SortFunc(sets, func(a, b ValueSet) int {
		if n := compareHist(a.History, b.History); n != 0 {
			return n
		}
		return int(a.Width) - int(b.Width)
	})
	return contexts, transitions, sets
}

// compareHist orders histories by length and then element by element, which is
// a stable order independent of map iteration.
func compareHist(a, b []TokenID) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	for i := range a {
		if a[i] != b[i] {
			return int(a[i]) - int(b[i])
		}
	}
	return 0
}

func appendHistKey(b []byte, h []TokenID) []byte {
	b = binary.AppendUvarint(b, uint64(len(h)))
	for _, id := range h {
		b = binary.AppendUvarint(b, uint64(id))
	}
	return b
}

// uvarintAt reads a varint from s at i and returns it with the next offset.
func uvarintAt(s string, i int) (uint64, int) {
	var x uint64
	var shift uint
	for ; i < len(s); i++ {
		b := s[i]
		x |= uint64(b&0x7f) << shift
		if b < 0x80 {
			return x, i + 1
		}
		shift += 7
	}
	return 0, len(s)
}

// decodeHistKey reads the history a key starts with and returns it with the
// offset of whatever follows.
func decodeHistKey(k string) ([]TokenID, int) {
	n, i := uvarintAt(k, 0)
	if n == 0 {
		return nil, i
	}
	h := make([]TokenID, 0, n)
	for j := uint64(0); j < n; j++ {
		var id uint64
		id, i = uvarintAt(k, i)
		h = append(h, TokenID(id))
	}
	return h, i
}

// fingerprintCorpus identifies the normalized training data, so that two
// models can be told apart by input as well as by configuration. The weights
// are part of the input: the same words counted differently are not the same
// corpus and must not share a fingerprint.
func fingerprintCorpus(entries []corpus.Entry) string {
	h := sha256.New()
	for _, e := range entries {
		fmt.Fprintf(h, "%d %s\n", e.Weight, e.Label)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// weightPolicy records how the input was weighted, so that a model says on its
// face whether its probabilities came from counts or from a bare wordlist.
func weightPolicy(entries []corpus.Entry) string {
	for _, e := range entries {
		if e.Weight != 1 {
			return WeightPolicyCounts
		}
	}
	return WeightPolicyUniform
}

// fingerprintConfig identifies the training configuration and the policies
// that decide tokenization and scoring. A change in either must give a new
// model identity.
func fingerprintConfig(m *Model) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%s\n%s\n%s\n%s\n%s\n%s\n%d\n%d\n%d\n%d\n%d\n%d\n%g\n%g\n%g\n%s\n",
		m.Kind, m.SupportKind, m.RankSemantics, m.Profile, m.NumericPolicy,
		m.Training.TokenizerKind, m.Training.VocabPolicy,
		m.Training.MaxContextTokens, m.Training.NumericMaxWidth, m.Training.VocabSize,
		m.Training.MinPairSupport, m.Training.MinPatternSupport, m.Training.MinContextSupport,
		m.Training.Tau, m.Training.Alpha, m.Training.Epsilon, m.Training.WeightPolicy)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}
