// Package generate streams hostname candidates in ranked order.
//
// The search is uniform-cost: a min-heap ordered by the accumulated path cost,
// where every transition and every concrete pattern value contributes its own
// non-negative cost. A candidate is printed when it is popped, not when it is
// discovered, so a cheaper candidate still in the queue always comes first.
//
// A candidate's score is the cost of the cheapest valid path that spells it,
// which is a best-path ranking. It is not the summed probability of every
// segmentation of the string, and it is not a probability that the host
// exists. Nothing here resolves a name or reports anything anywhere.
package generate

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/activedns/activedns-cli/internal/hostname"
	"github.com/activedns/activedns-cli/internal/model"
	"github.com/activedns/activedns-cli/internal/tokenizer"
)

// Development starting points for the resource limits. They are not
// performance guarantees; a different production default needs measurements
// behind it.
const (
	DefaultLimit       = 10000
	DefaultMaxFrontier = 250000
	DefaultMaxExpanded = 5000000
	DefaultMaxDepth    = 1
	DefaultMaxSteps    = 128
)

// Options configures one generation run.
type Options struct {
	// Anchors are the starting points, in a stable order. Every one of them
	// is a condition, not something the model had to guess: only the new
	// labels in front of it cost anything.
	Anchors []string
	// Words generates relative labels with no domain suffix.
	Words bool
	// Limit is the maximum number of unique candidates printed in total,
	// across all anchors. It is not a per-anchor count and not a number of
	// DNS queries.
	Limit int
	// MaxFrontier and MaxExpanded bound memory and work. Reaching either is
	// an explicit incomplete run, never a quiet truncation presented as an
	// exact top-K.
	MaxFrontier int
	MaxExpanded int
	// MaxDepth is how many new labels may go in front of an anchor.
	MaxDepth int
	// MaxLabelBytes may lower the 63 byte label limit.
	MaxLabelBytes int
	// MaxSteps bounds the token transitions of one path.
	MaxSteps int
	// Exclude holds already known full names. An excluded name is not
	// printed and does not count against Limit.
	Exclude map[string]struct{}
}

// A Candidate is one generated name with the cost of its cheapest path.
type Candidate struct {
	Hostname string
	Anchor   string
	Cost     float64
}

// Stats describes what a run did. Emitted is what was actually printed.
type Stats struct {
	Emitted          int
	Excluded         int
	DuplicateStrings int
	Invalid          int
	Expanded         int
	MaxFrontier      int
	Exhausted        bool
}

// A LimitError says a resource limit stopped the search. The run is
// incomplete and reports how many candidates it had already delivered.
//
// It also records what the search was holding and had processed at that
// point, because the limit on its own does not tell a caller what to set
// instead. The frontier grows with the number of candidates delivered — each
// cursor pop replaces itself with a successor and the advanced cursor — so a
// large enough Limit cannot be served by any fixed cap, and the rate this run
// reached is the only honest basis for an estimate.
type LimitError struct {
	Limit    string
	Value    int
	Emitted  int
	Want     int // candidates that were asked for
	Frontier int // states held when the limit stopped the run
	Expanded int // states processed when the limit stopped the run
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("the %s limit of %d was reached after %d candidates; the result is incomplete",
		e.Limit, e.Value, e.Emitted)
}

// Rates returns the states held and the states processed per candidate
// delivered, which is what the run measured about its own growth. It returns
// false when nothing was delivered and there is no rate to report.
func (e *LimitError) Rates() (held, processed float64, ok bool) {
	if e.Emitted <= 0 {
		return 0, 0, false
	}
	n := float64(e.Emitted)
	return float64(e.Frontier) / n, float64(e.Expanded) / n, true
}

// Need estimates the two caps a run of limit candidates would need, by
// extrapolating the rates above. It is a straight line through one measured
// point, and the growth per candidate falls as a run goes on, so the estimate
// is generous rather than tight; the values are rounded to two significant
// digits so they do not read like measurements. It returns false when there is
// no rate to extrapolate, or when the estimate is too large to express.
func (e *LimitError) Need(limit int) (frontier, expanded int, ok bool) {
	held, processed, ok := e.Rates()
	if !ok || limit <= 0 {
		return 0, 0, false
	}
	f, x := held*float64(limit), processed*float64(limit)
	if f > maxEstimate || x > maxEstimate {
		return 0, 0, false
	}
	return roundUpTo2(f), roundUpTo2(x), true
}

// maxEstimate keeps an extrapolation inside an int with room to round up.
const maxEstimate = 1e17

func roundUpTo2(v float64) int {
	if v <= 0 {
		return 0
	}
	step := math.Pow(10, math.Floor(math.Log10(v))-1)
	if step < 1 {
		step = 1
	}
	return int(math.Ceil(v/step) * step)
}

// phases of the DNS grammar a state is in. The machine is what keeps a label
// from being empty, a boundary marker from doubling, and a pattern token from
// ever reaching the output unexpanded.
const (
	phaseStart = iota // before the first label
	phaseInLabel
	phaseAfterLabel
	phaseDone
)

// maxHist bounds a state's token history so a state is a fixed size value.
const maxHist = model.MaxContextTokens

// A node is one generation state. The history is tokens, not characters and
// not DNS levels.
type node struct {
	anchor int32
	hist   [maxHist]model.TokenID
	nhist  uint8
	cur    string   // the label being built
	done   []string // the labels finished, in generation order
	depth  uint8
	phase  uint8
	steps  int32
	wire   int // wire bytes already committed, including the anchor
	cost   float64
}

type gen struct {
	m          *model.Model
	opt        Options
	q          queue
	seq        uint64
	seen       map[string]struct{}
	st         Stats
	multiLabel bool
	context    int
}

// Run generates candidates and passes each to emit in ascending cost. It
// returns when the limit is reached, the search space is exhausted, emit
// fails, the context is cancelled, or a resource limit stops it.
func Run(ctx context.Context, m *model.Model, opt Options, emit func(Candidate) error) (Stats, error) {
	if opt.Limit <= 0 {
		opt.Limit = DefaultLimit
	}
	if opt.MaxFrontier <= 0 {
		opt.MaxFrontier = DefaultMaxFrontier
	}
	if opt.MaxExpanded <= 0 {
		opt.MaxExpanded = DefaultMaxExpanded
	}
	if opt.MaxDepth <= 0 {
		opt.MaxDepth = DefaultMaxDepth
	}
	if opt.MaxSteps <= 0 {
		opt.MaxSteps = DefaultMaxSteps
	}
	if opt.MaxLabelBytes <= 0 || opt.MaxLabelBytes > hostname.MaxLabelBytes {
		opt.MaxLabelBytes = hostname.MaxLabelBytes
	}
	if opt.Words {
		if len(opt.Anchors) > 0 {
			return Stats{}, errors.New("-words generates relative labels and takes no anchor")
		}
		opt.Anchors = []string{""}
	} else if len(opt.Anchors) == 0 {
		return Stats{}, errors.New("no anchor to generate under")
	}
	if opt.MaxDepth > 1 && !m.Has(model.CapMultiLabel) {
		return Stats{}, fmt.Errorf("this model was trained on %s and cannot generate %d DNS levels: it has no %s capability",
			m.Training.CorpusKind, opt.MaxDepth, model.CapMultiLabel)
	}
	if m.Training.MaxContextTokens > maxHist {
		return Stats{}, fmt.Errorf("the model uses a context of %d tokens, over this build's limit of %d",
			m.Training.MaxContextTokens, maxHist)
	}

	g := &gen{
		m:          m,
		opt:        opt,
		seen:       make(map[string]struct{}),
		multiLabel: m.Has(model.CapMultiLabel),
		context:    m.Training.MaxContextTokens,
	}
	for i, a := range opt.Anchors {
		n := &node{anchor: int32(i), phase: phaseStart, wire: 1}
		if !opt.Words {
			n.wire = hostname.WireLen(a)
		}
		n.hist, n.nhist = g.shift(n, tokenizer.IDBOS)
		g.push(&item{kind: kindNode, cost: 0, n: n})
	}

	for g.st.Emitted < opt.Limit {
		if g.q.Len() == 0 {
			g.st.Exhausted = true
			break
		}
		if g.st.Expanded%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return g.st, fmt.Errorf("interrupted after %d candidates: %w", g.st.Emitted, err)
			}
		}
		it := heap.Pop(&g.q).(*item)
		g.st.Expanded++
		if g.st.Expanded > opt.MaxExpanded {
			return g.st, g.limitError("expanded node", opt.MaxExpanded)
		}

		var err error
		switch it.kind {
		case kindNode:
			err = g.popNode(it, emit)
		case kindTrans:
			g.popTrans(it)
		case kindValue:
			g.popValue(it)
		}
		if err != nil {
			return g.st, err
		}
		if g.q.Len() > opt.MaxFrontier {
			return g.st, g.limitError("frontier", opt.MaxFrontier)
		}
	}
	return g.st, nil
}

// limitError records the state of the run alongside the limit that stopped
// it, so the caller can say what a larger run would cost instead of only
// which cap was reached.
func (g *gen) limitError(which string, value int) *LimitError {
	return &LimitError{
		Limit:    which,
		Value:    value,
		Emitted:  g.st.Emitted,
		Want:     g.opt.Limit,
		Frontier: g.q.Len(),
		Expanded: g.st.Expanded,
	}
}

func (g *gen) push(it *item) {
	it.seq = g.seq
	g.seq++
	heap.Push(&g.q, it)
	if g.q.Len() > g.st.MaxFrontier {
		g.st.MaxFrontier = g.q.Len()
	}
}

// pushNode queues a state at its own path cost.
func (g *gen) pushNode(n *node) { g.push(&item{kind: kindNode, cost: n.cost, n: n}) }

// popNode prints a finished candidate or expands a partial one. A finished
// candidate is printed here, on the pop, which is what makes the first
// appearance of a name its cheapest path.
func (g *gen) popNode(it *item, emit func(Candidate) error) error {
	n := it.n
	if n.phase == phaseDone {
		name := g.name(n)
		anchor := g.opt.Anchors[n.anchor]
		if !g.valid(n, name, anchor) {
			return nil
		}
		if _, ex := g.opt.Exclude[name]; ex {
			if _, dup := g.seen[name]; !dup {
				g.seen[name] = struct{}{}
				g.st.Excluded++
			}
			return nil
		}
		if _, dup := g.seen[name]; dup {
			// Another token path spelled the same name. The first one out of
			// the queue was the cheapest, so this one is dropped and counted.
			g.st.DuplicateStrings++
			return nil
		}
		g.seen[name] = struct{}{}
		g.st.Emitted++
		return emit(Candidate{Hostname: name, Anchor: anchor, Cost: n.cost})
	}

	d := g.m.Dist(n.hist[:n.nhist])
	switch n.phase {
	case phaseStart:
		if d.PLabelStart > 0 && g.room(n, afterLabelOpen) {
			g.pushNode(g.startLabel(n, d.PLabelStart))
		}
	case phaseAfterLabel:
		if d.PEOS > 0 && g.room(n, afterEOS) {
			g.pushNode(g.finish(n, d.PEOS))
		}
		if int(n.depth) < g.opt.MaxDepth && g.multiLabel && d.PLabelStart > 0 && g.room(n, afterLabelOpen) {
			g.pushNode(g.startLabel(n, d.PLabelStart))
		}
	case phaseInLabel:
		g.pushTrans(n, d, model.Cursor{})
	}
	return nil
}

// pushTrans queues a cursor at c, keyed by the cost of the token it points at.
func (g *gen) pushTrans(n *node, d *model.Dist, c model.Cursor) {
	e, _, ok := d.At(c)
	if !ok {
		return
	}
	g.push(&item{kind: kindTrans, cost: n.cost - math.Log(e.Prob), n: n, dist: d, cur: c})
}

// popTrans materializes the first still allowed token at or after the cursor
// and leaves the cursor on the next one. The key of a cursor is the cost of
// the token it points at, which is a valid lower bound for everything it
// still represents because the distribution is sorted by weight.
func (g *gen) popTrans(it *item) {
	n, d := it.n, it.dist
	c := it.cur
	for {
		e, next, ok := d.At(c)
		if !ok {
			return // nothing left under this cursor
		}
		c = next
		tok := g.m.Token(e.Token)
		cost := n.cost - math.Log(e.Prob)
		switch tok.Kind {
		case tokenizer.KindLabelEnd:
			if !g.canEnd(n) {
				continue
			}
			g.pushNode(g.endLabel(n, e.Token, cost))
		case tokenizer.KindLiteral:
			if !g.canAdd(n, len(tok.Literal), tok.Literal[0] == '-') {
				continue
			}
			g.pushNode(g.addText(n, e.Token, tok.Literal, cost))
		case tokenizer.KindNumeric:
			if !g.canAdd(n, int(tok.Width), false) {
				continue
			}
			// The pattern is expanded through a ranked cursor: its first
			// value is materialized, the rest stay in one queue entry.
			vd := g.m.ValueDist(n.hist[:n.nhist], tok.Width)
			if vd == nil {
				continue // no context has a value for this width
			}
			iter := vd.Iter()
			v, q, ok := iter.Next()
			if !ok {
				continue
			}
			g.push(&item{kind: kindValue, cost: cost - math.Log(q), n: n, tok: e.Token, tcost: cost, iter: iter, val: v})
		default:
			continue // <bos>, <eos> and <label-start> cannot occur here
		}
		break
	}
	g.pushTrans(n, d, c)
}

// popValue materializes exactly the child its cursor stands for and moves the
// iterator on. The child goes back in the queue; it is never printed here even
// when it is one step from finished.
func (g *gen) popValue(it *item) {
	g.pushNode(g.addText(it.n, it.tok, it.val, it.cost))
	if v, q, ok := it.iter.Next(); ok {
		g.push(&item{kind: kindValue, cost: it.tcost - math.Log(q), n: it.n, tok: it.tok, tcost: it.tcost, iter: it.iter, val: v})
	}
}

// The fewest further transitions a state needs before it can finish. A label
// has to be closed and the sequence ended, and an empty label needs a token
// first. These are what the step budget is measured against.
const (
	afterLiteral   = 2 // <label-end>, <eos>
	afterLabelEnd  = 1 // <eos>
	afterLabelOpen = 3 // a token, <label-end>, <eos>
	afterEOS       = 0
)

// room reports whether a state can still finish within the step budget if the
// next transition leaves it needing after more. The step limit together with
// the byte and label limits is what makes the search finite even where the
// model has a cycle of weight close to 1; checking the whole remainder here,
// rather than only the next step, loses no candidate and keeps the budget from
// being spent exploring branches that cannot finish.
func (g *gen) room(n *node, after int) bool {
	return int(n.steps)+1+after <= g.opt.MaxSteps
}

func (g *gen) canAdd(n *node, size int, hyphen bool) bool {
	if hyphen && n.cur == "" {
		return false // no leading hyphen
	}
	if !g.room(n, afterLiteral) {
		return false
	}
	if len(n.cur)+size > g.opt.MaxLabelBytes {
		return false
	}
	// The label under construction still needs its own length byte.
	return n.wire+1+len(n.cur)+size <= hostname.MaxWireBytes
}

// canEnd allows a label to be closed: it must hold something, and must not
// end in a hyphen.
func (g *gen) canEnd(n *node) bool {
	return n.cur != "" && n.cur[len(n.cur)-1] != '-' && g.room(n, afterLabelEnd)
}

func (g *gen) shift(n *node, tok model.TokenID) ([maxHist]model.TokenID, uint8) {
	h, nh := n.hist, n.nhist
	k := uint8(g.context)
	if k == 0 {
		return h, 0
	}
	if nh < k {
		h[nh] = tok
		return h, nh + 1
	}
	copy(h[:k-1], h[1:k])
	h[k-1] = tok
	return h, k
}

func (g *gen) startLabel(n *node, p float64) *node {
	c := *n
	c.cost = n.cost - math.Log(p)
	c.phase = phaseInLabel
	c.steps = n.steps + 1
	c.hist, c.nhist = g.shift(n, tokenizer.IDLabelStart)
	return &c
}

func (g *gen) addText(n *node, tok model.TokenID, text string, cost float64) *node {
	c := *n
	c.cost = cost
	c.cur = n.cur + text
	c.steps = n.steps + 1
	c.hist, c.nhist = g.shift(n, tok)
	return &c
}

func (g *gen) endLabel(n *node, tok model.TokenID, cost float64) *node {
	c := *n
	c.cost = cost
	c.done = append(append(make([]string, 0, len(n.done)+1), n.done...), n.cur)
	c.wire = n.wire + 1 + len(n.cur)
	c.cur = ""
	c.depth = n.depth + 1
	c.phase = phaseAfterLabel
	c.steps = n.steps + 1
	c.hist, c.nhist = g.shift(n, tok)
	return &c
}

func (g *gen) finish(n *node, p float64) *node {
	c := *n
	c.cost = n.cost - math.Log(p)
	c.phase = phaseDone
	c.steps = n.steps + 1
	c.hist, c.nhist = g.shift(n, tokenizer.IDEOS)
	return &c
}

// name builds the candidate. The labels are generated outwards, so the last
// one generated is the leftmost: a continuation api under prod.eu.example.com
// is api.prod.eu.example.com.
func (g *gen) name(n *node) string {
	labels := make([]string, len(n.done))
	for i, l := range n.done {
		labels[len(n.done)-1-i] = l
	}
	s := strings.Join(labels, ".")
	if g.opt.Words {
		return s
	}
	return s + "." + g.opt.Anchors[n.anchor]
}

// valid is the last check before printing. The grammar machine and the length
// pruning cover the syntax, but a generated label can still fall outside the
// training profile, a label beginning xn-- being the case that matters: the
// model may spell those characters, and this version will not present
// generated text as valid IDNA. Such a name is dropped and counted.
func (g *gen) valid(n *node, name, anchor string) bool {
	for _, label := range n.done {
		if _, err := hostname.NormalizeLabel(label); err != nil {
			g.st.Invalid++
			return false
		}
	}
	if g.opt.Words {
		return true
	}
	norm, err := hostname.NormalizeName(name)
	if err != nil || norm != name || !hostname.InTarget(name, anchor) {
		g.st.Invalid++
		return false
	}
	return true
}
