// Package model holds the trained hybrid token model: the tokenizer, the
// support weighted token n-grams, the numeric value distributions, and the
// metadata that says what the model was trained on and what it can do.
//
// A weight in this model describes how the model generates names. It is not a
// calibrated probability that a host exists in DNS, and a score is reported as
// a cost, never as a confidence.
package model

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"

	"github.com/activedns/activedns-cli/internal/tokenizer"
)

// TokenID is the vocabulary index of a token.
type TokenID = tokenizer.TokenID

// FormatVersion is the model format this build writes and accepts.
//
// Version 2 replaced the support of a transition and of a pattern value with a
// weight. The two are the same number on input without counts, but the field
// means something wider now, so a version 1 file is rejected rather than read
// as if its counts had been weights.
const FormatVersion = 2

// The fixed vocabulary of the format. A model naming anything else is
// rejected at load instead of being used with a guessed meaning.
const (
	KindHybrid = "hybrid_token_markov"

	SupportUniqueEntry = "unique_entry"
	SupportDomain      = "registrable_domain"

	RankBestPath = "best_path"

	ProfileASCIIHostname = "ascii_hostname_v1"

	NumericPolicySupportedFamilies = "supported_families_v1"

	TokenizerProtectedBPE = "protected_bpe_v1"

	// VocabPolicyLearnedMerges says -vocab-size counts learned merges only.
	// The structural tokens, the base characters and the {Nw} tokens come in
	// addition.
	VocabPolicyLearnedMerges = "learned_merges_only_v1"
)

// Capabilities a model may declare. An unknown one is an error at load.
const (
	// CapSingleLabel is generating one new label in front of an anchor.
	CapSingleLabel = "single_label"
	// CapNumericPatterns is generating {Nw} slots with ranked values.
	CapNumericPatterns = "numeric_patterns"
	// CapMultiLabel is generating several new DNS levels. A dictionary model
	// never has it: single labels on separate lines teach no hierarchy.
	CapMultiLabel = "multi_label"
)

var knownCapabilities = []string{CapSingleLabel, CapNumericPatterns, CapMultiLabel}

// MaxContextTokens is the widest Markov context the format allows. It bounds a
// generator state to a fixed size history.
const MaxContextTokens = 8

// Training is the configuration a model was trained with. It is stored so that
// a model can be inspected, reproduced and compared without the training file.
type Training struct {
	CorpusKind        string  `json:"corpus_kind"`
	TokenizerKind     string  `json:"tokenizer_kind"`
	VocabPolicy       string  `json:"vocab_policy"`
	MaxContextTokens  int     `json:"max_context_tokens"`
	NumericMaxWidth   uint8   `json:"numeric_max_width"`
	VocabSize         int     `json:"vocab_size"`
	MinPairSupport    uint64  `json:"min_pair_support"`
	MinPatternSupport uint64  `json:"min_pattern_support"`
	MinContextSupport uint64  `json:"min_context_support"`
	Tau               float64 `json:"tau"`
	Alpha             float64 `json:"alpha"`
	Epsilon           float64 `json:"epsilon"`
	WeightPolicy      string  `json:"weight_policy"`
}

// The weighting policies. They say where a transition's weight came from, so
// that a model trained on a bare wordlist is never read as one that knows how
// often a name occurs.
const (
	// WeightPolicyUniform is one vote per distinct label: the input carried
	// no counts, or every count was 1.
	WeightPolicyUniform = "uniform_v1"
	// WeightPolicyCounts is one vote per distinct label, worth the count
	// the input gave it.
	WeightPolicyCounts = "line_counts_v1"
)

// A Next is one outgoing token of a context with its weight: the weights of
// the source units that took it, summed, counting each unit once. On input
// without counts every unit weighs 1 and the weight is the number of units.
//
// It is deliberately not the same quantity as Context.Support. A weight is the
// numerator of the token distribution, where a frequent label should count for
// more; the support below decides how far the model trusts a context at all,
// where one label should not count for more however frequent it is.
type Next struct {
	Token  TokenID
	Weight uint64
}

// A Transition is the outgoing tokens of one context, sorted by token ID.
type Transition struct {
	History []TokenID
	Next    []Next
}

// A Context is the support of a context itself, which is how many distinct
// source units it was seen in. It is the denominator of the interpolation
// weight, never of the token distribution.
//
// It counts units and not their weights on purpose. A context seen in one
// label is thin evidence about what follows it, and a count of a million
// beside that label does not make it thicker; weighting this would let a
// single frequent word win the model's full trust.
type Context struct {
	History []TokenID
	Support uint64
}

// A Value is one concrete value of a numeric slot with its weight, summed the
// same way as a transition's.
type Value struct {
	Value  string
	Weight uint64
}

// A ValueSet is the observed values of a numeric slot after one context.
// Pattern support and value support are different counts: one source unit can
// contribute several values of the same family.
type ValueSet struct {
	History []TokenID
	Width   uint8
	Values  []Value
}

// Statistics is descriptive counting about the training run.
type Statistics struct {
	Entries          int            `json:"entries"`
	TotalWeight      uint64         `json:"total_weight"`
	CountedLines     int            `json:"counted_lines"`
	InputLines       int            `json:"input_lines"`
	SkippedLines     int            `json:"skipped_lines"`
	SkipReasons      map[string]int `json:"skipped_reasons,omitempty"`
	Tokens           int            `json:"tokens"`
	StructuralTokens int            `json:"structural_tokens"`
	BaseLiterals     int            `json:"base_literals"`
	NumericTokens    int            `json:"numeric_tokens"`
	LearnedMerges    int            `json:"learned_merges"`
	Families         int            `json:"pattern_families"`
	Contexts         int            `json:"contexts"`
	Transitions      int            `json:"transitions"`
	ValueSets        int            `json:"pattern_value_sets"`
	TokensPerEntry   float64        `json:"mean_tokens_per_entry"`
}

// A Model is a complete, self-contained model: everything needed to tokenize,
// score and generate, with no reference to the training corpus.
//
// The exported fields are the stored content. Prepare builds the lookup
// structures from them and must be called before Dist, ValueDist or PathCost.
type Model struct {
	FormatVersion int
	Kind          string
	Capabilities  []string
	SupportKind   string
	RankSemantics string
	Profile       string
	NumericPolicy string
	Training      Training

	Tokens   []tokenizer.Token
	Merges   []tokenizer.Merge
	Families []*tokenizer.Family

	Transitions   []Transition
	Contexts      []Context
	PatternValues []ValueSet

	Statistics        Statistics
	CorpusFingerprint string
	ConfigFingerprint string
	ID                string

	// derived by Prepare
	vocab     *tokenizer.Vocab
	tok       *tokenizer.Tokenizer
	trans     map[string]*transEntry
	contexts  map[string]uint64
	values    map[string]*valueEntry
	base      []float64
	baseOrder []Entry
	distCache map[string]*Dist
	valCache  map[string]*ValueDist
}

type transEntry struct {
	next  []Next
	total uint64
}

type valueEntry struct {
	set   *ValueSet
	total uint64
}

// distCacheLimit bounds the cached next-token distributions. On overflow the
// cache is cleared whole: deterministic, and far cheaper than recomputing a
// distribution for every state.
const distCacheLimit = 8192

// Prepare builds the lookup structures and validates the model. It is called
// by Read and must be called on a model built in memory.
func (m *Model) Prepare() error {
	if err := m.validateHeader(); err != nil {
		return err
	}
	v, err := tokenizer.VocabFrom(m.Tokens)
	if err != nil {
		return err
	}
	fams, err := tokenizer.NewFamilies(m.Families)
	if err != nil {
		return err
	}
	for i, mg := range m.Merges {
		if mg.Left == "" || mg.Right == "" {
			return fmt.Errorf("merge %d: empty side", i)
		}
		if _, ok := v.LiteralID(mg.Result()); !ok {
			return fmt.Errorf("merge %d: %q is not in the vocabulary", i, mg.Result())
		}
	}
	for _, w := range fams.Widths() {
		if _, ok := v.NumericID(w); !ok {
			return fmt.Errorf("a pattern family generalizes width %d but there is no {N%d} token", w, w)
		}
	}
	m.vocab = v
	m.tok = tokenizer.New(v, m.Merges, fams)

	m.contexts = make(map[string]uint64, len(m.Contexts))
	for i := range m.Contexts {
		c := &m.Contexts[i]
		if err := m.checkHistory(c.History); err != nil {
			return fmt.Errorf("context %d: %w", i, err)
		}
		if c.Support == 0 {
			return fmt.Errorf("context %d: zero support", i)
		}
		key := HistKey(c.History)
		if _, dup := m.contexts[key]; dup {
			return fmt.Errorf("context %d: duplicate history", i)
		}
		m.contexts[key] = c.Support
	}

	m.trans = make(map[string]*transEntry, len(m.Transitions))
	for i := range m.Transitions {
		t := &m.Transitions[i]
		if err := m.checkHistory(t.History); err != nil {
			return fmt.Errorf("transition %d: %w", i, err)
		}
		if len(t.Next) == 0 {
			return fmt.Errorf("transition %d: no outgoing token", i)
		}
		e := &transEntry{next: t.Next}
		for j, n := range t.Next {
			if int(n.Token) >= len(m.Tokens) {
				return fmt.Errorf("transition %d: token %d is outside the vocabulary", i, n.Token)
			}
			if n.Token == tokenizer.IDBOS {
				return fmt.Errorf("transition %d: <bos> is never predicted", i)
			}
			if n.Weight == 0 {
				return fmt.Errorf("transition %d: zero weight", i)
			}
			if j > 0 && t.Next[j-1].Token >= n.Token {
				return fmt.Errorf("transition %d: outgoing tokens are not sorted", i)
			}
			if e.total > math.MaxUint64-n.Weight {
				return fmt.Errorf("transition %d: weight overflows", i)
			}
			e.total += n.Weight
		}
		key := HistKey(t.History)
		if _, dup := m.trans[key]; dup {
			return fmt.Errorf("transition %d: duplicate history", i)
		}
		if _, ok := m.contexts[key]; !ok {
			return fmt.Errorf("transition %d: history has no context support", i)
		}
		m.trans[key] = e
	}

	m.values = make(map[string]*valueEntry, len(m.PatternValues))
	for i := range m.PatternValues {
		s := &m.PatternValues[i]
		if err := m.checkHistory(s.History); err != nil {
			return fmt.Errorf("pattern values %d: %w", i, err)
		}
		if s.Width < 1 || s.Width > tokenizer.MaxNumericWidth {
			return fmt.Errorf("pattern values %d: width %d outside 1..%d", i, s.Width, tokenizer.MaxNumericWidth)
		}
		if len(s.Values) == 0 {
			return fmt.Errorf("pattern values %d: no value", i)
		}
		e := &valueEntry{set: s}
		for j, val := range s.Values {
			if len(val.Value) != int(s.Width) {
				return fmt.Errorf("pattern values %d: value %q is not %d digits", i, val.Value, s.Width)
			}
			for k := 0; k < len(val.Value); k++ {
				if val.Value[k] < '0' || val.Value[k] > '9' {
					return fmt.Errorf("pattern values %d: value %q is not decimal", i, val.Value)
				}
			}
			if val.Weight == 0 {
				return fmt.Errorf("pattern values %d: zero weight", i)
			}
			if j > 0 && s.Values[j-1].Value >= val.Value {
				return fmt.Errorf("pattern values %d: values are not sorted", i)
			}
			if e.total > math.MaxUint64-val.Weight {
				return fmt.Errorf("pattern values %d: weight overflows", i)
			}
			e.total += val.Weight
		}
		key := valueKey(s.History, s.Width)
		if _, dup := m.values[key]; dup {
			return fmt.Errorf("pattern values %d: duplicate history and width", i)
		}
		m.values[key] = e
	}

	m.buildBase()
	m.distCache = make(map[string]*Dist)
	m.valCache = make(map[string]*ValueDist)
	return nil
}

func (m *Model) validateHeader() error {
	if m.FormatVersion != FormatVersion {
		return fmt.Errorf("model format version %d is not supported (this build reads version %d)", m.FormatVersion, FormatVersion)
	}
	if m.Kind != KindHybrid {
		return fmt.Errorf("unknown model kind %q", m.Kind)
	}
	for _, c := range m.Capabilities {
		if !slices.Contains(knownCapabilities, c) {
			return fmt.Errorf("model requires the unknown capability %q", c)
		}
	}
	if m.SupportKind != SupportUniqueEntry && m.SupportKind != SupportDomain {
		return fmt.Errorf("unknown support kind %q", m.SupportKind)
	}
	if m.RankSemantics != RankBestPath {
		return fmt.Errorf("unknown rank semantics %q", m.RankSemantics)
	}
	if m.Profile != ProfileASCIIHostname {
		return fmt.Errorf("unknown normalization profile %q", m.Profile)
	}
	if m.NumericPolicy != NumericPolicySupportedFamilies {
		return fmt.Errorf("unknown numeric policy %q", m.NumericPolicy)
	}
	if m.Training.WeightPolicy != WeightPolicyUniform && m.Training.WeightPolicy != WeightPolicyCounts {
		return fmt.Errorf("unknown weight policy %q", m.Training.WeightPolicy)
	}
	if m.Training.TokenizerKind != TokenizerProtectedBPE {
		return fmt.Errorf("unknown tokenizer kind %q", m.Training.TokenizerKind)
	}
	if m.Training.VocabPolicy != VocabPolicyLearnedMerges {
		return fmt.Errorf("unknown vocabulary policy %q", m.Training.VocabPolicy)
	}
	k := m.Training.MaxContextTokens
	if k < 0 || k > MaxContextTokens {
		return fmt.Errorf("max_context_tokens %d is outside 0..%d", k, MaxContextTokens)
	}
	if m.Training.NumericMaxWidth > tokenizer.MaxNumericWidth {
		return fmt.Errorf("numeric_max_width %d is above the limit of %d", m.Training.NumericMaxWidth, tokenizer.MaxNumericWidth)
	}
	for name, f := range map[string]float64{"tau": m.Training.Tau, "alpha": m.Training.Alpha, "epsilon": m.Training.Epsilon} {
		if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return fmt.Errorf("smoothing parameter %s is %v", name, f)
		}
	}
	if m.Training.Epsilon > 1 {
		return fmt.Errorf("epsilon %v is above 1", m.Training.Epsilon)
	}
	return nil
}

func (m *Model) checkHistory(h []TokenID) error {
	if len(h) > m.Training.MaxContextTokens {
		return fmt.Errorf("history of %d tokens is longer than max_context_tokens %d", len(h), m.Training.MaxContextTokens)
	}
	for _, id := range h {
		if int(id) >= len(m.Tokens) {
			return fmt.Errorf("token %d is outside the vocabulary", id)
		}
	}
	return nil
}

// Vocab returns the vocabulary.
func (m *Model) Vocab() *tokenizer.Vocab { return m.vocab }

// Tokenizer returns the canonical tokenizer.
func (m *Model) Tokenizer() *tokenizer.Tokenizer { return m.tok }

// Token returns one token.
func (m *Model) Token(id TokenID) tokenizer.Token { return m.Tokens[id] }

// Has reports whether the model declares a capability.
func (m *Model) Has(capability string) bool { return slices.Contains(m.Capabilities, capability) }

// HistKey encodes a history as a map key. The length prefix makes a
// concatenation of a history with further fields unambiguous.
func HistKey(h []TokenID) string {
	b := binary.AppendUvarint(make([]byte, 0, len(h)+2), uint64(len(h)))
	for _, id := range h {
		b = binary.AppendUvarint(b, uint64(id))
	}
	return string(b)
}

func valueKey(h []TokenID, w uint8) string {
	return HistKey(h) + string([]byte{w})
}

// buildBase computes the base distribution for the empty history:
//
//	P0(t) = (c(empty,t) + alpha*prior(t)) / (sum_t c(empty,t) + alpha*sum_t prior(t))
//
// prior(t) is 1 for a single alphabetic character and 0 otherwise, so the
// characters a merge was built from keep a small floor. <bos> never gets mass:
// it is start context only and is never predicted.
//
// It also builds the base order once: the tokens that may continue a label,
// sorted by base weight. Every context's distribution reuses that one order,
// which is what keeps a cached distribution small.
func (m *Model) buildBase() {
	m.base = make([]float64, len(m.Tokens))
	alpha := m.Training.Alpha
	var denom float64
	if e := m.trans[HistKey(nil)]; e != nil {
		for _, n := range e.next {
			m.base[n.Token] = float64(n.Weight)
		}
		denom = float64(e.total)
	}
	if alpha > 0 {
		for id, t := range m.Tokens {
			if tokenizer.IsBaseAlpha(t) {
				m.base[id] += alpha
				denom += alpha
			}
		}
	}
	if denom > 0 {
		for i := range m.base {
			m.base[i] /= denom
		}
	}
	m.base[tokenizer.IDBOS] = 0

	m.baseOrder = nil
	for id, p := range m.base {
		if p <= 0 || !inLabel(TokenID(id)) {
			continue
		}
		m.baseOrder = append(m.baseOrder, Entry{TokenID(id), p})
	}
	slices.SortFunc(m.baseOrder, byWeight)
}

// inLabel reports whether a token may continue a label. The other structural
// tokens are handled on their own, because only one of them is ever allowed.
func inLabel(id TokenID) bool {
	switch id {
	case tokenizer.IDBOS, tokenizer.IDLabelStart, tokenizer.IDEOS:
		return false
	}
	return true
}

// byWeight orders entries by weight descending and then by token ascending. It
// is a total order, so the same model always expands in the same sequence.
func byWeight(a, b Entry) int {
	switch {
	case a.Prob > b.Prob:
		return -1
	case a.Prob < b.Prob:
		return 1
	case a.Token < b.Token:
		return -1
	case a.Token > b.Token:
		return 1
	}
	return 0
}

// FullDist returns P(t|hist) for every token ID. It is the whole distribution
// before any grammar or length filtering, and it sums to 1 whenever the model
// has any mass at all. Tests check exactly that.
func (m *Model) FullDist(hist []TokenID) []float64 {
	p := make([]float64, len(m.Tokens))
	copy(p, m.base)
	// Walk the suffixes from the shortest to the longest, which is the
	// interpolation
	//	P(t|h) = lambda(h)*P_ml(t|h) + (1-lambda(h))*P(t|suffix(h))
	// evaluated from the inside out. A context that is missing or below the
	// minimum support has lambda = 0 and leaves the shorter estimate alone.
	for l := 1; l <= len(hist); l++ {
		h := hist[len(hist)-l:]
		key := HistKey(h)
		e := m.trans[key]
		d := m.contexts[key]
		if e == nil || d < m.Training.MinContextSupport || d == 0 {
			continue
		}
		lambda := float64(d) / (float64(d) + m.Training.Tau)
		for i := range p {
			p[i] *= 1 - lambda
		}
		for _, n := range e.next {
			p[n.Token] += lambda * float64(n.Weight) / float64(e.total)
		}
	}
	return p
}

// An Entry is one next token with its combined weight: the whole interpolated
// weight of that token, with every backoff component already folded in. A
// generator sees each token once, never one node per backoff level.
type Entry struct {
	Token TokenID
	Prob  float64
}

// A Dist is a context's next-token distribution, arranged so the generator can
// walk it in cost order without materializing one entry per token.
//
// The interpolation leaves the distribution in two parts. A token named by one
// of the contexts that applied gets its own weight; every other token keeps
// the base weight multiplied by the same scale factor, and so keeps the base
// order. A distribution is therefore the merge of a short list of raised
// tokens with the model's single shared base order. That is exact: no token is
// dropped and no weight is approximated, and a cached distribution costs a few
// hundred bytes instead of one entry per token in the vocabulary.
type Dist struct {
	PLabelStart float64
	PEOS        float64

	raised   []Entry // tokens a matching context raised, by weight descending
	raisedAt map[TokenID]struct{}
	scale    float64 // multiplier for the base weight of every other token
	base     []Entry // the model's shared base order
}

// A Cursor is a position in a distribution's merged order. It is a value, so
// every queue entry carries its own without owning any memory.
type Cursor struct {
	raised int
	base   int
}

// At returns the entry at c and the cursor after it. Weights do not increase
// along the order, so the entry at a cursor is a lower bound on everything the
// cursor still has left, which is what makes a lazy cursor safe in a
// uniform-cost queue.
func (d *Dist) At(c Cursor) (Entry, Cursor, bool) {
	base := c.base
	if d.scale > 0 {
		for base < len(d.base) {
			if _, dup := d.raisedAt[d.base[base].Token]; !dup {
				break
			}
			base++ // already delivered with its raised weight
		}
	} else {
		base = len(d.base)
	}
	var (
		raisedOK = c.raised < len(d.raised)
		baseOK   = base < len(d.base)
		fromBase Entry
	)
	if baseOK {
		fromBase = Entry{d.base[base].Token, d.scale * d.base[base].Prob}
		if fromBase.Prob <= 0 {
			baseOK = false // underflowed, and the rest are no larger
		}
	}
	switch {
	case raisedOK && baseOK:
		if byWeight(d.raised[c.raised], fromBase) < 0 {
			return d.raised[c.raised], Cursor{c.raised + 1, base}, true
		}
		return fromBase, Cursor{c.raised, base + 1}, true
	case raisedOK:
		return d.raised[c.raised], Cursor{c.raised + 1, base}, true
	case baseOK:
		return fromBase, Cursor{c.raised, base + 1}, true
	}
	return Entry{}, c, false
}

// Dist returns the cached distribution for a history.
func (m *Model) Dist(hist []TokenID) *Dist {
	key := HistKey(hist)
	if d, ok := m.distCache[key]; ok {
		return d
	}
	// Walk the suffixes from the shortest to the longest, as FullDist does,
	// but keep only the scale factor and the raised tokens.
	scale := 1.0
	raised := make(map[TokenID]float64)
	for l := 1; l <= len(hist); l++ {
		h := hist[len(hist)-l:]
		k := HistKey(h)
		e := m.trans[k]
		support := m.contexts[k]
		if e == nil || support == 0 || support < m.Training.MinContextSupport {
			continue
		}
		lambda := float64(support) / (float64(support) + m.Training.Tau)
		scale *= 1 - lambda
		for t := range raised {
			raised[t] *= 1 - lambda
		}
		for _, n := range e.next {
			raised[n.Token] += lambda * float64(n.Weight) / float64(e.total)
		}
	}

	d := &Dist{
		scale:    scale,
		base:     m.baseOrder,
		raisedAt: make(map[TokenID]struct{}, len(raised)),
	}
	d.PLabelStart = scale*m.base[tokenizer.IDLabelStart] + raised[tokenizer.IDLabelStart]
	d.PEOS = scale*m.base[tokenizer.IDEOS] + raised[tokenizer.IDEOS]
	for t, extra := range raised {
		if !inLabel(t) {
			continue
		}
		if p := scale*m.base[t] + extra; p > 0 {
			d.raised = append(d.raised, Entry{t, p})
			d.raisedAt[t] = struct{}{}
		}
	}
	slices.SortFunc(d.raised, byWeight)

	if len(m.distCache) >= distCacheLimit {
		clear(m.distCache)
	}
	m.distCache[key] = d
	return d
}

// A ValueDist ranks the concrete values of one numeric slot:
//
//	Q(v) = (1-epsilon) * count(v)/sum(counts) + epsilon/10^width
//
// Every observed value therefore outranks every unobserved one, which lets an
// iterator deliver the observed values in order and only then count through
// the rest, without ever materializing 10^width strings.
type ValueDist struct {
	Width    uint8
	Observed []Value

	total uint64
	eps   float64
	space uint64
	seen  map[string]struct{}
}

// ValueDist returns the value distribution for a numeric slot after hist,
// falling back to a shorter history and finally to the width's global
// distribution. It returns nil when no context has any observed value, in
// which case the pattern token is not generated at all.
func (m *Model) ValueDist(hist []TokenID, w uint8) *ValueDist {
	key := valueKey(hist, w)
	if d, ok := m.valCache[key]; ok {
		return d
	}
	var d *ValueDist
	for l := len(hist); l >= 0; l-- {
		e := m.values[valueKey(hist[len(hist)-l:], w)]
		if e == nil {
			continue
		}
		d = &ValueDist{
			Width:    w,
			Observed: e.set.Values,
			total:    e.total,
			eps:      m.Training.Epsilon,
			space:    pow10(w),
		}
		break
	}
	if d != nil {
		// Highest weight first, then by value ascending.
		obs := slices.Clone(d.Observed)
		slices.SortFunc(obs, func(a, b Value) int {
			if a.Weight != b.Weight {
				if a.Weight > b.Weight {
					return -1
				}
				return 1
			}
			if a.Value < b.Value {
				return -1
			}
			if a.Value > b.Value {
				return 1
			}
			return 0
		})
		d.Observed = obs
	}
	if len(m.valCache) >= distCacheLimit {
		clear(m.valCache)
	}
	m.valCache[key] = d
	return d
}

// Len is how many values have a non-zero weight.
func (d *ValueDist) Len() int {
	if d.eps <= 0 {
		return len(d.Observed)
	}
	return int(d.space)
}

// Q returns the weight of an observed value.
func (d *ValueDist) Q(v Value) float64 {
	q := (1 - d.eps) * float64(v.Weight) / float64(d.total)
	if d.eps > 0 {
		q += d.eps / float64(d.space)
	}
	return q
}

// A ValueIter walks a value distribution in descending weight.
type ValueIter struct {
	d    *ValueDist
	i    int
	next uint64
}

// Iter returns an iterator at the highest weighted value.
func (d *ValueDist) Iter() *ValueIter { return &ValueIter{d: d} }

// Next returns the next value and its weight, or ok false when the
// distribution is exhausted.
func (it *ValueIter) Next() (value string, q float64, ok bool) {
	d := it.d
	if it.i < len(d.Observed) {
		v := d.Observed[it.i]
		it.i++
		return v.Value, d.Q(v), true
	}
	if d.eps <= 0 {
		return "", 0, false
	}
	if d.seen == nil {
		d.seen = make(map[string]struct{}, len(d.Observed))
		for _, v := range d.Observed {
			d.seen[v.Value] = struct{}{}
		}
	}
	for it.next < d.space {
		s := fmt.Sprintf("%0*d", int(d.Width), it.next)
		it.next++
		if _, dup := d.seen[s]; dup {
			continue
		}
		return s, d.eps / float64(d.space), true
	}
	return "", 0, false
}

func pow10(w uint8) uint64 {
	n := uint64(1)
	for i := uint8(0); i < w; i++ {
		n *= 10
	}
	return n
}

// PathCost returns the cost of the canonical encoding of a label: the sum of
// -log of every transition weight and every value weight along the sequence
//
//	<bos> <label-start> tokens... <label-end> <eos>
//
// It is the training representation's own cost, reported as
// canonical_path_cost. It is not the generator's best path, which may reach
// the same string more cheaply by another token sequence.
func (m *Model) PathCost(enc tokenizer.Encoded) (float64, error) {
	seq := make([]TokenID, 0, len(enc.Tokens)+4)
	seq = append(seq, tokenizer.IDBOS, tokenizer.IDLabelStart)
	seq = append(seq, enc.Tokens...)
	seq = append(seq, tokenizer.IDLabelEnd, tokenizer.IDEOS)

	slot := make(map[int]string, len(enc.Slots))
	for i, pos := range enc.Slots {
		slot[pos+2] = enc.Values[i] // shifted by <bos> <label-start>
	}

	k := m.Training.MaxContextTokens
	cost := 0.0
	for i := 1; i < len(seq); i++ {
		hist := seq[max(0, i-k):i]
		p := m.FullDist(hist)[seq[i]]
		if p <= 0 {
			return 0, fmt.Errorf("the canonical encoding has a transition the model gives no weight (token %d)", i)
		}
		cost -= math.Log(p)
		if v, ok := slot[i]; ok {
			d := m.ValueDist(hist, m.Tokens[seq[i]].Width)
			if d == nil {
				return 0, fmt.Errorf("no value distribution for the slot at token %d", i)
			}
			q := 0.0
			for _, obs := range d.Observed {
				if obs.Value == v {
					q = d.Q(obs)
					break
				}
			}
			if q == 0 && d.eps > 0 {
				q = d.eps / float64(d.space)
			}
			if q <= 0 {
				return 0, fmt.Errorf("the value %q has no weight", v)
			}
			cost -= math.Log(q)
		}
	}
	return cost, nil
}
