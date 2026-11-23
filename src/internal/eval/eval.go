// Package eval is the offline evaluation harness: a deterministic corpus
// split, coverage of held back words, and the ablations that say whether each
// layer of the model earns its place.
//
// What it measures is generalization on a wordlist. It is a development test,
// not evidence of production usefulness: a plain dictionary cannot say how
// common a label is across organizations, which zones exist, or how names are
// spread through the DNS hierarchy. A coverage number here is coverage of
// held back dictionary words and nothing more.
package eval

import (
	"context"
	"fmt"
	"hash/fnv"
	"slices"
	"time"

	"github.com/activedns/activedns-cli/internal/corpus"
	"github.com/activedns/activedns-cli/internal/generate"
	"github.com/activedns/activedns-cli/internal/model"
)

// Split partitions labels deterministically into training, development and
// test parts, by a stable hash of the label itself. The split is by whole
// word, so a held back word is not in the training list at all.
//
// devPercent and testPercent are shares out of 100.
func Split(labels []string, devPercent, testPercent int) (train, dev, test []string) {
	for _, l := range labels {
		h := fnv.New32a()
		h.Write([]byte(l))
		switch bucket := int(h.Sum32() % 100); {
		case bucket < devPercent:
			dev = append(dev, l)
		case bucket < devPercent+testPercent:
			test = append(test, l)
		default:
			train = append(train, l)
		}
	}
	return train, dev, test
}

// SplitEntries partitions weighted entries the same way, by the label alone,
// and returns the training part with its weights intact. A held back word is a
// label and nothing else: what is measured is whether the model can spell a
// word it never saw, and the count it would have carried is not part of that
// question.
func SplitEntries(entries []corpus.Entry, devPercent, testPercent int) (train []corpus.Entry, dev, test []string) {
	weight := make(map[string]uint64, len(entries))
	labels := make([]string, 0, len(entries))
	for _, e := range entries {
		weight[e.Label] = e.Weight
		labels = append(labels, e.Label)
	}
	trainLabels, dev, test := Split(labels, devPercent, testPercent)
	train = make([]corpus.Entry, 0, len(trainLabels))
	for _, l := range trainLabels {
		train = append(train, corpus.Entry{Label: l, Weight: weight[l]})
	}
	return train, dev, test
}

// An Ablation is one configuration to compare under the same candidate budget.
type Ablation struct {
	Name string
	Opt  model.TrainOptions
}

// Ablations returns the comparison the plan asks for: characters only, then
// learned sub-words, then numeric patterns as well, and then context lengths
// for the full model. Each layer has to show a measurable gain.
func Ablations(context int, vocab int, numericWidth uint8) []Ablation {
	base := func() model.TrainOptions {
		return model.TrainOptions{
			CorpusKind: "label_dictionary", SupportKind: model.SupportUniqueEntry,
			MaxContext: context, VocabSize: vocab,
			MinPairSupport: 2, MinPatternSupport: 2, MinContextSupport: 1,
			NumericMaxWidth: numericWidth,
			Tau:             10, Alpha: 0.01, Epsilon: 0.05,
		}
	}
	a, b := base(), base()
	a.VocabSize, a.NumericMaxWidth = 0, 0
	b.NumericMaxWidth = 0
	out := []Ablation{
		{Name: "A characters only", Opt: a},
		{Name: "B characters and sub-words", Opt: b},
		{Name: "C and numeric patterns", Opt: base()},
	}
	for _, k := range []int{2, 4} {
		if k == context {
			continue
		}
		opt := base()
		opt.MaxContext = k
		out = append(out, Ablation{Name: fmt.Sprintf("D context %d", k), Opt: opt})
	}
	return out
}

// A Result is one ablation measured against a held back word list.
type Result struct {
	Name         string
	Entries      int
	Tokens       int
	Merges       int
	Families     int
	Transitions  int
	ModelBytes   int
	TrainTime    time.Duration
	Generated    int
	Coverage     map[int]int // candidate budget to held back words found
	Held         int
	Duplicates   int
	Invalid      int
	Expanded     int
	MaxFrontier  int
	FirstEmit    time.Duration
	GenerateTime time.Duration
	Exhausted    bool
}

// CoverageAt returns the share of held back words found within a budget.
func (r Result) CoverageAt(budget int) float64 {
	if r.Held == 0 {
		return 0
	}
	return float64(r.Coverage[budget]) / float64(r.Held)
}

// Run trains one ablation and measures it: how much of held it generates
// within each budget, and what the search cost to get there.
//
// budgets must be ascending. The largest is the number of candidates actually
// generated; the smaller ones are prefixes of that same run, so the lists are
// comparable and nothing is trained or sampled separately per budget.
func Run(ctx context.Context, a Ablation, train []corpus.Entry, held []string, budgets []int) (Result, error) {
	r := Result{Name: a.Name, Held: len(held), Coverage: map[int]int{}}
	if len(budgets) == 0 {
		return r, fmt.Errorf("no candidate budget given")
	}
	largest := budgets[len(budgets)-1]

	start := time.Now()
	m, err := model.Train(ctx, train, a.Opt)
	if err != nil {
		return r, err
	}
	r.TrainTime = time.Since(start)
	r.Entries = m.Statistics.Entries
	r.Tokens = m.Statistics.Tokens
	r.Merges = m.Statistics.LearnedMerges
	r.Families = m.Statistics.Families
	r.Transitions = m.Statistics.Transitions

	payload, err := model.Marshal(m)
	if err != nil {
		return r, err
	}
	r.ModelBytes = len(payload)

	wanted := make(map[string]struct{}, len(held))
	for _, l := range held {
		wanted[l] = struct{}{}
	}

	start = time.Now()
	found, at := 0, 0
	next := 0
	st, err := generate.Run(ctx, m, generate.Options{
		Words: true, Limit: largest,
		MaxFrontier: 2_000_000, MaxExpanded: 50_000_000,
	}, func(c generate.Candidate) error {
		if at == 0 {
			r.FirstEmit = time.Since(start)
		}
		at++
		if _, ok := wanted[c.Hostname]; ok {
			found++
		}
		for next < len(budgets) && at == budgets[next] {
			r.Coverage[budgets[next]] = found
			next++
		}
		return nil
	})
	r.GenerateTime = time.Since(start)
	if err != nil {
		return r, err
	}
	// A budget larger than the search space keeps the final count.
	for ; next < len(budgets); next++ {
		r.Coverage[budgets[next]] = found
	}
	r.Generated = st.Emitted
	r.Duplicates = st.DuplicateStrings
	r.Invalid = st.Invalid
	r.Expanded = st.Expanded
	r.MaxFrontier = st.MaxFrontier
	r.Exhausted = st.Exhausted
	return r, nil
}

// Table renders results as a fixed-width table for a report.
func Table(results []Result, budgets []int) string {
	out := fmt.Sprintf("%-28s %7s %7s %8s %9s %9s", "ablation", "tokens", "merges", "families", "model KiB", "train s")
	for _, b := range budgets {
		out += fmt.Sprintf(" %9s", fmt.Sprintf("cov@%d", b))
	}
	out += fmt.Sprintf(" %9s %9s %9s\n", "expanded", "heap max", "gen s")
	for _, r := range results {
		out += fmt.Sprintf("%-28s %7d %7d %8d %9.1f %9.2f",
			r.Name, r.Tokens, r.Merges, r.Families,
			float64(r.ModelBytes)/1024, r.TrainTime.Seconds())
		for _, b := range budgets {
			out += fmt.Sprintf(" %8.2f%%", 100*r.CoverageAt(b))
		}
		out += fmt.Sprintf(" %9d %9d %9.2f\n", r.Expanded, r.MaxFrontier, r.GenerateTime.Seconds())
	}
	return out
}

// Budgets returns ascending budgets no larger than cap.
func Budgets(cap int, want ...int) []int {
	var out []int
	for _, b := range want {
		if b <= cap {
			out = append(out, b)
		}
	}
	if len(out) == 0 {
		out = []int{cap}
	}
	slices.Sort(out)
	return out
}
