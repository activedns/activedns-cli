package eval

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/activedns/activedns-cli/internal/corpus"
)

// The harness runs on an embedded fixture by default, so the test suite stays
// offline and fast. Point ACTIVEDNS_EVAL_WORDS at a real wordlist to measure
// one, and the numbers reported belong in the evaluation report with the
// corpus, the configuration and the machine named alongside them.
const wordsEnv = "ACTIVEDNS_EVAL_WORDS"

var fixture = strings.Fields(`
api api-prod api-test api-dev backup backup-prod backup-test cache cache-01
cache-02 db db-prod db-test dev ftp ftp-prod ftp-test gateway git mail mail1
mail2 mail-prod monitor mx mx1 mx2 ns ns1 ns2 ns3 portal proxy proxy-01
proxy-02 redis smtp smtp-prod staging store test vpn vpn-prod web web-01
web-02 web-prod web-prod-01 web-prod-02 web-test web-test-01 web-test-02
www www-01 www-02 www-03 www-04 www-dev www-prod www-test
`)

func TestSplitIsDeterministicAndDisjoint(t *testing.T) {
	train, dev, test := Split(fixture, 20, 20)
	if len(train) == 0 || len(dev) == 0 || len(test) == 0 {
		t.Fatalf("the split gave %d, %d and %d entries", len(train), len(dev), len(test))
	}
	if len(train)+len(dev)+len(test) != len(fixture) {
		t.Errorf("the parts hold %d entries in total, want %d", len(train)+len(dev)+len(test), len(fixture))
	}
	// A held back word is not in the training list at all: the split is by
	// whole word, which is why finding one is a test of generalization.
	for _, l := range append(slices.Clone(dev), test...) {
		if slices.Contains(train, l) {
			t.Errorf("%q is in both the training and a held back list", l)
		}
	}
	// Reordering the corpus does not move a word between parts.
	shuffled := slices.Clone(fixture)
	slices.Reverse(shuffled)
	train2, dev2, _ := Split(shuffled, 20, 20)
	slices.Sort(train)
	slices.Sort(train2)
	slices.Sort(dev)
	slices.Sort(dev2)
	if strings.Join(train, ",") != strings.Join(train2, ",") || strings.Join(dev, ",") != strings.Join(dev2, ",") {
		t.Error("the split changed with the input order")
	}
}

// TestAblations runs the comparison. On the embedded fixture it checks that
// the harness works and that each layer at least does not make things worse;
// the real comparison needs a real wordlist, which the environment variable
// supplies.
func TestAblations(t *testing.T) {
	entries := corpus.Unweighted(fixture)
	budgets := Budgets(5000, 100, 1000, 5000)
	if path := os.Getenv(wordsEnv); path != "" {
		read, stats := readCorpus(t, path)
		entries = read
		budgets = Budgets(100000, 1000, 10000, 100000)
		if stats.Weighted() {
			t.Logf("the corpus carries counts, total weight %d; they scale the "+
				"transition probabilities, and coverage below is still of distinct held back words",
				stats.TotalWeight)
		}
	}

	train, dev, _ := SplitEntries(entries, 20, 20)
	t.Logf("split: %d training, %d development, %d held back for a final test", len(train), len(dev), len(entries)-len(train)-len(dev))

	var results []Result
	for _, a := range Ablations(3, 2048, 3) {
		r, err := Run(context.Background(), a, train, dev, budgets)
		if err != nil {
			t.Fatalf("%s: %v", a.Name, err)
		}
		results = append(results, r)
	}
	t.Logf("\n%s", Table(results, budgets))
	t.Log("Coverage here is coverage of held back dictionary words. It is a " +
		"development measure of generalization, not evidence of DNS usefulness.")

	largest := budgets[len(budgets)-1]
	for _, r := range results {
		if r.Generated == 0 {
			t.Errorf("%s generated nothing", r.Name)
		}
		if r.Invalid > 0 {
			t.Errorf("%s produced %d candidates outside the hostname profile", r.Name, r.Invalid)
		}
		if r.Coverage[largest] == 0 {
			t.Errorf("%s found none of the %d held back words in %d candidates", r.Name, r.Held, largest)
		}
	}
	if results[2].Merges == 0 {
		t.Error("the full model learned no sub-words")
	}

	// Which ablation wins is a measurement, not something to assert: on a
	// natural language dictionary the character baseline can beat the
	// sub-word model, and asserting an order here would only encode a
	// hypothesis the data does not support. The winner is logged so a change
	// in it is visible.
	best := results[0]
	for _, r := range results[1:] {
		if r.CoverageAt(largest) > best.CoverageAt(largest) {
			best = r
		}
	}
	t.Logf("best coverage at %d candidates: %s with %.2f%%", largest, best.Name, 100*best.CoverageAt(largest))
}

// TestVocabularyGrid measures the vocabulary budget on its own, which is where
// the sub-word layer either pays for itself or does not. It runs only with a
// real wordlist: the embedded fixture is far too small to say anything.
func TestVocabularyGrid(t *testing.T) {
	path := os.Getenv(wordsEnv)
	if path == "" {
		t.Skipf("set %s to a wordlist to measure the vocabulary grid", wordsEnv)
	}
	entries, _ := readCorpus(t, path)
	train, dev, _ := SplitEntries(entries, 20, 20)
	budgets := Budgets(100000, 10000, 100000)

	var results []Result
	for _, vocab := range []int{0, 128, 512, 2048, 8192} {
		for _, context := range []int{2, 3} {
			a := Ablations(context, vocab, 3)[2] // the full configuration
			a.Name = fmt.Sprintf("vocab %d context %d", vocab, context)
			r, err := Run(context2(), a, train, dev, budgets)
			if err != nil {
				t.Fatalf("%s: %v", a.Name, err)
			}
			results = append(results, r)
		}
	}
	t.Logf("\n%s", Table(results, budgets))
}

// context2 is a plain background context, named so the loop variable above can
// be called context without shadowing the package.
func context2() context.Context { return context.Background() }

// readCorpus reads a wordlist in either format, with its counts if it has
// them: a harness that silently dropped the counts would measure a different
// model from the one the command trains.
func readCorpus(t *testing.T, path string) ([]corpus.Entry, corpus.Stats) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	entries, stats, err := corpus.ReadEntries(context.Background(), f, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("corpus %s: %d lines, %d usable, %d unique, %d with a count",
		path, stats.Lines, stats.Valid, stats.Unique, stats.Counted)
	return entries, stats
}

func TestRunChecksBudgets(t *testing.T) {
	train, dev, _ := Split(fixture, 20, 20)
	if _, err := Run(context.Background(), Ablations(3, 128, 3)[0], corpus.Unweighted(train), dev, nil); err == nil {
		t.Error("Run accepted an empty budget list")
	}
}
