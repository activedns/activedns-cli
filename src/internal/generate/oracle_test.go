package generate_test

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/activedns/activedns-cli/internal/generate"
	"github.com/activedns/activedns-cli/internal/hostname"
	"github.com/activedns/activedns-cli/internal/model"
	"github.com/activedns/activedns-cli/internal/tokenizer"
)

// This file holds the exhaustive oracle: a plain recursive enumeration of
// every valid path through a small model, written independently of the
// production search. It is the reference the uniform-cost generator is checked
// against, which is the single most important correctness test of the search.

// The oracle's own copy of the grammar phases. Keeping them separate from the
// production constants is the point: a shared bug would not show up.
const (
	oStart = iota
	oInLabel
	oAfterLabel
)

type oracle struct {
	m    *model.Model
	opt  generate.Options
	best map[string]float64
}

type oracleState struct {
	anchor int
	hist   []model.TokenID
	cur    string
	done   []string
	phase  int
	steps  int
	wire   int
	cost   float64
}

// enumerate returns the cheapest cost of every name the model can spell under
// opt, by walking all valid paths.
func enumerate(t *testing.T, m *model.Model, opt generate.Options) map[string]float64 {
	t.Helper()
	opt = withDefaults(opt)
	o := &oracle{m: m, opt: opt, best: map[string]float64{}}
	for i := range opt.Anchors {
		st := oracleState{anchor: i, hist: []model.TokenID{tokenizer.IDBOS}, phase: oStart, wire: 1}
		if !opt.Words {
			st.wire = hostname.WireLen(opt.Anchors[i])
		}
		o.walk(st)
	}
	return o.best
}

func withDefaults(opt generate.Options) generate.Options {
	if opt.MaxDepth <= 0 {
		opt.MaxDepth = generate.DefaultMaxDepth
	}
	if opt.MaxSteps <= 0 {
		opt.MaxSteps = generate.DefaultMaxSteps
	}
	if opt.MaxLabelBytes <= 0 || opt.MaxLabelBytes > hostname.MaxLabelBytes {
		opt.MaxLabelBytes = hostname.MaxLabelBytes
	}
	if opt.Words {
		opt.Anchors = []string{""}
	}
	return opt
}

// room is the oracle's own reckoning of the step budget: a transition is only
// taken when the state can still be finished afterwards. Without it the
// enumeration spends its time on branches that can never complete, and the
// recursion would be the slow part of the test suite.
func (o *oracle) room(st oracleState, after int) bool {
	return st.steps+1+after <= o.opt.MaxSteps
}

func (o *oracle) walk(st oracleState) {
	p := o.m.FullDist(st.hist)
	for id, prob := range p {
		if prob <= 0 {
			continue
		}
		tok := o.m.Token(model.TokenID(id))
		switch {
		case tok.Kind == tokenizer.KindLabelStart:
			if !o.room(st, 3) { // a token, the label end, the sequence end
				continue
			}
			if st.phase == oStart ||
				(st.phase == oAfterLabel && len(st.done) < o.opt.MaxDepth && o.m.Has(model.CapMultiLabel)) {
				next := o.step(st, model.TokenID(id), prob)
				next.phase = oInLabel
				o.walk(next)
			}
		case tok.Kind == tokenizer.KindEOS:
			if st.phase == oAfterLabel && o.room(st, 0) {
				next := o.step(st, model.TokenID(id), prob)
				o.finish(next)
			}
		case tok.Kind == tokenizer.KindLabelEnd:
			if st.phase == oInLabel && st.cur != "" && !strings.HasSuffix(st.cur, "-") && o.room(st, 1) {
				next := o.step(st, model.TokenID(id), prob)
				next.done = append(slices.Clone(st.done), st.cur)
				next.wire = st.wire + 1 + len(st.cur)
				next.cur = ""
				next.phase = oAfterLabel
				o.walk(next)
			}
		case tok.Kind == tokenizer.KindLiteral:
			if st.phase != oInLabel || !o.fits(st, len(tok.Literal)) || !o.room(st, 2) {
				continue
			}
			if st.cur == "" && strings.HasPrefix(tok.Literal, "-") {
				continue
			}
			next := o.step(st, model.TokenID(id), prob)
			next.cur = st.cur + tok.Literal
			o.walk(next)
		case tok.Kind == tokenizer.KindNumeric:
			if st.phase != oInLabel || !o.fits(st, int(tok.Width)) || !o.room(st, 2) {
				continue
			}
			d := o.m.ValueDist(st.hist, tok.Width)
			if d == nil {
				continue
			}
			// Every concrete value gets its own emission weight: the pattern
			// never hands its whole mass to one value.
			for it := d.Iter(); ; {
				value, q, ok := it.Next()
				if !ok {
					break
				}
				next := o.step(st, model.TokenID(id), prob)
				next.cur = st.cur + value
				next.cost -= math.Log(q)
				o.walk(next)
			}
		}
	}
}

func (o *oracle) fits(st oracleState, size int) bool {
	return len(st.cur)+size <= o.opt.MaxLabelBytes &&
		st.wire+1+len(st.cur)+size <= hostname.MaxWireBytes
}

func (o *oracle) step(st oracleState, id model.TokenID, prob float64) oracleState {
	next := st
	next.cost = st.cost - math.Log(prob)
	next.steps = st.steps + 1
	k := o.m.Training.MaxContextTokens
	hist := append(slices.Clone(st.hist), id)
	if len(hist) > k {
		hist = hist[len(hist)-k:]
	}
	next.hist = hist
	return next
}

func (o *oracle) finish(st oracleState) {
	labels := slices.Clone(st.done)
	slices.Reverse(labels)
	name := strings.Join(labels, ".")
	if !o.opt.Words {
		name += "." + o.opt.Anchors[st.anchor]
	}
	for _, l := range st.done {
		if _, err := hostname.NormalizeLabel(l); err != nil {
			return
		}
	}
	if !o.opt.Words {
		if norm, err := hostname.NormalizeName(name); err != nil || norm != name ||
			!hostname.InTarget(name, o.opt.Anchors[st.anchor]) {
			return
		}
	}
	if _, ex := o.opt.Exclude[name]; ex {
		return
	}
	// A name reachable by several token paths keeps the cheapest, which is
	// the best-path score the generator is defined to report.
	if old, seen := o.best[name]; !seen || st.cost < old {
		o.best[name] = st.cost
	}
}

type ranked struct {
	name string
	cost float64
}

// oracleRanking returns the enumeration sorted the way the generator must
// deliver it: by cost, and by name within a cost so the reference order is
// itself stable.
func oracleRanking(t *testing.T, m *model.Model, opt generate.Options) []ranked {
	t.Helper()
	best := enumerate(t, m, opt)
	out := make([]ranked, 0, len(best))
	for name, cost := range best {
		out = append(out, ranked{name, cost})
	}
	slices.SortFunc(out, func(a, b ranked) int {
		if a.cost != b.cost {
			if a.cost < b.cost {
				return -1
			}
			return 1
		}
		return strings.Compare(a.name, b.name)
	})
	return out
}
