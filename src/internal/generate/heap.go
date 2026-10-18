package generate

import "github.com/activedns/activedns-cli/internal/model"

// The three things that can sit in the queue. A partial path's cost is a lower
// bound on every completion of it, because the remaining steps only add
// non-negative cost, so partial paths, finished candidates and lazy cursors
// can all compete in one queue.
const (
	// kindNode is a generation state: expanded if partial, printed if done.
	kindNode = iota
	// kindTrans is a cursor over a context's next tokens, in cost order.
	kindTrans
	// kindValue is a cursor over the values of one numeric slot.
	kindValue
)

type item struct {
	cost float64
	seq  uint64 // insertion order: the tie-break at equal cost
	kind int

	n *node

	dist *model.Dist  // kindTrans
	cur  model.Cursor // kindTrans: where in the merged order to continue

	tok   model.TokenID    // kindValue: the numeric pattern token
	tcost float64          // kindValue: cost up to and including the pattern
	iter  *model.ValueIter // kindValue
	val   string           // kindValue: the value this cursor stands for
}

// queue is a min-heap over cost. Equal costs are ordered by insertion, which
// is deterministic because children are always pushed in a fixed order. It is
// a documented order, not alphabetical: the heap does not promise that.
type queue []*item

func (q queue) Len() int { return len(q) }

func (q queue) Less(i, j int) bool {
	if q[i].cost != q[j].cost {
		return q[i].cost < q[j].cost
	}
	return q[i].seq < q[j].seq
}

func (q queue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }

func (q *queue) Push(x any) { *q = append(*q, x.(*item)) }

func (q *queue) Pop() any {
	old := *q
	n := len(old) - 1
	x := old[n]
	old[n] = nil
	*q = old[:n]
	return x
}
