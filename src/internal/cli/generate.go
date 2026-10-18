package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/activedns/activedns-cli/internal/anchors"
	"github.com/activedns/activedns-cli/internal/generate"
	"github.com/activedns/activedns-cli/internal/hostname"
	"github.com/activedns/activedns-cli/internal/model"
)

// flushEvery is how often buffered candidates are pushed out, so a slow
// downstream reader sees progress instead of an apparently idle pipe.
const flushEvery = 256

// runGenerate streams ranked candidates. It resolves nothing, validates
// nothing in DNS and reports nothing anywhere: the output is candidate names
// and that is all.
func runGenerate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: activedns generate -chain <model.mc> -zone <domain> [options]")
		fs.PrintDefaults()
	}
	chain := fs.String("chain", "", "model file to generate from")
	zone := fs.String("zone", "", "target domain, for example example.com")
	subzones := fs.Bool("subzones", false, "also use known descendant zones as starting points")
	zonesFile := fs.String("zones-file", "", "local file of known zones, one per line")
	offline := fs.Bool("offline", false, "forbid every network call")
	limit := fs.Int("limit", generate.DefaultLimit, "most unique candidates to print in total, across all starting points")
	output := fs.String("output", "", "write to this file instead of standard output")
	words := fs.Bool("words", false, "generate relative labels without a domain suffix")
	exclude := fs.String("exclude", "", "file of already known full names to leave out; they do not count against -limit")
	asJSON := fs.Bool("json", false, "print one JSON record per candidate")
	maxFrontier := fs.Int("max-frontier", generate.DefaultMaxFrontier, "most search states held at once")
	maxExpanded := fs.Int("max-expanded", generate.DefaultMaxExpanded, "most search states processed")
	quiet := fs.Bool("quiet", false, "leave out the summary on standard error")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return usageError{"generate takes no arguments, only options; the target is -zone"}
	}
	if *chain == "" {
		return usageError{"generate needs -chain pointing at a model file"}
	}
	switch {
	case *words && *zone != "":
		return usageError{"-words generates relative labels and cannot be combined with -zone"}
	case *words && *subzones:
		return usageError{"-words cannot be combined with -subzones"}
	case !*words && *zone == "":
		return usageError{"generate needs -zone, or -words to generate relative labels"}
	}
	if *zonesFile != "" && !*subzones {
		return usageError{"-zones-file only applies with -subzones"}
	}
	if *limit <= 0 {
		return usageError{"-limit must be positive"}
	}

	m, err := model.ReadFile(*chain)
	if err != nil {
		return err
	}

	opt := generate.Options{
		Words:       *words,
		Limit:       *limit,
		MaxFrontier: *maxFrontier,
		MaxExpanded: *maxExpanded,
	}
	var anchorList []anchors.Anchor
	if !*words {
		root, err := hostname.NormalizeName(*zone)
		if err != nil {
			return usageError{fmt.Sprintf("-zone %v", err)}
		}
		provider, err := zoneProvider(*subzones, *zonesFile, *offline)
		if err != nil {
			return err
		}
		anchorList, err = anchors.Collect(ctx, root, provider)
		if err != nil {
			return err
		}
		opt.Anchors = anchors.Names(anchorList)
	}
	if *exclude != "" {
		opt.Exclude, err = readExclude(*exclude)
		if err != nil {
			return err
		}
	}

	out := stdout
	var file *atomicFile
	if *output != "" {
		file, err = createAtomic(*output)
		if err != nil {
			return err
		}
		defer file.abort()
		out = file
	}
	bw := bufio.NewWriterSize(out, 1<<16)
	enc := json.NewEncoder(bw)

	n := 0
	emit := func(c generate.Candidate) error {
		if *asJSON {
			if err := enc.Encode(jsonCandidate{
				Hostname: c.Hostname,
				Anchor:   c.Anchor,
				Cost:     c.Cost,
				ModelID:  m.ID,
				RankMode: m.RankSemantics,
			}); err != nil {
				return err
			}
		} else if _, err := fmt.Fprintln(bw, c.Hostname); err != nil {
			return err
		}
		if n++; n%flushEvery == 0 {
			return bw.Flush()
		}
		return nil
	}

	stats, runErr := generate.Run(ctx, m, opt, emit)
	if flushErr := bw.Flush(); flushErr != nil && runErr == nil {
		runErr = flushErr
	}
	if runErr != nil {
		// A closed pipe downstream is an ordinary end to the run, not a
		// failure: head or a terminated reader leaves nothing to say.
		if isBrokenPipe(runErr) {
			return nil
		}
		var limit *generate.LimitError
		if errors.As(runErr, &limit) {
			if advice := limitAdvice(limit); advice != "" {
				return fmt.Errorf("%w\n%s", runErr, advice)
			}
		}
		return runErr
	}
	if file != nil {
		if err := file.commit(); err != nil {
			return err
		}
	}
	if !*quiet {
		reportGenerate(stderr, stats, anchorList, opt)
	}
	return nil
}

// limitAdvice says what a resource limit means for the options that were
// asked for. Naming the cap that was reached is not enough to act on: the
// frontier grows with the number of candidates delivered, so the useful
// numbers are the rate this run reached and what that rate implies for the
// -limit on the command line. The estimate is labelled as one, and a -limit
// too large to serve at all gets the rate without a suggestion to raise a
// flag that would not help.
func limitAdvice(e *generate.LimitError) string {
	held, processed, ok := e.Rates()
	if !ok {
		return ""
	}
	s := fmt.Sprintf("activedns: at that point it held %.1f and had processed %.1f search states per candidate;\n"+
		"activedns: exact ranking needs a frontier that grows with -limit, so no fixed cap serves an unbounded one", held, processed)
	frontier, expanded, ok := e.Need(e.Want)
	if !ok {
		return s + fmt.Sprintf("\nactivedns: -limit %d is past anything those rates can reach; lower it", e.Want)
	}
	return s + fmt.Sprintf("\nactivedns: at that rate -limit %d needs about -max-frontier %d -max-expanded %d\n"+
		"activedns: (an estimate from one point, and a generous one: the rate falls as a run goes on)",
		e.Want, frontier, expanded)
}

type jsonCandidate struct {
	Hostname string  `json:"hostname"`
	Anchor   string  `json:"anchor"`
	Cost     float64 `json:"cost"`
	ModelID  string  `json:"model_id"`
	RankMode string  `json:"rank_mode"`
}

func reportGenerate(stderr io.Writer, stats generate.Stats, list []anchors.Anchor, opt generate.Options) {
	where := plural(len(list), "starting point")
	if opt.Words {
		where = "relative labels"
	}
	fmt.Fprintf(stderr, "generate: %s from %s (%s expanded, %d held at most)\n",
		plural(stats.Emitted, "candidate"), where, plural(stats.Expanded, "state"), stats.MaxFrontier)
	if stats.Exhausted {
		fmt.Fprintf(stderr, "generate: the search space was exhausted before the limit of %d\n", opt.Limit)
	}
	if stats.DuplicateStrings > 0 {
		fmt.Fprintf(stderr, "generate: %s spelled a name already printed\n",
			plural(stats.DuplicateStrings, "further path"))
	}
	if stats.Excluded > 0 {
		fmt.Fprintf(stderr, "generate: %s left out by -exclude\n", plural(stats.Excluded, "candidate"))
	}
	if stats.Invalid > 0 {
		fmt.Fprintf(stderr, "generate: %s fell outside the hostname profile and were dropped\n",
			plural(stats.Invalid, "candidate"))
	}
}

// zoneProvider picks the anchor source. Without -subzones the target is the
// only starting point. The automatic ZoneDB and wildcard sources are phase 6
// work and are reported as missing rather than faked with a built-in list.
func zoneProvider(subzones bool, zonesFile string, offline bool) (anchors.Provider, error) {
	if !subzones {
		if zonesFile != "" {
			return nil, usageError{"-zones-file only applies with -subzones"}
		}
		return nil, nil
	}
	if zonesFile != "" {
		return anchors.FileProvider{Path: zonesFile}, nil
	}
	if offline {
		return nil, usageError{"-subzones without -zones-file would need the network, and -offline forbids it"}
	}
	return nil, errors.New("automatic subzone lookup is not implemented yet; pass -subzones -zones-file <file> with a local list of known zones")
}

// readExclude reads known full names, normalized the same way a candidate is,
// so that a trailing dot or a different case still matches.
func readExclude(path string) (map[string]struct{}, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := make(map[string]struct{})
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), 1<<16)
	for line := 1; sc.Scan(); line++ {
		s := sc.Text()
		if s == "" || s[0] == '#' {
			continue
		}
		name, err := hostname.NormalizeName(s)
		if err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, line, err)
		}
		out[name] = struct{}{}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

// runZones lists the known descendant zones of a domain. It does not claim to
// return every zone that exists.
func runZones(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("zones", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: activedns zones -zone <domain> [-zones-file <file>] [-offline]")
		fs.PrintDefaults()
	}
	zone := fs.String("zone", "", "domain whose known descendant zones to list")
	zonesFile := fs.String("zones-file", "", "local file of known zones, one per line")
	offline := fs.Bool("offline", false, "forbid every network call")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return usageError{"zones takes no arguments, only options; the domain is -zone"}
	}
	if *zone == "" {
		return usageError{"zones needs -zone"}
	}
	root, err := hostname.NormalizeName(*zone)
	if err != nil {
		return usageError{fmt.Sprintf("-zone %v", err)}
	}
	provider, err := zoneProvider(true, *zonesFile, *offline)
	if err != nil {
		return err
	}
	list, err := anchors.Collect(ctx, root, provider)
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(stdout)
	for _, a := range list {
		if _, err := fmt.Fprintln(bw, a.Name); err != nil {
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(stderr, "zones: %s, including %s itself; sources: %s\n",
		plural(len(list), "name"), root, sourceSummary(list))
	return nil
}

func sourceSummary(list []anchors.Anchor) string {
	counts := map[string]int{}
	order := []string{}
	for _, a := range list {
		if counts[a.Source] == 0 {
			order = append(order, a.Source)
		}
		counts[a.Source]++
	}
	s := ""
	for i, src := range order {
		if i > 0 {
			s += ", "
		}
		s += fmt.Sprintf("%s %d", src, counts[src])
	}
	return s
}
