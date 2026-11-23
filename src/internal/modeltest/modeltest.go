// Package modeltest builds small hand written models for tests, where every
// weight can be worked out by hand.
//
// With Tau and Alpha at zero the interpolation weight of a present context is
// exactly 1, so a transition's weight is exactly its share of the context's
// support. That is what lets a test state an expected probability such as 0.4
// and mean it exactly.
package modeltest

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/activedns/activedns-cli/internal/model"
	"github.com/activedns/activedns-cli/internal/tokenizer"
)

// A Spec describes a model in terms of token names.
//
// A name is a literal such as "www", a numeric pattern such as "{N2}", or one
// of the structural tokens "<bos>", "<eos>", "<ls>" and "<le>". A history is
// a space separated list of names, and the empty string is the empty history.
type Spec struct {
	Context  int
	Tau      float64
	Alpha    float64
	Epsilon  float64
	MinCtx   uint64
	Literals []string
	Widths   []uint8
	// Trans maps a history to its outgoing tokens and their weights.
	Trans map[string]map[string]uint64
	// Support overrides a history's own support, the count of distinct units
	// that is the denominator of the interpolation weight. It defaults to the
	// sum of the outgoing weights, which is only a convenience for hand
	// written models and is the same number when every unit weighs 1.
	Support map[string]uint64
	// Values maps "history|width" to the observed values of a numeric slot.
	Values map[string]map[string]uint64
	// WeightPolicy is what the model records about where its weights came
	// from. It defaults to model.WeightPolicyUniform.
	WeightPolicy string
	// Merges are the ranked merges, needed only by a test that tokenizes
	// text with the model rather than only generating from it.
	Merges []tokenizer.Merge
	// Families are the numeric pattern families, needed for the same reason.
	Families []*tokenizer.Family
	// Caps are the capabilities beyond single_label.
	Caps []string
}

// Build turns a spec into a prepared model.
func Build(t *testing.T, s Spec) *model.Model {
	t.Helper()
	v := tokenizer.NewVocab()
	// The base characters are always present, as in a trained model. With
	// Alpha at zero they carry no weight unless the spec gives them one, so
	// they do not disturb a hand computed distribution.
	for _, l := range tokenizer.BaseLiterals() {
		v.Add(tokenizer.Token{Kind: tokenizer.KindLiteral, Literal: l})
	}
	for _, l := range s.Literals {
		v.Add(tokenizer.Token{Kind: tokenizer.KindLiteral, Literal: l})
	}
	for _, w := range s.Widths {
		v.Add(tokenizer.Token{Kind: tokenizer.KindNumeric, Width: w})
	}
	for _, mg := range s.Merges {
		v.Add(tokenizer.Token{Kind: tokenizer.KindLiteral, Literal: mg.Result()})
	}
	id := func(name string) model.TokenID {
		t.Helper()
		got, ok := v.ID(parseToken(t, name))
		if !ok {
			t.Fatalf("modeltest: %q is not in the vocabulary", name)
		}
		return got
	}
	history := func(h string) []model.TokenID {
		t.Helper()
		if h == "" {
			return nil
		}
		var out []model.TokenID
		for _, name := range strings.Fields(h) {
			out = append(out, id(name))
		}
		return out
	}

	minCtx := s.MinCtx
	if minCtx == 0 {
		minCtx = 1
	}
	caps := append([]string{model.CapSingleLabel}, s.Caps...)
	if len(s.Widths) > 0 && !slices.Contains(caps, model.CapNumericPatterns) {
		caps = append(caps, model.CapNumericPatterns)
	}

	policy := s.WeightPolicy
	if policy == "" {
		policy = model.WeightPolicyUniform
	}
	m := &model.Model{
		FormatVersion: model.FormatVersion,
		Kind:          model.KindHybrid,
		Capabilities:  caps,
		SupportKind:   model.SupportUniqueEntry,
		RankSemantics: model.RankBestPath,
		Profile:       model.ProfileASCIIHostname,
		NumericPolicy: model.NumericPolicySupportedFamilies,
		Training: model.Training{
			CorpusKind:        "label_dictionary",
			TokenizerKind:     model.TokenizerProtectedBPE,
			VocabPolicy:       model.VocabPolicyLearnedMerges,
			MaxContextTokens:  s.Context,
			NumericMaxWidth:   maxWidth(s.Widths),
			MinContextSupport: minCtx,
			Tau:               s.Tau,
			Alpha:             s.Alpha,
			Epsilon:           s.Epsilon,
			WeightPolicy:      policy,
		},
		Tokens:   v.Tokens(),
		Merges:   s.Merges,
		Families: s.Families,
	}

	for _, h := range sortedKeys(s.Trans) {
		next := make([]model.Next, 0, len(s.Trans[h]))
		var total uint64
		for _, name := range sortedKeys(s.Trans[h]) {
			weight := s.Trans[h][name]
			next = append(next, model.Next{Token: id(name), Weight: weight})
			total += weight
		}
		slices.SortFunc(next, func(a, b model.Next) int { return int(a.Token) - int(b.Token) })
		support, ok := s.Support[h]
		if !ok {
			support = total
		}
		m.Transitions = append(m.Transitions, model.Transition{History: history(h), Next: next})
		m.Contexts = append(m.Contexts, model.Context{History: history(h), Support: support})
	}
	for _, key := range sortedKeys(s.Values) {
		h, widthText, ok := strings.Cut(key, "|")
		if !ok {
			t.Fatalf("modeltest: value key %q is not \"history|width\"", key)
		}
		width, err := strconv.Atoi(widthText)
		if err != nil {
			t.Fatalf("modeltest: value key %q: %v", key, err)
		}
		values := make([]model.Value, 0, len(s.Values[key]))
		for _, value := range sortedKeys(s.Values[key]) {
			values = append(values, model.Value{Value: value, Weight: s.Values[key][value]})
		}
		m.PatternValues = append(m.PatternValues, model.ValueSet{
			History: history(h), Width: uint8(width), Values: values,
		})
	}
	slices.SortStableFunc(m.Transitions, func(a, b model.Transition) int { return compare(a.History, b.History) })
	slices.SortStableFunc(m.Contexts, func(a, b model.Context) int { return compare(a.History, b.History) })

	if err := m.Prepare(); err != nil {
		t.Fatalf("modeltest: the hand written model does not validate: %v", err)
	}
	if err := m.SetID(); err != nil {
		t.Fatal(err)
	}
	return m
}

// Worked is the model from the plan's worked example, where the expected order
// is ftp 0.30, api 0.30, www 0.28 and then www0 to www9 at 0.012 each. It
// catches a missing end cost and a candidate printed too early: www has the
// best first transition but is not the best candidate.
func Worked(t *testing.T) *model.Model {
	t.Helper()
	values := map[string]uint64{}
	for i := 0; i < 10; i++ {
		values[strconv.Itoa(i)] = 1
	}
	return Build(t, Spec{
		Context:  1,
		Literals: []string{"www", "ftp", "api"},
		Widths:   []uint8{1},
		// The merges and the family let a test tokenize www4 as [www]{N1},
		// which is what PathCost scores.
		Merges: []tokenizer.Merge{
			{Left: "f", Right: "t"}, {Left: "ft", Right: "p"},
			{Left: "w", Right: "w"}, {Left: "ww", Right: "w"},
			{Left: "a", Right: "p"}, {Left: "ap", Right: "i"},
		},
		Families: []*tokenizer.Family{
			{Parts: []string{"www", ""}, Widths: []uint8{1}, Generalized: []bool{true}, Support: 2},
		},
		Trans: map[string]map[string]uint64{
			"<bos>": {"<ls>": 100},
			"<ls>":  {"www": 40, "ftp": 30, "api": 30},
			"www":   {"<le>": 70, "{N1}": 30},
			"ftp":   {"<le>": 100},
			"api":   {"<le>": 100},
			"{N1}":  {"<le>": 100},
			"<le>":  {"<eos>": 100},
		},
		Values: map[string]map[string]uint64{"www|1": values},
	})
}

func parseToken(t *testing.T, name string) tokenizer.Token {
	t.Helper()
	switch name {
	case "<bos>":
		return tokenizer.Token{Kind: tokenizer.KindBOS}
	case "<eos>":
		return tokenizer.Token{Kind: tokenizer.KindEOS}
	case "<ls>":
		return tokenizer.Token{Kind: tokenizer.KindLabelStart}
	case "<le>":
		return tokenizer.Token{Kind: tokenizer.KindLabelEnd}
	}
	if strings.HasPrefix(name, "{N") && strings.HasSuffix(name, "}") {
		w, err := strconv.Atoi(name[2 : len(name)-1])
		if err != nil {
			t.Fatalf("modeltest: %q: %v", name, err)
		}
		return tokenizer.Token{Kind: tokenizer.KindNumeric, Width: uint8(w)}
	}
	if name == "" {
		t.Fatal("modeltest: empty token name")
	}
	return tokenizer.Token{Kind: tokenizer.KindLiteral, Literal: name}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func maxWidth(widths []uint8) uint8 {
	var max uint8
	for _, w := range widths {
		if w > max {
			max = w
		}
	}
	return max
}

func compare(a, b []model.TokenID) int {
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

// Name returns the inspect form of a token, for test failure messages.
func Name(m *model.Model, id model.TokenID) string {
	return fmt.Sprint(m.Token(id))
}
