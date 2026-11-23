package model_test

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/activedns/activedns-cli/internal/corpus"
	"github.com/activedns/activedns-cli/internal/model"
	"github.com/activedns/activedns-cli/internal/modeltest"
	"github.com/activedns/activedns-cli/internal/tokenizer"
)

// fixture is the small synthetic corpus the training tests use. It is not
// ActiveDNS data.
var fixture = []string{
	"api", "api-prod", "api-test", "backup", "backup-prod", "backup-test",
	"ftp", "ftp-prod", "ftp-test", "mail", "mail1", "mail2", "web-prod-01",
	"web-prod-02", "web-test-01", "web-test-02", "www", "www-01", "www-02", "www-04",
}

func train(t *testing.T, labels []string, opt model.TrainOptions) *model.Model {
	t.Helper()
	if opt.CorpusKind == "" {
		opt.CorpusKind = "label_dictionary"
	}
	if opt.SupportKind == "" {
		opt.SupportKind = model.SupportUniqueEntry
	}
	m, err := model.Train(context.Background(), corpus.Unweighted(labels), opt)
	if err != nil {
		t.Fatalf("Train: %v", err)
	}
	return m
}

func defaults() model.TrainOptions {
	return model.TrainOptions{
		MaxContext: 3, VocabSize: 128,
		MinPairSupport: 2, MinPatternSupport: 2, MinContextSupport: 1,
		NumericMaxWidth: 3, Tau: 10, Alpha: 0.01, Epsilon: 0.05,
	}
}

func tokenID(t *testing.T, m *model.Model, tok tokenizer.Token) model.TokenID {
	t.Helper()
	id, ok := m.Vocab().ID(tok)
	if !ok {
		t.Fatalf("%v is not in the vocabulary", tok)
	}
	return id
}

func literal(t *testing.T, m *model.Model, s string) model.TokenID {
	t.Helper()
	return tokenID(t, m, tokenizer.Token{Kind: tokenizer.KindLiteral, Literal: s})
}

// TestWorkedProbabilities checks the plan's worked example exactly. With tau
// and alpha at zero a transition weight is its share of the context support,
// so these are not approximations.
func TestWorkedProbabilities(t *testing.T) {
	m := modeltest.Worked(t)
	ls := tokenID(t, m, tokenizer.Token{Kind: tokenizer.KindLabelStart})
	le := tokenID(t, m, tokenizer.Token{Kind: tokenizer.KindLabelEnd})
	n1 := tokenID(t, m, tokenizer.Token{Kind: tokenizer.KindNumeric, Width: 1})
	www, ftp, api := literal(t, m, "www"), literal(t, m, "ftp"), literal(t, m, "api")

	p := m.FullDist([]model.TokenID{ls})
	for _, tt := range []struct {
		id   model.TokenID
		want float64
	}{{www, 0.40}, {ftp, 0.30}, {api, 0.30}} {
		if p[tt.id] != tt.want {
			t.Errorf("P(%v | <ls>) = %v, want %v", m.Token(tt.id), p[tt.id], tt.want)
		}
	}
	p = m.FullDist([]model.TokenID{www})
	if p[le] != 0.70 || p[n1] != 0.30 {
		t.Errorf("after www: P(<le>) = %v, P({N1}) = %v, want 0.7 and 0.3", p[le], p[n1])
	}
	// <bos> is start context only and is never predicted.
	for _, hist := range [][]model.TokenID{nil, {ls}, {www}} {
		if p := m.FullDist(hist)[tokenizer.IDBOS]; p != 0 {
			t.Errorf("P(<bos> | %v) = %v, want 0", hist, p)
		}
	}
}

// TestFullDistSumsToOne checks every context of a trained model, before any
// grammar or length filtering is applied.
func TestFullDistSumsToOne(t *testing.T) {
	m := train(t, fixture, defaults())
	for _, c := range m.Contexts {
		sum := 0.0
		for _, p := range m.FullDist(c.History) {
			if p < 0 || math.IsNaN(p) || math.IsInf(p, 0) {
				t.Fatalf("context %v has the weight %v", c.History, p)
			}
			sum += p
		}
		if math.Abs(sum-1) > 1e-9 {
			t.Errorf("the weights of context %v sum to %v, want 1", c.History, sum)
		}
	}
	// The empty history is a context like any other and must also sum to 1,
	// since it is where every backoff ends.
	sum := 0.0
	for _, p := range m.FullDist(nil) {
		sum += p
	}
	if math.Abs(sum-1) > 1e-9 {
		t.Errorf("the base distribution sums to %v, want 1", sum)
	}
}

// TestBackoffCombinesIntoOneWeight checks the interpolation by hand. Each
// token must come out with one combined weight, not one weight per backoff
// level: a generator that saw several would treat them as different names.
func TestBackoffCombinesIntoOneWeight(t *testing.T) {
	spec := modeltest.Spec{
		Context:  2,
		Tau:      10,
		Literals: []string{"a", "b"},
		Trans: map[string]map[string]uint64{
			"":  {"a": 60, "b": 40},
			"a": {"b": 10},
		},
	}
	m := modeltest.Build(t, spec)
	a, b := literal(t, m, "a"), literal(t, m, "b")

	// lambda([a]) = 10/(10+10) = 0.5, so
	//   P(b|[a]) = 0.5*1.0 + 0.5*0.4 = 0.7
	//   P(a|[a]) = 0.5*0.0 + 0.5*0.6 = 0.3
	p := m.FullDist([]model.TokenID{a})
	if math.Abs(p[b]-0.7) > 1e-12 || math.Abs(p[a]-0.3) > 1e-12 {
		t.Errorf("P(b|[a]) = %v and P(a|[a]) = %v, want 0.7 and 0.3", p[b], p[a])
	}

	// A context the model does not have leaves the shorter estimate alone,
	// and a longer one still applies: [b a] is missing, [a] is not.
	pm := m.FullDist([]model.TokenID{b, a})
	if pm[b] != p[b] || pm[a] != p[a] {
		t.Errorf("a missing context changed the estimate: %v and %v", pm[b], pm[a])
	}

	// Below the minimum support the context does not apply at all, and the
	// base distribution comes through unchanged.
	spec.MinCtx = 11
	below := modeltest.Build(t, spec)
	p = below.FullDist([]model.TokenID{literal(t, below, "a")})
	if math.Abs(p[literal(t, below, "b")]-0.4) > 1e-12 {
		t.Errorf("P(b|[a]) = %v with the context below the threshold, want the base 0.4", p[literal(t, below, "b")])
	}
}

// TestContextCountsTokens checks that the context length is a number of
// tokens, not of characters: a learned word takes one slot of the history
// however long it is.
func TestContextCountsTokens(t *testing.T) {
	m := train(t, fixture, defaults())
	longest := ""
	for _, tok := range m.Tokens {
		if tok.Kind == tokenizer.KindLiteral && len(tok.Literal) > len(longest) {
			longest = tok.Literal
		}
	}
	if len(longest) < 3 {
		t.Fatalf("the corpus learned no multi-character token; longest is %q", longest)
	}
	for _, c := range m.Contexts {
		if len(c.History) > m.Training.MaxContextTokens {
			t.Fatalf("context %v is longer than %d tokens", c.History, m.Training.MaxContextTokens)
		}
	}
}

// TestDistMatchesFullDist checks the generator's lazy distribution against the
// straightforward one. The lazy form merges a short list of raised tokens with
// the shared base order; it must deliver exactly the same tokens with the same
// weights, in descending order.
func TestDistMatchesFullDist(t *testing.T) {
	m := train(t, fixture, defaults())
	for _, c := range m.Contexts {
		full := m.FullDist(c.History)
		var want []model.Entry
		for id, p := range full {
			switch model.TokenID(id) {
			case tokenizer.IDBOS, tokenizer.IDLabelStart, tokenizer.IDEOS:
				continue
			}
			if p > 0 {
				want = append(want, model.Entry{Token: model.TokenID(id), Prob: p})
			}
		}
		slices.SortFunc(want, func(a, b model.Entry) int {
			if a.Prob != b.Prob {
				if a.Prob > b.Prob {
					return -1
				}
				return 1
			}
			return int(a.Token) - int(b.Token)
		})

		d := m.Dist(c.History)
		var got []model.Entry
		for cur := (model.Cursor{}); ; {
			e, next, ok := d.At(cur)
			if !ok {
				break
			}
			got = append(got, e)
			cur = next
		}
		if len(got) != len(want) {
			t.Fatalf("context %v: the cursor gave %d tokens, want %d", c.History, len(got), len(want))
		}
		for i := range got {
			if got[i].Token != want[i].Token || math.Abs(got[i].Prob-want[i].Prob) > 1e-15 {
				t.Fatalf("context %v position %d: got %v %v, want %v %v",
					c.History, i, m.Token(got[i].Token), got[i].Prob, m.Token(want[i].Token), want[i].Prob)
			}
		}
		if math.Abs(d.PEOS-full[tokenizer.IDEOS]) > 1e-15 || math.Abs(d.PLabelStart-full[tokenizer.IDLabelStart]) > 1e-15 {
			t.Errorf("context %v: structural weights %v and %v, want %v and %v",
				c.History, d.PEOS, d.PLabelStart, full[tokenizer.IDEOS], full[tokenizer.IDLabelStart])
		}
	}
}

func TestValueDistEpsilon(t *testing.T) {
	// Two observed values of a two digit slot, with different support.
	spec := modeltest.Spec{
		Context:  1,
		Epsilon:  0.05,
		Literals: []string{"www"},
		Widths:   []uint8{2},
		Trans: map[string]map[string]uint64{
			"<bos>": {"<ls>": 1},
			"<ls>":  {"www": 1},
			"www":   {"{N2}": 1},
			"{N2}":  {"<le>": 1},
			"<le>":  {"<eos>": 1},
		},
		Values: map[string]map[string]uint64{"www|2": {"01": 3, "02": 1}},
	}
	m := modeltest.Build(t, spec)
	www := literal(t, m, "www")

	d := m.ValueDist([]model.TokenID{www}, 2)
	if d == nil {
		t.Fatal("no value distribution for the slot")
	}
	// {N2} covers 00 to 99: a hundred values, with the leading zeros kept.
	if d.Len() != 100 {
		t.Errorf("Len = %d, want 100", d.Len())
	}

	var values []string
	sum := 0.0
	for it := d.Iter(); ; {
		v, q, ok := it.Next()
		if !ok {
			break
		}
		if q <= 0 || math.IsNaN(q) {
			t.Fatalf("value %q has the weight %v", v, q)
		}
		values = append(values, v)
		sum += q
	}
	if len(values) != 100 {
		t.Fatalf("the iterator gave %d values, want 100", len(values))
	}
	if math.Abs(sum-1) > 1e-12 {
		t.Errorf("the value weights sum to %v, want 1", sum)
	}
	// Higher support ranks higher, and every observed value outranks every
	// unobserved one.
	if values[0] != "01" || values[1] != "02" {
		t.Errorf("the first values are %q and %q, want 01 then 02", values[0], values[1])
	}
	if !slices.Contains(values, "00") || !slices.Contains(values, "99") {
		t.Error("00 or 99 is missing from the value space")
	}
	// The unobserved values come in ascending order, starting at 00.
	if values[2] != "00" {
		t.Errorf("the first unobserved value is %q, want 00", values[2])
	}

	// The support histogram is normalized by the sum of the value weights,
	// not by the family support: one source unit can hold several values.
	it := d.Iter()
	_, q01, _ := it.Next()
	_, q02, _ := it.Next()
	wantQ01 := 0.95*3.0/4.0 + 0.05/100
	if math.Abs(q01-wantQ01) > 1e-12 {
		t.Errorf("Q(01) = %v, want %v", q01, wantQ01)
	}
	if q01 <= q02 {
		t.Errorf("Q(01) = %v is not above Q(02) = %v", q01, q02)
	}
}

func TestValueDistWithoutEpsilon(t *testing.T) {
	m := modeltest.Build(t, modeltest.Spec{
		Context:  1,
		Literals: []string{"www"},
		Widths:   []uint8{2},
		Trans:    map[string]map[string]uint64{"www": {"{N2}": 1}},
		Values:   map[string]map[string]uint64{"www|2": {"01": 3, "02": 1}},
	})
	d := m.ValueDist([]model.TokenID{literal(t, m, "www")}, 2)
	var values []string
	for it := d.Iter(); ; {
		v, _, ok := it.Next()
		if !ok {
			break
		}
		values = append(values, v)
	}
	if len(values) != 2 || values[0] != "01" || values[1] != "02" {
		t.Errorf("with epsilon 0 the values are %v, want just the observed 01 and 02", values)
	}
}

// TestValueDistBacksOff checks that a slot falls back to a shorter history and
// finally to the width's global distribution, and that an unknown width has no
// distribution at all rather than a silent uniform one.
func TestValueDistBacksOff(t *testing.T) {
	m := modeltest.Build(t, modeltest.Spec{
		Context:  2,
		Literals: []string{"www", "dns", "-"},
		Widths:   []uint8{2},
		Trans:    map[string]map[string]uint64{"www": {"{N2}": 1}},
		Values: map[string]map[string]uint64{
			"www|2": {"01": 1},
			"|2":    {"07": 1},
		},
	})
	www, dns := literal(t, m, "www"), literal(t, m, "dns")

	if d := m.ValueDist([]model.TokenID{www}, 2); d == nil || d.Observed[0].Value != "01" {
		t.Errorf("the context www did not use its own values: %v", d)
	}
	// dns has no values of its own, so the width's global distribution applies.
	if d := m.ValueDist([]model.TokenID{dns}, 2); d == nil || d.Observed[0].Value != "07" {
		t.Errorf("the context dns did not fall back to the width: %v", d)
	}
	if d := m.ValueDist([]model.TokenID{www}, 3); d != nil {
		t.Error("a width with no observed value got a distribution anyway")
	}
}

// TestPathCostIncludesTheEnd checks that the end of a label and the end of the
// sequence are part of a path's cost. Leaving them out is what would rank an
// unfinished prefix as if it were a finished name.
func TestPathCostIncludesTheEnd(t *testing.T) {
	m := modeltest.Worked(t)
	enc, err := m.Tokenizer().EncodeLabel("ftp")
	if err != nil {
		t.Fatal(err)
	}
	cost, err := m.PathCost(enc)
	if err != nil {
		t.Fatal(err)
	}
	// 1.0 to start the label, 0.3 for ftp, 1.0 to end it, 1.0 for <eos>.
	if want := -math.Log(0.3); math.Abs(cost-want) > 1e-12 {
		t.Errorf("canonical path cost = %v, want %v", cost, want)
	}

	// A slot's value cost is part of it too.
	enc, err = m.Tokenizer().EncodeLabel("www4")
	if err != nil {
		t.Fatal(err)
	}
	if len(enc.Slots) != 1 {
		t.Fatalf("www4 encoded with %d slots, want 1: %s", len(enc.Slots), enc.String(m.Vocab()))
	}
	cost, err = m.PathCost(enc)
	if err != nil {
		t.Fatal(err)
	}
	if want := -math.Log(0.4) - math.Log(0.3) - math.Log(0.1); math.Abs(cost-want) > 1e-12 {
		t.Errorf("canonical path cost of www4 = %v, want %v", cost, want)
	}
}

// TestSupportIsPerEntry checks that a feature repeated inside one entry counts
// once. Repeating a word in the input is not a second observation either.
func TestSupportIsPerEntry(t *testing.T) {
	once := train(t, []string{"aa"}, model.TrainOptions{MaxContext: 1, MinContextSupport: 1})
	a := literal(t, once, "a")
	var got uint64
	for _, tr := range once.Transitions {
		if len(tr.History) == 1 && tr.History[0] == a {
			for _, n := range tr.Next {
				if n.Token == a {
					got = n.Weight
				}
			}
		}
	}
	if got != 1 {
		t.Errorf("the transition a to a has support %d from one entry, want 1", got)
	}
}

func TestTrainRejectsBadOptions(t *testing.T) {
	if _, err := model.Train(context.Background(), nil, defaults()); err == nil {
		t.Error("Train accepted an empty corpus")
	}
	for _, opt := range []model.TrainOptions{
		{MaxContext: -1},
		{MaxContext: model.MaxContextTokens + 1},
		{NumericMaxWidth: tokenizer.MaxNumericWidth + 1},
	} {
		if _, err := model.Train(context.Background(), corpus.Unweighted(fixture), opt); err == nil {
			t.Errorf("Train accepted %+v", opt)
		}
	}
}

// TestTrainIsOrderIndependent checks that the same labels in another order
// give the same model identity.
func TestTrainIsOrderIndependent(t *testing.T) {
	a := train(t, fixture, defaults())
	reversed := slices.Clone(fixture)
	slices.Reverse(reversed)
	b := train(t, reversed, defaults())
	if a.ID != b.ID {
		t.Errorf("model id %s and %s differ by input order", a.ID, b.ID)
	}
	if a.CorpusFingerprint != b.CorpusFingerprint {
		t.Error("the corpus fingerprints differ by input order")
	}
}

// TestConfigChangesIdentity checks that a change in a policy or a threshold
// gives a new model identity, since it changes tokenization or scoring.
func TestConfigChangesIdentity(t *testing.T) {
	base := train(t, fixture, defaults())
	for name, mutate := range map[string]func(*model.TrainOptions){
		"context":       func(o *model.TrainOptions) { o.MaxContext = 2 },
		"vocab size":    func(o *model.TrainOptions) { o.VocabSize = 8 },
		"numeric width": func(o *model.TrainOptions) { o.NumericMaxWidth = 2 },
		"epsilon":       func(o *model.TrainOptions) { o.Epsilon = 0 },
		"tau":           func(o *model.TrainOptions) { o.Tau = 1 },
		"alpha":         func(o *model.TrainOptions) { o.Alpha = 0.5 },
		"pair support":  func(o *model.TrainOptions) { o.MinPairSupport = 3 },
		"context floor": func(o *model.TrainOptions) { o.MinContextSupport = 2 },
		"pattern floor": func(o *model.TrainOptions) { o.MinPatternSupport = 3 },
	} {
		opt := defaults()
		mutate(&opt)
		if other := train(t, fixture, opt); other.ID == base.ID {
			t.Errorf("changing the %s left the model identity unchanged", name)
		}
	}
}

// TestNumericCapability checks that a model only claims to generate patterns
// when the corpus actually supported a family.
func TestNumericCapability(t *testing.T) {
	with := train(t, fixture, defaults())
	if !with.Has(model.CapNumericPatterns) {
		t.Error("a corpus with www-01 and www-02 produced no numeric_patterns capability")
	}
	opt := defaults()
	opt.NumericMaxWidth = 0
	without := train(t, fixture, opt)
	if without.Has(model.CapNumericPatterns) {
		t.Error("a model without patterns claims the numeric_patterns capability")
	}
	// A dictionary of single labels never claims to have learned a hierarchy.
	if with.Has(model.CapMultiLabel) {
		t.Error("a label dictionary claims the multi_label capability")
	}
}

func TestStatisticsDescribeTheCorpus(t *testing.T) {
	m := train(t, fixture, defaults())
	st := m.Statistics
	if st.Entries != len(fixture) {
		t.Errorf("Entries = %d, want %d", st.Entries, len(fixture))
	}
	if st.LearnedMerges == 0 || st.Families == 0 || st.Contexts == 0 || st.Transitions == 0 {
		t.Errorf("statistics look empty: %+v", st)
	}
	if m.SupportKind != model.SupportUniqueEntry {
		t.Errorf("SupportKind = %q, want %q: a wordlist entry is not a domain", m.SupportKind, model.SupportUniqueEntry)
	}
	if m.Training.CorpusKind != "label_dictionary" {
		t.Errorf("CorpusKind = %q, want label_dictionary", m.Training.CorpusKind)
	}
}

// TestLearnedWordsAreNotHardcoded checks that the words come from the data.
// The same model trained on a different corpus must not contain them.
func TestLearnedWordsAreNotHardcoded(t *testing.T) {
	other := train(t, []string{"alpha", "alpine", "almond", "alder", "algae"}, defaults())
	for _, word := range []string{"ftp", "prod", "www", "api"} {
		if _, ok := other.Vocab().LiteralID(word); ok {
			t.Errorf("%q is in a vocabulary trained on a corpus without it", word)
		}
	}
	// And the words it did learn come from its own corpus.
	if _, ok := other.Vocab().LiteralID("al"); !ok {
		t.Error("the corpus did not learn the prefix its five entries share")
	}
}

func TestNumericValuesKeepLeadingZeros(t *testing.T) {
	m := train(t, fixture, defaults())
	var found bool
	for _, set := range m.PatternValues {
		for _, v := range set.Values {
			if v.Value == "01" {
				found = true
			}
			if n, err := strconv.Atoi(v.Value); err == nil && strconv.Itoa(n) != v.Value && len(v.Value) != int(set.Width) {
				t.Errorf("the value %q lost its width %d", v.Value, set.Width)
			}
		}
	}
	if !found {
		t.Error("the value 01 is missing: a leading zero was dropped")
	}
}

func trainWeighted(t *testing.T, entries []corpus.Entry, opt model.TrainOptions) *model.Model {
	t.Helper()
	if opt.CorpusKind == "" {
		opt.CorpusKind = "label_dictionary"
	}
	if opt.SupportKind == "" {
		opt.SupportKind = model.SupportUniqueEntry
	}
	m, err := model.Train(context.Background(), entries, opt)
	if err != nil {
		t.Fatalf("Train: %v", err)
	}
	return m
}

// TestWeightsScaleTransitions is the arithmetic of the counted format, in the
// smallest corpus that shows it. With tau at zero a present context has
// interpolation weight exactly 1, so P(t|h) is the weight ratio and nothing
// else, and the expected numbers are exact rather than approximate.
func TestWeightsScaleTransitions(t *testing.T) {
	opt := model.TrainOptions{MaxContext: 1, MinContextSupport: 1, Tau: 0, Alpha: 0}
	m := trainWeighted(t, []corpus.Entry{{Label: "ab", Weight: 3}, {Label: "ac", Weight: 1}}, opt)

	a, b, c := literal(t, m, "a"), literal(t, m, "b"), literal(t, m, "c")
	p := m.FullDist([]model.TokenID{a})
	if got, want := p[b], 0.75; math.Abs(got-want) > 1e-12 {
		t.Errorf("P(b|a) = %v, want %v: ab was counted three times to ac's once", got, want)
	}
	if got, want := p[c], 0.25; math.Abs(got-want) > 1e-12 {
		t.Errorf("P(c|a) = %v, want %v", got, want)
	}

	// The same words without counts split the mass evenly. The weights are
	// the only difference between the two models.
	even := trainWeighted(t, corpus.Unweighted([]string{"ab", "ac"}), opt)
	q := even.FullDist([]model.TokenID{literal(t, even, "a")})
	if got, want := q[literal(t, even, "b")], 0.5; math.Abs(got-want) > 1e-12 {
		t.Errorf("unweighted P(b|a) = %v, want %v", got, want)
	}
}

// TestContextSupportCountsUnitsNotWeights is the line between the two
// quantities. A context's own support decides how far the model trusts it, and
// one label is one piece of evidence however many times it was counted.
func TestContextSupportCountsUnitsNotWeights(t *testing.T) {
	opt := model.TrainOptions{MaxContext: 1, MinContextSupport: 1, Tau: 0, Alpha: 0}
	m := trainWeighted(t, []corpus.Entry{{Label: "ab", Weight: 1000}, {Label: "ac", Weight: 1}}, opt)

	a := literal(t, m, "a")
	var support uint64
	for _, c := range m.Contexts {
		if len(c.History) == 1 && c.History[0] == a {
			support = c.Support
		}
	}
	if support != 2 {
		t.Errorf("the context a has support %d, want 2: two labels contain it, and a count of 1000 is not more evidence", support)
	}

	// The transition weights do carry the counts, which is the other half of
	// the same claim.
	var weight uint64
	for _, tr := range m.Transitions {
		if len(tr.History) == 1 && tr.History[0] == a {
			for _, n := range tr.Next {
				if n.Token == literal(t, m, "b") {
					weight = n.Weight
				}
			}
		}
	}
	if weight != 1000 {
		t.Errorf("the transition a to b weighs %d, want 1000", weight)
	}
}

// TestWeightsDoNotMoveStructure checks that counts change probabilities and
// nothing else. If a single frequent label could buy a sub-word or license a
// numeric family, the structural thresholds would stop meaning what they say.
func TestWeightsDoNotMoveStructure(t *testing.T) {
	opt := defaults()
	plain := train(t, fixture, opt)

	skewed := corpus.Unweighted(fixture)
	for i := range skewed {
		if skewed[i].Label == "www" {
			skewed[i].Weight = 100000
		}
	}
	weighted := trainWeighted(t, skewed, opt)

	if len(plain.Merges) != len(weighted.Merges) {
		t.Fatalf("the weighted model learned %d merges, the plain one %d", len(weighted.Merges), len(plain.Merges))
	}
	for i := range plain.Merges {
		if plain.Merges[i] != weighted.Merges[i] {
			t.Errorf("merge %d differs: %v against %v", i, weighted.Merges[i], plain.Merges[i])
		}
	}
	if len(plain.Families) != len(weighted.Families) {
		t.Errorf("the weighted model found %d families, the plain one %d", len(weighted.Families), len(plain.Families))
	}
	for i := range plain.Families {
		if plain.Families[i].String() != weighted.Families[i].String() {
			t.Errorf("family %d differs: %s against %s", i, weighted.Families[i], plain.Families[i])
		}
	}
	if len(plain.Contexts) != len(weighted.Contexts) {
		t.Errorf("the weighted model has %d contexts, the plain one %d", len(weighted.Contexts), len(plain.Contexts))
	}
	for i := range plain.Contexts {
		if plain.Contexts[i].Support != weighted.Contexts[i].Support {
			t.Errorf("context %d has support %d against %d",
				i, weighted.Contexts[i].Support, plain.Contexts[i].Support)
		}
	}
	// And the thing that must differ: the identity, because the corpus is
	// not the same corpus.
	if plain.CorpusFingerprint == weighted.CorpusFingerprint {
		t.Error("the same words with different counts share a corpus fingerprint")
	}
	if plain.ID == weighted.ID {
		t.Error("the same words with different counts share a model id")
	}
}

func TestWeightPolicyIsRecorded(t *testing.T) {
	plain := train(t, fixture, defaults())
	if got := plain.Training.WeightPolicy; got != model.WeightPolicyUniform {
		t.Errorf("a wordlist gave the policy %q, want %q", got, model.WeightPolicyUniform)
	}
	if got := plain.Statistics.TotalWeight; got != uint64(len(fixture)) {
		t.Errorf("total weight %d, want %d: one per label", got, len(fixture))
	}

	entries := corpus.Unweighted(fixture)
	entries[0].Weight = 7
	counted := trainWeighted(t, entries, defaults())
	if got := counted.Training.WeightPolicy; got != model.WeightPolicyCounts {
		t.Errorf("a counted corpus gave the policy %q, want %q", got, model.WeightPolicyCounts)
	}
	if got, want := counted.Statistics.TotalWeight, uint64(len(fixture)+6); got != want {
		t.Errorf("total weight %d, want %d", got, want)
	}
	// The policy is part of the configuration, so it moves the identity on
	// its own: a model cannot be unweighted and weighted at the same id.
	if plain.ConfigFingerprint == counted.ConfigFingerprint {
		t.Error("the weight policy is not in the configuration fingerprint")
	}
}

func TestTrainChecksWeights(t *testing.T) {
	cases := []struct {
		name    string
		entries []corpus.Entry
		want    string
	}{
		{name: "no entries", entries: nil, want: "no valid training data"},
		{name: "zero weight", entries: []corpus.Entry{{Label: "www", Weight: 0}}, want: "weight of zero"},
		{name: "no label", entries: []corpus.Entry{{Label: "", Weight: 1}}, want: "no label"},
		{
			name:    "weight above the limit",
			entries: []corpus.Entry{{Label: "www", Weight: corpus.MaxWeight + 1}},
			want:    "above the limit",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := model.Train(context.Background(), c.entries, defaults())
			if err == nil {
				t.Fatalf("Train accepted %v", c.entries)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q does not mention %q", err, c.want)
			}
		})
	}
}

// TestTrainSumsRepeatedEntries checks the one place a caller can hand Train
// the same label twice: the weights add, and the result is the same model as
// if the caller had added them.
func TestTrainSumsRepeatedEntries(t *testing.T) {
	opt := defaults()
	twice := trainWeighted(t, []corpus.Entry{
		{Label: "www", Weight: 2}, {Label: "api", Weight: 1}, {Label: "www", Weight: 3},
	}, opt)
	once := trainWeighted(t, []corpus.Entry{
		{Label: "api", Weight: 1}, {Label: "www", Weight: 5},
	}, opt)
	if twice.ID != once.ID {
		t.Error("www counted 2 and 3 is not the same model as www counted 5")
	}
	if twice.Statistics.Entries != 2 {
		t.Errorf("Entries = %d, want 2", twice.Statistics.Entries)
	}
}

// TestWeightedTrainIsOrderIndependent repeats the order independence check for
// the counted format, where a reordering could also reorder a sum.
func TestWeightedTrainIsOrderIndependent(t *testing.T) {
	entries := corpus.Unweighted(fixture)
	for i := range entries {
		entries[i].Weight = uint64(7*i + 1)
	}
	forward := trainWeighted(t, entries, defaults())
	reversed := slices.Clone(entries)
	slices.Reverse(reversed)
	backward := trainWeighted(t, reversed, defaults())
	if forward.ID != backward.ID {
		t.Error("the same counted corpus in another order gave another model id")
	}
}
