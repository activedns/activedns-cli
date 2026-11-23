package generate_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/activedns/activedns-cli/internal/corpus"
	"github.com/activedns/activedns-cli/internal/generate"
	"github.com/activedns/activedns-cli/internal/model"
	"github.com/activedns/activedns-cli/internal/modeltest"
	"github.com/activedns/activedns-cli/internal/tokenizer"
)

func run(t *testing.T, m *model.Model, opt generate.Options) ([]generate.Candidate, generate.Stats) {
	t.Helper()
	var out []generate.Candidate
	st, err := generate.Run(context.Background(), m, opt, func(c generate.Candidate) error {
		out = append(out, c)
		return nil
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return out, st
}

func names(cs []generate.Candidate) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Hostname
	}
	return out
}

// TestWorkedExample checks the plan's worked example. www has the best first
// transition but is not the best candidate, which is exactly what catches a
// forgotten end cost or a candidate printed when it is discovered instead of
// when it leaves the queue.
func TestWorkedExample(t *testing.T) {
	m := modeltest.Worked(t)
	got, st := run(t, m, generate.Options{Words: true, Limit: 100})

	if st.Emitted != 13 || !st.Exhausted {
		t.Fatalf("emitted %d candidates, exhausted %v, want 13 and true: %v", st.Emitted, st.Exhausted, names(got))
	}
	// The cost groups, in order. Equal costs are one group: the contract is
	// the ranking, not an order within a tie.
	wantGroups := [][]string{
		{"api", "ftp"},
		{"www"},
		{"www0", "www1", "www2", "www3", "www4", "www5", "www6", "www7", "www8", "www9"},
	}
	wantWeights := []float64{0.30, 0.28, 0.012}
	at := 0
	for i, want := range wantGroups {
		group := got[at : at+len(want)]
		at += len(want)
		have := names(group)
		slices.Sort(have)
		if strings.Join(have, ",") != strings.Join(want, ",") {
			t.Errorf("cost group %d is %v, want %v", i, have, want)
		}
		for _, c := range group {
			if cost := -math.Log(wantWeights[i]); math.Abs(c.Cost-cost) > 1e-12 {
				t.Errorf("%s has cost %v, want %v (weight %g)", c.Hostname, c.Cost, cost, wantWeights[i])
			}
		}
	}
	// Costs never decrease along the output.
	for i := 1; i < len(got); i++ {
		if got[i].Cost < got[i-1].Cost {
			t.Fatalf("candidate %d (%s, %v) is cheaper than the one before it (%s, %v)",
				i, got[i].Hostname, got[i].Cost, got[i-1].Hostname, got[i-1].Cost)
		}
	}
}

// checkAgainstOracle compares the generator with the exhaustive enumeration at
// several values of K.
func checkAgainstOracle(t *testing.T, m *model.Model, opt generate.Options, ks []int) {
	t.Helper()
	want := oracleRanking(t, m, opt)
	byName := enumerate(t, m, opt)
	if len(want) == 0 {
		t.Fatal("the oracle found no candidate at all; the fixture proves nothing")
	}
	for _, k := range ks {
		o := opt
		o.Limit = k
		got, _ := run(t, m, o)

		if n := min(k, len(want)); len(got) != n {
			t.Fatalf("K=%d: got %d candidates, want %d", k, len(got), n)
		}
		seen := map[string]bool{}
		for i, c := range got {
			if math.Abs(c.Cost-want[i].cost) > 1e-12 {
				t.Fatalf("K=%d position %d: %s costs %v, but the oracle's %s costs %v",
					k, i, c.Hostname, c.Cost, want[i].name, want[i].cost)
			}
			if i > 0 && c.Cost < got[i-1].Cost {
				t.Fatalf("K=%d position %d: costs are not ascending", k, i)
			}
			if seen[c.Hostname] {
				t.Fatalf("K=%d: %s was printed twice", k, c.Hostname)
			}
			seen[c.Hostname] = true
			oracleCost, ok := byName[c.Hostname]
			if !ok {
				t.Fatalf("K=%d: %s is not a name the oracle can reach", k, c.Hostname)
			}
			if math.Abs(oracleCost-c.Cost) > 1e-12 {
				t.Fatalf("K=%d: %s costs %v, the oracle's cheapest path costs %v", k, c.Hostname, c.Cost, oracleCost)
			}
		}
		if k >= len(want) {
			// With the whole space enumerated the sets must match exactly.
			wantNames := make([]string, len(want))
			for i, r := range want {
				wantNames[i] = r.name
			}
			haveNames := names(got)
			slices.Sort(wantNames)
			slices.Sort(haveNames)
			if strings.Join(wantNames, ",") != strings.Join(haveNames, ",") {
				t.Errorf("K=%d: the full output differs from the oracle:\n got %v\nwant %v", k, haveNames, wantNames)
			}
		}
	}
}

// altPaths is a model where ftp can be spelled either as the learned word or
// as three characters, with different costs.
func altPaths(t *testing.T) *model.Model {
	t.Helper()
	return modeltest.Build(t, modeltest.Spec{
		Context:  1,
		Literals: []string{"ftp"},
		Trans: map[string]map[string]uint64{
			"<bos>": {"<ls>": 100},
			"<ls>":  {"ftp": 60, "f": 40},
			"ftp":   {"<le>": 100},
			"f":     {"t": 100},
			"t":     {"p": 100},
			"p":     {"<le>": 100},
			"<le>":  {"<eos>": 100},
		},
	})
}

func TestOracleAgreement(t *testing.T) {
	trained := trainFixture(t)
	tests := []struct {
		name string
		m    *model.Model
		opt  generate.Options
		ks   []int
	}{
		{
			name: "numeric patterns, expanded lazily",
			m:    modeltest.Worked(t),
			opt:  generate.Options{Words: true},
			ks:   []int{1, 2, 3, 4, 12, 13, 50},
		},
		{
			name: "under a domain",
			m:    modeltest.Worked(t),
			opt:  generate.Options{Anchors: []string{"example.com"}},
			ks:   []int{1, 3, 13, 50},
		},
		{
			name: "several anchors share one queue",
			m:    modeltest.Worked(t),
			opt: generate.Options{Anchors: []string{
				"example.com", "dev.example.com", "prod.eu.example.com", "customer-12341.example.com",
			}},
			ks: []int{1, 5, 26, 52, 200},
		},
		{
			name: "alternative token paths to the same string",
			m:    altPaths(t),
			opt:  generate.Options{Words: true},
			ks:   []int{1, 2},
		},
		{
			name: "candidates excluded",
			m:    modeltest.Worked(t),
			opt: generate.Options{Words: true, Exclude: map[string]struct{}{
				"ftp": {}, "www3": {},
			}},
			ks: []int{1, 2, 11, 50},
		},
		{
			name: "length pruning",
			m:    modeltest.Worked(t),
			opt:  generate.Options{Words: true, MaxLabelBytes: 3},
			ks:   []int{1, 3, 50},
		},
		{
			name: "a trained model, one token per label",
			m:    trained,
			opt:  generate.Options{Words: true, MaxSteps: 4},
			ks:   []int{1, 10, 100, 1000},
		},
		{
			name: "a trained model, two tokens per label",
			m:    trained,
			opt:  generate.Options{Anchors: []string{"example.com"}, MaxSteps: 5, MaxLabelBytes: 8},
			ks:   []int{1, 25, 500},
		},
		{
			// Three tokens per label is where the enumeration starts to cost
			// real time, so it is kept to short labels.
			name: "a trained model, three tokens per label",
			m:    trained,
			opt:  generate.Options{Words: true, MaxSteps: 6, MaxLabelBytes: 5},
			ks:   []int{1, 100, 5000},
		},
		{
			name: "a trained model under several anchors",
			m:    trained,
			opt: generate.Options{
				Anchors:  []string{"example.com", "dev.example.com"},
				MaxSteps: 5, MaxLabelBytes: 6,
			},
			ks: []int{1, 50, 2000},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkAgainstOracle(t, tt.m, tt.opt, tt.ks)
		})
	}
}

// TestBestPathIsReportedOnce checks the best-path semantics: a name reachable
// by several token paths is printed once, with the cost of the cheapest path,
// and the extra paths are counted rather than printed.
func TestBestPathIsReportedOnce(t *testing.T) {
	m := altPaths(t)
	got, st := run(t, m, generate.Options{Words: true, Limit: 10})
	if len(got) != 1 || got[0].Hostname != "ftp" {
		t.Fatalf("got %v, want just ftp", names(got))
	}
	// The learned word costs -log(0.6); the three characters cost -log(0.4).
	if want := -math.Log(0.6); math.Abs(got[0].Cost-want) > 1e-12 {
		t.Errorf("cost %v, want the cheaper path's %v", got[0].Cost, want)
	}
	if st.DuplicateStrings != 1 {
		t.Errorf("DuplicateStrings = %d, want 1", st.DuplicateStrings)
	}
	// The weights are not summed: that would be a different ranking measure.
	if summed := -math.Log(0.6 + 0.4); math.Abs(got[0].Cost-summed) < 1e-12 {
		t.Error("the cost looks like the summed weight of both paths, not the best path")
	}
}

// TestSameHistoryDifferentPrefixes is a regression test for the visited-set
// mistake. Two different prefixes end in the same Markov history; marking that
// history as done, as a shortest-path search would, loses valid candidates.
func TestSameHistoryDifferentPrefixes(t *testing.T) {
	m := modeltest.Build(t, modeltest.Spec{
		Context: 1,
		Trans: map[string]map[string]uint64{
			"<bos>": {"<ls>": 100},
			"<ls>":  {"a": 50, "b": 50},
			"a":     {"x": 100},
			"b":     {"x": 100},
			"x":     {"<le>": 100},
			"<le>":  {"<eos>": 100},
		},
	})
	got, _ := run(t, m, generate.Options{Words: true, Limit: 10})
	have := names(got)
	slices.Sort(have)
	if strings.Join(have, ",") != "ax,bx" {
		t.Errorf("got %v, want both ax and bx: the states share the history [x]", have)
	}
}

// TestLimitIsGlobal checks that -limit counts unique candidates in total, not
// per anchor: the queue is shared, so a highly ranked name comes up under
// every anchor before a lower ranked one appears at all.
func TestLimitIsGlobal(t *testing.T) {
	m := modeltest.Worked(t)
	anchors := []string{"example.com", "dev.example.com", "prod.eu.example.com"}
	got, st := run(t, m, generate.Options{Anchors: anchors, Limit: 6})
	if st.Emitted != 6 || len(got) != 6 {
		t.Fatalf("emitted %d, want exactly 6 in total", st.Emitted)
	}
	perAnchor := map[string]int{}
	for _, c := range got {
		perAnchor[c.Anchor]++
	}
	if len(perAnchor) != 3 {
		t.Errorf("the candidates came from %d anchors, want all 3 to share the budget: %v", len(perAnchor), names(got))
	}
	// Every candidate stays inside its own anchor.
	for _, c := range got {
		if !strings.HasSuffix(c.Hostname, "."+c.Anchor) {
			t.Errorf("%s is not under its anchor %s", c.Hostname, c.Anchor)
		}
	}
}

// TestAnchorsAreNotScored checks that a long or unusual zone name is not
// charged to the candidate: the anchor is already known, so only the new label
// costs anything. The same label under two anchors must cost the same.
func TestAnchorsAreNotScored(t *testing.T) {
	m := modeltest.Worked(t)
	got, _ := run(t, m, generate.Options{
		Anchors: []string{"example.com", "customer-12341.example.com"},
		Limit:   4,
	})
	costs := map[string]float64{}
	for _, c := range got {
		label, _, _ := strings.Cut(c.Hostname, ".")
		if prev, ok := costs[label]; ok && prev != c.Cost {
			t.Errorf("%s costs %v under one anchor and %v under another", label, prev, c.Cost)
		}
		costs[label] = c.Cost
	}
	if len(costs) == 0 {
		t.Fatal("no candidates")
	}
}

func TestExcludeDoesNotCountAgainstLimit(t *testing.T) {
	m := modeltest.Worked(t)
	full, _ := run(t, m, generate.Options{Words: true, Limit: 3})
	got, st := run(t, m, generate.Options{
		Words: true, Limit: 3,
		Exclude: map[string]struct{}{full[0].Hostname: {}},
	})
	if len(got) != 3 {
		t.Fatalf("got %d candidates, want 3: an excluded name must not use up the budget", len(got))
	}
	if slices.Contains(names(got), full[0].Hostname) {
		t.Errorf("%s was excluded but still printed", full[0].Hostname)
	}
	if st.Excluded != 1 {
		t.Errorf("Excluded = %d, want 1", st.Excluded)
	}
}

func TestRepeatedRunsAreIdentical(t *testing.T) {
	for _, m := range []*model.Model{modeltest.Worked(t), trainFixture(t)} {
		opt := generate.Options{Anchors: []string{"example.com", "dev.example.com"}, Limit: 200}
		first, _ := run(t, m, opt)
		for i := 0; i < 3; i++ {
			again, _ := run(t, m, opt)
			if strings.Join(names(first), ",") != strings.Join(names(again), ",") {
				t.Fatal("two runs of the same model gave different candidate sequences")
			}
			for j := range first {
				if first[j].Cost != again[j].Cost {
					t.Fatalf("candidate %d costs %v in one run and %v in another", j, first[j].Cost, again[j].Cost)
				}
			}
		}
	}
}

func TestResourceLimits(t *testing.T) {
	m := trainFixture(t)
	t.Run("frontier", func(t *testing.T) {
		var got int
		st, err := generate.Run(context.Background(), m,
			generate.Options{Anchors: []string{"example.com"}, Limit: 10000, MaxFrontier: 20},
			func(generate.Candidate) error { got++; return nil })
		var limit *generate.LimitError
		if !errors.As(err, &limit) {
			t.Fatalf("err = %v, want a LimitError: a resource stop must be explicit", err)
		}
		if limit.Emitted != got || limit.Emitted != st.Emitted {
			t.Errorf("the error reports %d delivered candidates, the run printed %d", limit.Emitted, got)
		}
		if !strings.Contains(limit.Error(), "incomplete") {
			t.Errorf("the message %q does not say the result is incomplete", limit)
		}
	})
	t.Run("expanded", func(t *testing.T) {
		_, err := generate.Run(context.Background(), m,
			generate.Options{Anchors: []string{"example.com"}, Limit: 10000, MaxExpanded: 50},
			func(generate.Candidate) error { return nil })
		var limit *generate.LimitError
		if !errors.As(err, &limit) {
			t.Fatalf("err = %v, want a LimitError", err)
		}
	})
	t.Run("the error carries the growth the run measured", func(t *testing.T) {
		var got int
		_, err := generate.Run(context.Background(), m,
			generate.Options{Anchors: []string{"example.com"}, Limit: 10000, MaxFrontier: 500},
			func(generate.Candidate) error { got++; return nil })
		var limit *generate.LimitError
		if !errors.As(err, &limit) {
			t.Fatalf("err = %v, want a LimitError", err)
		}
		if limit.Want != 10000 {
			t.Errorf("Want = %d, want the 10000 that was asked for", limit.Want)
		}
		if limit.Frontier <= limit.Value {
			t.Errorf("Frontier = %d, want more than the cap of %d that stopped the run", limit.Frontier, limit.Value)
		}
		if limit.Expanded <= 0 {
			t.Errorf("Expanded = %d, want the states the run processed", limit.Expanded)
		}
		held, processed, ok := limit.Rates()
		if !ok {
			t.Fatal("Rates reported nothing although the run delivered candidates")
		}
		if want := float64(limit.Frontier) / float64(got); held != want {
			t.Errorf("held = %v, want %v", held, want)
		}
		if want := float64(limit.Expanded) / float64(got); processed != want {
			t.Errorf("processed = %v, want %v", processed, want)
		}
		// The suggestion scales with the limit asked for, and is at least
		// what this run already needed: a suggestion below the cap that
		// just failed would send the caller round the same loop.
		frontier, expanded, ok := limit.Need(limit.Want)
		if !ok {
			t.Fatal("Need gave no estimate for the limit that was asked for")
		}
		if frontier <= limit.Value {
			t.Errorf("Need suggests -max-frontier %d, not more than the %d that failed", frontier, limit.Value)
		}
		if expanded <= limit.Expanded {
			t.Errorf("Need suggests -max-expanded %d, not more than the %d already processed", expanded, limit.Expanded)
		}
		bigger, _, _ := limit.Need(2 * limit.Want)
		if bigger <= frontier {
			t.Errorf("twice the limit suggests %d, not more than %d", bigger, frontier)
		}
		// Two significant digits, so an extrapolation does not read like a
		// measurement.
		if s := fmt.Sprint(frontier); len(strings.Trim(s[2:], "0")) != 0 && frontier >= 100 {
			t.Errorf("-max-frontier %d is not rounded to two significant digits", frontier)
		}
		if _, _, ok := limit.Need(0); ok {
			t.Error("Need gave an estimate for a limit of zero")
		}
		if _, _, ok := limit.Need(1 << 62); ok {
			t.Error("Need extrapolated to a value it cannot express")
		}
		var empty generate.LimitError
		if _, _, ok := empty.Rates(); ok {
			t.Error("Rates reported a rate for a run that delivered nothing")
		}
	})
	t.Run("a small limit stops quickly", func(t *testing.T) {
		_, st := run(t, m, generate.Options{Anchors: []string{"example.com"}, Limit: 1})
		if st.Emitted != 1 {
			t.Errorf("Emitted = %d, want 1", st.Emitted)
		}
		if st.Expanded > 10000 {
			t.Errorf("Expanded = %d for a single candidate", st.Expanded)
		}
	})
}

func TestEmitErrorStopsTheRun(t *testing.T) {
	m := trainFixture(t)
	want := errors.New("downstream went away")
	got := 0
	_, err := generate.Run(context.Background(), m,
		generate.Options{Anchors: []string{"example.com"}, Limit: 1000},
		func(generate.Candidate) error {
			got++
			if got == 3 {
				return want
			}
			return nil
		})
	if !errors.Is(err, want) {
		t.Errorf("err = %v, want the emit error", err)
	}
	if got != 3 {
		t.Errorf("emit was called %d times, want 3: the run should stop at the error", got)
	}
}

func TestContextCancelled(t *testing.T) {
	m := trainFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := generate.Run(ctx, m, generate.Options{Anchors: []string{"example.com"}, Limit: 10000},
		func(generate.Candidate) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestOptionsAreChecked(t *testing.T) {
	m := trainFixture(t)
	tests := []struct {
		name string
		opt  generate.Options
		want string
	}{
		{"no anchor", generate.Options{}, "anchor"},
		{"words with an anchor", generate.Options{Words: true, Anchors: []string{"example.com"}}, "anchor"},
		{"depth beyond the model", generate.Options{Anchors: []string{"example.com"}, MaxDepth: 3}, "multi_label"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := generate.Run(context.Background(), m, tt.opt, func(generate.Candidate) error { return nil })
			if err == nil {
				t.Fatal("the options were accepted")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q does not mention %q", err, tt.want)
			}
		})
	}
}

// TestNoUnexpandedPatternReachesOutput checks that no candidate carries a
// pattern token's text instead of a concrete value.
func TestNoUnexpandedPatternReachesOutput(t *testing.T) {
	for _, m := range []*model.Model{modeltest.Worked(t), trainFixture(t)} {
		got, _ := run(t, m, generate.Options{Anchors: []string{"example.com"}, Limit: 500})
		for _, c := range got {
			if strings.ContainsAny(c.Hostname, "{}") {
				t.Errorf("%s contains pattern syntax", c.Hostname)
			}
			for _, tok := range m.Tokens {
				if tok.Kind == tokenizer.KindNumeric && strings.Contains(c.Hostname, tok.String()) {
					t.Errorf("%s contains the unexpanded token %s", c.Hostname, tok)
				}
			}
		}
	}
}

// TestGeneratesBeyondTheCorpus checks that the hybrid model actually
// generalizes: it must produce combinations that were never training entries,
// without any word being hardcoded.
func TestGeneratesBeyondTheCorpus(t *testing.T) {
	m := trainFixture(t)
	got, _ := run(t, m, generate.Options{Words: true, Limit: 200})
	inCorpus := map[string]bool{}
	for _, l := range fixtureLabels {
		inCorpus[l] = true
	}
	var novel []string
	for _, c := range got {
		if !inCorpus[c.Hostname] {
			novel = append(novel, c.Hostname)
		}
	}
	if len(novel) == 0 {
		t.Fatalf("every one of the %d candidates was already a training entry", len(got))
	}
	// And the corpus's own entries rank well: generalizing must not come at
	// the price of losing what was actually seen.
	found := 0
	for _, c := range got {
		if inCorpus[c.Hostname] {
			found++
		}
	}
	if found < len(fixtureLabels)/2 {
		t.Errorf("only %d of %d training entries are in the first %d candidates", found, len(fixtureLabels), len(got))
	}
	t.Logf("%d of %d candidates are new combinations, for example %s",
		len(novel), len(got), strings.Join(novel[:min(5, len(novel))], " "))
}

var fixtureLabels = []string{
	"api", "api-prod", "api-test", "backup", "backup-prod", "backup-test",
	"ftp", "ftp-prod", "ftp-test", "mail", "mail1", "mail2", "web-prod-01",
	"web-prod-02", "web-test-01", "web-test-02", "www", "www-01", "www-02", "www-04",
}

func trainFixture(t *testing.T) *model.Model {
	t.Helper()
	m, err := model.Train(context.Background(), corpus.Unweighted(fixtureLabels), model.TrainOptions{
		CorpusKind: "label_dictionary", SupportKind: model.SupportUniqueEntry,
		MaxContext: 3, VocabSize: 128,
		MinPairSupport: 2, MinPatternSupport: 2, MinContextSupport: 1,
		NumericMaxWidth: 3, Tau: 10, Alpha: 0.01, Epsilon: 0.05,
	})
	if err != nil {
		t.Fatalf("Train: %v", err)
	}
	return m
}

func BenchmarkGenerate(b *testing.B) {
	m, err := model.Train(context.Background(), corpus.Unweighted(fixtureLabels), model.TrainOptions{
		CorpusKind: "label_dictionary", SupportKind: model.SupportUniqueEntry,
		MaxContext: 3, VocabSize: 128,
		MinPairSupport: 2, MinPatternSupport: 2, MinContextSupport: 1,
		NumericMaxWidth: 3, Tau: 10, Alpha: 0.01, Epsilon: 0.05,
	})
	if err != nil {
		b.Fatal(err)
	}
	for _, limit := range []int{100, 10000} {
		b.Run(fmt.Sprintf("limit=%d", limit), func(b *testing.B) {
			for b.Loop() {
				if _, err := generate.Run(context.Background(), m,
					generate.Options{Anchors: []string{"example.com"}, Limit: limit},
					func(generate.Candidate) error { return nil }); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
