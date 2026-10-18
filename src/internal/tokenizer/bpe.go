package tokenizer

import (
	"container/heap"
	"slices"
)

// A Merge is one learned byte-pair merge: the left and right token that become
// one. The order of a model's merges is their rank and is applied in that
// order, so the same text always encodes the same way.
type Merge struct {
	Left, Right string
}

// Result is the token the merge produces.
func (m Merge) Result() string { return m.Left + m.Right }

// TrainBPE learns ranked merges from the alphabetic spans of each source unit.
//
// spans[i] holds the alphabetic spans of source unit i. Only those spans are
// mergeable: hyphens, digit spans, numeric patterns and label boundaries are
// protected, so ftp-prod becomes ftp, -, prod instead of one indivisible
// token. Support is counted in distinct source units, at most one vote per
// unit and pair, so a repeated pair inside one word is not several votes.
//
// Merging stops at maxMerges learned merges or when no pair reaches
// minSupport. A small corpus therefore does not get artificial tokens just to
// fill the vocabulary budget. Ties in support are broken by the left token and
// then the right token, ascending, which makes the result independent of the
// order the input was read in.
func TrainBPE(spans [][]string, maxMerges int, minSupport uint64) []Merge {
	if maxMerges <= 0 {
		return nil
	}
	if minSupport == 0 {
		minSupport = 1
	}

	chars := make([]string, 256)
	for i := range chars {
		chars[i] = string([]byte{byte(i)})
	}
	intern := make(map[string]string)

	// units[i] holds unit i's spans as the symbols merged so far.
	units := make([][][]string, len(spans))
	for i, ss := range spans {
		for _, s := range ss {
			if len(s) < 2 {
				continue // a single character never forms a pair
			}
			syms := make([]string, len(s))
			for j := 0; j < len(s); j++ {
				syms[j] = chars[s[j]]
			}
			units[i] = append(units[i], syms)
		}
	}

	type pair struct{ l, r string }
	// pairUnits maps a pair to the units containing it, which is both its
	// support and the exact set to rebuild when it is merged.
	pairUnits := make(map[pair]map[int32]struct{})
	touched := make(map[pair]struct{})

	addUnit := func(i int32, track bool) {
		for _, s := range units[i] {
			for j := 0; j+1 < len(s); j++ {
				p := pair{s[j], s[j+1]}
				m := pairUnits[p]
				if m == nil {
					m = make(map[int32]struct{})
					pairUnits[p] = m
				}
				m[i] = struct{}{}
				if track {
					touched[p] = struct{}{}
				}
			}
		}
	}
	delUnit := func(i int32) {
		for _, s := range units[i] {
			for j := 0; j+1 < len(s); j++ {
				p := pair{s[j], s[j+1]}
				if m := pairUnits[p]; m != nil {
					delete(m, i)
					if len(m) == 0 {
						delete(pairUnits, p)
					}
					touched[p] = struct{}{}
				}
			}
		}
	}

	for i := range units {
		addUnit(int32(i), false)
	}

	// The queue holds (support, pair) and is allowed to go stale: a popped
	// entry whose support no longer matches the live count is dropped. Every
	// change pushes the new count, so the best live pair is always found.
	h := &pairQueue{}
	for p, m := range pairUnits {
		*h = append(*h, queued{p.l, p.r, uint64(len(m))})
	}
	heap.Init(h)

	merges := make([]Merge, 0, min(maxMerges, 1024))
	for len(merges) < maxMerges {
		var best pair
		found := false
		for h.Len() > 0 {
			q := heap.Pop(h).(queued)
			m, ok := pairUnits[pair{q.l, q.r}]
			if !ok || uint64(len(m)) != q.n {
				continue // stale
			}
			if q.n < minSupport {
				h = &pairQueue{} // nothing left can reach the threshold
				break
			}
			best, found = pair{q.l, q.r}, true
			break
		}
		if !found {
			break
		}

		merges = append(merges, Merge{best.l, best.r})
		result, ok := intern[best.l+best.r]
		if !ok {
			result = best.l + best.r
			intern[result] = result
		}

		affected := make([]int32, 0, len(pairUnits[best]))
		for i := range pairUnits[best] {
			affected = append(affected, i)
		}
		slices.Sort(affected) // rebuild in a fixed order

		clear(touched)
		for _, i := range affected {
			delUnit(i)
			applyMerge(units[i], best.l, best.r, result)
			addUnit(i, true)
		}
		for p := range touched {
			if m := pairUnits[p]; m != nil {
				heap.Push(h, queued{p.l, p.r, uint64(len(m))})
			}
		}
	}
	return merges
}

// applyMerge replaces every non-overlapping occurrence of l,r from left to
// right, in place.
func applyMerge(spans [][]string, l, r, result string) {
	for si, s := range spans {
		out := s[:0]
		changed := false
		for i := 0; i < len(s); {
			if i+1 < len(s) && s[i] == l && s[i+1] == r {
				out = append(out, result)
				i += 2
				changed = true
			} else {
				out = append(out, s[i])
				i++
			}
		}
		if changed {
			spans[si] = out
		}
	}
}

type queued struct {
	l, r string
	n    uint64
}

type pairQueue []queued

func (q pairQueue) Len() int { return len(q) }

// Less orders by support descending, then by left and right token ascending.
// Pairs are unique, so this is a total order and the merge sequence does not
// depend on map iteration order.
func (q pairQueue) Less(i, j int) bool {
	if q[i].n != q[j].n {
		return q[i].n > q[j].n
	}
	if q[i].l != q[j].l {
		return q[i].l < q[j].l
	}
	return q[i].r < q[j].r
}

func (q pairQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *pairQueue) Push(x any)   { *q = append(*q, x.(queued)) }
func (q *pairQueue) Pop() (x any) { old := *q; n := len(old) - 1; x = old[n]; *q = old[:n]; return x }
