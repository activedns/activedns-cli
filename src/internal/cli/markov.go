package cli

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/activedns/activedns-cli/internal/corpus"
	"github.com/activedns/activedns-cli/internal/model"
	"github.com/activedns/activedns-cli/internal/tokenizer"
)

// runMarkovTrain trains a model from a local wordlist. It never builds an API
// client: training is offline, always.
func runMarkovTrain(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("markov-train", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: activedns markov-train -input <wordlist> -output <model.mc> [options]")
		fs.PrintDefaults()
	}
	input := fs.String("input", "", "wordlist to train on, one DNS label per line, or - for stdin")
	output := fs.String("output", "", "model file to write, conventionally with a .mc suffix")
	contextTokens := fs.Int("context", 3, "how many previous tokens the model may use")
	vocabSize := fs.Int("vocab-size", 2048, "how many sub-word merges to learn; structural, character and pattern tokens come in addition")
	minPair := fs.Uint64("min-pair-support", 2, "least number of entries behind a merged token pair")
	minPattern := fs.Uint64("min-pattern-support", 2, "least number of entries behind a numeric pattern family")
	minContext := fs.Uint64("min-context-support", 1, "least support for a context to be used before backing off")
	numericWidth := fs.Uint("numeric-max-width", 3, "widest digit span that may become a {Nw} pattern; 0 turns patterns off")
	tau := fs.Float64("tau", 10, "interpolation constant: lambda(h) = D(h)/(D(h)+tau)")
	alpha := fs.Float64("alpha", 0.01, "additive floor for single alphabetic characters in the base distribution")
	epsilon := fs.Float64("epsilon", 0.05, "share of a numeric slot's weight spread over unobserved values; 0 keeps only observed ones")
	strict := fs.Bool("strict", false, "stop at the first unusable input line instead of skipping it")
	maxLine := fs.Int("max-line", corpus.DefaultMaxLineBytes, "longest input line accepted")
	quiet := fs.Bool("q", false, "leave the status line and the summary off standard error")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return usageError{"markov-train takes no arguments, only options"}
	}
	if *input == "" {
		return usageError{"markov-train needs -input"}
	}
	if *output == "" {
		return usageError{"markov-train needs -output"}
	}
	if *numericWidth > tokenizer.MaxNumericWidth {
		return usageError{fmt.Sprintf("-numeric-max-width must be at most %d", tokenizer.MaxNumericWidth)}
	}
	if *contextTokens < 0 || *contextTokens > model.MaxContextTokens {
		return usageError{fmt.Sprintf("-context must be between 0 and %d", model.MaxContextTokens)}
	}
	if *epsilon < 0 || *epsilon > 1 {
		return usageError{"-epsilon must be between 0 and 1"}
	}
	if *tau < 0 || *alpha < 0 {
		return usageError{"-tau and -alpha cannot be negative"}
	}

	if *quiet {
		// Status only: an error still goes back to Run and reaches the real
		// standard error.
		stderr = io.Discard
	}

	r, closeInput, err := openInput(*input)
	if err != nil {
		return err
	}
	defer closeInput()

	// Training says plenty about what it did when it is over; what it lacks
	// on a terminal is a sign of life while it works. So the phases below
	// show a live line and leave nothing behind: with standard error
	// anywhere but a terminal, or under -q, the output is the same as ever.
	prog := startProgress(stdout, stderr, *quiet, "")

	counted := &countingReader{r: r}
	inputBytes := inputSize(*input)
	ph := prog.phase(fmt.Sprintf("reading %s", *input), func() progress {
		return progress{n: int(counted.n.Load()), total: int(inputBytes), bytes: true}
	})
	entries, stats, err := corpus.ReadEntries(ctx, counted, *strict, *maxLine)
	ph.end()
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "markov-train: read %d lines, %d usable, %d unique labels\n", stats.Lines, stats.Valid, stats.Unique)
	for _, reason := range stats.ReasonsSorted() {
		fmt.Fprintf(stderr, "markov-train: skipped %s: %s\n", plural(stats.Reasons[reason], "line"), reason)
	}
	// What the input was weighted by belongs on stderr before training, not
	// only in the model: a file meant to carry counts that turns out not to
	// is a silent change of meaning otherwise.
	switch {
	case stats.Mixed():
		fmt.Fprintf(stderr, "markov-train: %s of %d carried a count and the rest did not; the rest weigh 1 each\n",
			plural(stats.Counted, "line"), stats.Valid)
	case stats.Weighted():
		fmt.Fprintf(stderr, "markov-train: every line carried a count, %d in total; counts scale the transition probabilities\n",
			stats.TotalWeight)
	default:
		fmt.Fprintln(stderr, "markov-train: no counts in the input, so every label weighs 1")
	}
	if len(entries) == 0 {
		return fmt.Errorf("%s: %w", *input, model.ErrNoData)
	}

	// Training reports nothing as it goes, so the line is a spinner and the
	// time: it says the command is working, and nothing it cannot know.
	ph = prog.phase(fmt.Sprintf("training on %s", plural(len(entries), "label")), nil)
	m, err := model.Train(ctx, entries, model.TrainOptions{
		CorpusKind:        string(corpus.KindLabelDictionary),
		SupportKind:       model.SupportUniqueEntry,
		MaxContext:        *contextTokens,
		VocabSize:         *vocabSize,
		MinPairSupport:    *minPair,
		MinPatternSupport: *minPattern,
		MinContextSupport: *minContext,
		NumericMaxWidth:   uint8(*numericWidth),
		Tau:               *tau,
		Alpha:             *alpha,
		Epsilon:           *epsilon,
	})
	ph.end()
	if err != nil {
		return err
	}
	m.Statistics.InputLines = stats.Lines
	m.Statistics.SkippedLines = stats.Skipped
	m.Statistics.CountedLines = stats.Counted
	if len(stats.Reasons) > 0 {
		m.Statistics.SkipReasons = stats.Reasons
	}
	// The identity covers the statistics, so it is computed once they are set.
	if err := m.SetID(); err != nil {
		return err
	}

	st := m.Statistics
	fmt.Fprintf(stderr, "markov-train: vocabulary %d tokens (%d structural, %d characters, %d numeric patterns, %d learned merges)\n",
		st.Tokens, st.StructuralTokens, st.BaseLiterals, st.NumericTokens, st.LearnedMerges)
	fmt.Fprintf(stderr, "markov-train: %d pattern families, %d contexts, %d transitions, %d value sets, %.2f tokens per entry\n",
		st.Families, st.Contexts, st.Transitions, st.ValueSets, st.TokensPerEntry)

	ph = prog.phase(fmt.Sprintf("writing %s", *output), nil)
	err = model.WriteFile(*output, m)
	ph.end()
	if err != nil {
		return err
	}
	size := int64(-1)
	if fi, err := os.Stat(*output); err == nil {
		size = fi.Size()
	}
	fmt.Fprintf(stderr, "markov-train: wrote %s (%s)\nmarkov-train: model id %s\n", *output, humanBytes(size), m.ID)
	return nil
}

// runMarkovInspect prints what a stored model contains. It needs no access to
// the wordlist the model was trained on.
func runMarkovInspect(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("markov-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: activedns markov-inspect -chain <model.mc> [-text <label>]")
		fs.PrintDefaults()
	}
	chain := fs.String("chain", "", "model file to inspect")
	text := fs.String("text", "", "show how one label is tokenized by this model")
	// markov-inspect writes its report to standard output and nothing to
	// standard error, so there is no status line to leave out. -q is still
	// accepted, so that the flag means the same thing on every command and a
	// script need not special-case this one.
	_ = fs.Bool("q", false, "leave the status line off standard error; this command writes none")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return usageError{"markov-inspect takes no arguments, only options"}
	}
	if *chain == "" {
		return usageError{"markov-inspect needs -chain"}
	}
	m, err := model.ReadFile(*chain)
	if err != nil {
		return err
	}

	bw := bufio.NewWriter(stdout)
	defer bw.Flush()
	p := func(k, format string, a ...any) {
		fmt.Fprintf(bw, "%-22s%s\n", k+":", fmt.Sprintf(format, a...))
	}
	st := m.Statistics
	p("file", "%s", *chain)
	p("format version", "%d", m.FormatVersion)
	p("model kind", "%s", m.Kind)
	p("model id", "%s", m.ID)
	p("capabilities", "%s", strings.Join(m.Capabilities, ", "))
	p("rank semantics", "%s (the cost of the cheapest path spelling a name)", m.RankSemantics)
	p("corpus kind", "%s", m.Training.CorpusKind)
	p("support unit", "%s", supportDescription(m.SupportKind))
	p("corpus fingerprint", "%s", m.CorpusFingerprint)
	p("config fingerprint", "%s", m.ConfigFingerprint)
	p("profile", "%s", m.Profile)
	p("numeric policy", "%s", m.NumericPolicy)
	p("tokenizer", "%s", m.Training.TokenizerKind)
	p("vocabulary policy", "%s (-vocab-size counts learned merges only)", m.Training.VocabPolicy)
	p("context tokens", "%d", m.Training.MaxContextTokens)
	p("numeric max width", "%d", m.Training.NumericMaxWidth)
	p("support thresholds", "pair %d, pattern %d, context %d",
		m.Training.MinPairSupport, m.Training.MinPatternSupport, m.Training.MinContextSupport)
	p("smoothing", "tau %g, alpha %g, epsilon %g", m.Training.Tau, m.Training.Alpha, m.Training.Epsilon)
	p("weight policy", "%s", weightDescription(m.Training.WeightPolicy))
	p("input lines", "%d read, %d skipped, %d with a count", st.InputLines, st.SkippedLines, st.CountedLines)
	for _, reason := range sortedReasons(st.SkipReasons) {
		p("  skipped", "%d: %s", st.SkipReasons[reason], reason)
	}
	p("training entries", "%d, total weight %d", st.Entries, st.TotalWeight)
	p("tokens", "%d (%d structural, %d characters, %d numeric patterns, %d learned merges)",
		st.Tokens, st.StructuralTokens, st.BaseLiterals, st.NumericTokens, st.LearnedMerges)
	p("tokens per entry", "%.2f", st.TokensPerEntry)
	p("pattern families", "%d", st.Families)
	p("contexts", "%d", st.Contexts)
	p("transitions", "%d", st.Transitions)
	p("pattern value sets", "%d", st.ValueSets)

	if n := len(m.Merges); n > 0 {
		top := min(n, 20)
		parts := make([]string, top)
		for i := 0; i < top; i++ {
			parts[i] = m.Merges[i].Result()
		}
		p("first merges", "%s", strings.Join(parts, " "))
	}
	if fams := m.Families; len(fams) > 0 {
		top := min(len(fams), 20)
		parts := make([]string, top)
		for i := 0; i < top; i++ {
			parts[i] = fmt.Sprintf("%s(%d)", fams[i], fams[i].Support)
		}
		p("first families", "%s", strings.Join(parts, " "))
	}

	if *text != "" {
		enc, err := m.Tokenizer().EncodeLabel(*text)
		if err != nil {
			return err
		}
		fmt.Fprintln(bw)
		p("text", "%s", *text)
		p("normalized", "%s", enc.Label)
		p("tokens", "%s", enc.String(m.Vocab()))
		if len(enc.Slots) == 0 {
			p("slots", "none")
		} else {
			parts := make([]string, len(enc.Slots))
			for i, pos := range enc.Slots {
				parts[i] = fmt.Sprintf("%s=%s", m.Token(enc.Tokens[pos]), enc.Values[i])
			}
			p("slots", "%s", strings.Join(parts, " "))
		}
		cost, err := m.PathCost(enc)
		if err != nil {
			p("canonical_path_cost", "unavailable: %v", err)
		} else {
			p("canonical_path_cost", "%.6f", cost)
		}
	}
	return bw.Flush()
}

func supportDescription(kind string) string {
	switch kind {
	case model.SupportUniqueEntry:
		return kind + " (one unique wordlist entry; not a domain count)"
	case model.SupportDomain:
		return kind + " (one registrable domain)"
	}
	return kind
}

// weightDescription says what the stored weights mean. A count scales the
// transition probabilities and nothing else: it is not evidence that a name
// resolves, and the structural thresholds never saw it.
func weightDescription(policy string) string {
	switch policy {
	case model.WeightPolicyUniform:
		return policy + " (no counts in the input; every label weighs 1)"
	case model.WeightPolicyCounts:
		return policy + " (input counts scale the transition probabilities only)"
	}
	return policy
}

func sortedReasons(m map[string]int) []string {
	s := corpus.Stats{Reasons: m}
	return s.ReasonsSorted()
}

// inputSize is how many bytes the input holds, for the progress meter, and 0
// when that cannot be known: standard input, or anything that is not a plain
// file. A meter needs a total; a spinner does not.
func inputSize(path string) int64 {
	if path == "-" {
		return 0
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return 0
	}
	return fi.Size()
}

// openInput opens a path, or standard input for "-".
func openInput(path string) (io.Reader, func(), error) {
	if path == "-" {
		return os.Stdin, func() {}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	return bufio.NewReaderSize(f, 1<<16), func() { f.Close() }, nil
}

// plural renders a count with its noun, for the summaries on stderr.
func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func humanBytes(n int64) string {
	if n < 0 {
		return "unknown size"
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, suffixes := float64(n), []string{"KiB", "MiB", "GiB", "TiB"}
	for i, s := range suffixes {
		value /= unit
		if value < unit || i == len(suffixes)-1 {
			return fmt.Sprintf("%.1f %s", value, s)
		}
	}
	return fmt.Sprintf("%d B", n)
}

// atomicFile writes to a temporary file in the target directory and renames it
// into place only on success, so a complete earlier file is never replaced by
// a half written one.
type atomicFile struct {
	f    *os.File
	bw   *bufio.Writer
	path string
	done bool
}

func createAtomic(path string) (*atomicFile, error) {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return nil, err
	}
	return &atomicFile{f: f, bw: bufio.NewWriterSize(f, 1<<16), path: path}, nil
}

func (a *atomicFile) Write(p []byte) (int, error) { return a.bw.Write(p) }

func (a *atomicFile) Flush() error { return a.bw.Flush() }

func (a *atomicFile) commit() error {
	if err := a.bw.Flush(); err != nil {
		return err
	}
	if err := a.f.Close(); err != nil {
		return err
	}
	if err := os.Rename(a.f.Name(), a.path); err != nil {
		return err
	}
	a.done = true
	return nil
}

// abort removes the temporary file. The partly written candidates are
// discarded rather than left where a complete file is expected.
func (a *atomicFile) abort() {
	if a.done {
		return
	}
	a.f.Close()
	os.Remove(a.f.Name())
}
