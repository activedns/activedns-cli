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
	subzones := fs.Bool("subzones", false, "also use the zones the domain delegates as starting points")
	zonesFile := fs.String("zones-file", "", "local file of known zones, one per line, instead of asking the API")
	maxZones := fs.Int("max-zones", anchors.DefaultMaxZones, "with -subzones, most zones to take as starting points; each 100 is one request")
	offline := fs.Bool("offline", false, "forbid every network call")
	limit := fs.Int("limit", generate.DefaultLimit, "most unique candidates to print in total, across all starting points")
	output := fs.String("output", "", "write to this file instead of standard output")
	words := fs.Bool("words", false, "generate relative labels without a domain suffix")
	exclude := fs.String("exclude", "", "file of already known full names to leave out; they do not count against -limit")
	asJSON := fs.Bool("json", false, "print one JSON record per candidate")
	maxFrontier := fs.Int("max-frontier", generate.DefaultMaxFrontier, "most search states held at once")
	maxExpanded := fs.Int("max-expanded", generate.DefaultMaxExpanded, "most search states processed")
	quiet := fs.Bool("q", false, "leave the status line and the summary off standard error")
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
	if *quiet {
		// Everything below writes status, not result. Errors go back to Run
		// and reach the real standard error either way.
		stderr = io.Discard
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
		provider, err := zoneProvider(*subzones, *zonesFile, *offline, *maxZones)
		if err != nil {
			return err
		}
		anchorList, err = collectAnchors(ctx, stdout, stderr, *quiet, root, provider)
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
	// The candidates are the summary's business, so the live line here is
	// drawn and erased and nothing is left behind.
	what := "relative labels"
	if !*words {
		what = *zone
	}
	prog := startProgress(out, stderr, *quiet, "generating names for %s", what)
	defer prog.erase()

	bw := bufio.NewWriterSize(prog.guard(out), 1<<16)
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
		// A frame is drawn on a flush and only there. Buffered candidates can
		// be pushed out in the middle of a name when the buffer fills, so the
		// cursor is at the start of a line just after a flush and nowhere
		// else; on a terminal shared with the names, that is the difference
		// between one tidy line at the bottom and a bar drawn through a name.
		if n++; n%flushEvery == 0 {
			if err := bw.Flush(); err != nil {
				return err
			}
			prog.step(progress{n: n, noun: "candidate", total: *limit})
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
	prog.erase()
	reportGenerate(stderr, stats, anchorList, opt)
	return nil
}

// collectAnchors gathers the starting points, with a status line when the
// zones have to be fetched. That request is the only one this part of the
// program makes, so it is the part worth seeing; reading a local file is
// reported by the summary alone.
func collectAnchors(ctx context.Context, stdout, stderr io.Writer, quiet bool, root string, p anchors.Provider) ([]anchors.Anchor, error) {
	cp, remote := p.(*anchors.ChildrenProvider)
	if !remote {
		return anchors.Collect(ctx, root, p)
	}
	h := startHeader(stdout, stderr, quiet, "the zones %s delegates", root)
	ph := zoneWalk(h, cp)
	list, err := anchors.Collect(ctx, root, p)
	ph.end()
	if err != nil {
		h.end(0, "zone", 0, err)
		return nil, err
	}
	// The root is a starting point too, and Collect puts it first; the count
	// here is of the zones that were looked up.
	h.end(len(list)-1, "zone", cp.Stats.Pages, nil)
	return list, nil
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
	if len(list) > 1 {
		// Which starting points came from where: the target itself is not a
		// delegation, and a delegation is not a name seen in DNS.
		fmt.Fprintf(stderr, "generate: starting points by source: %s\n", sourceSummary(list))
	}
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
// only starting point. With it, a local file is used when one is given and the
// zone database is asked otherwise, which needs the network.
//
// The zones are delegations, not every name seen below the domain: the latter
// is what 'activedns query *.example.com' answers, and -exclude takes that
// list if you want those names left out.
func zoneProvider(subzones bool, zonesFile string, offline bool, maxZones int) (anchors.Provider, error) {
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
	client, err := newClient()
	if err != nil {
		return nil, err
	}
	return &anchors.ChildrenProvider{Client: client, Max: maxZones}, nil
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
