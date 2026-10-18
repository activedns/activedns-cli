package tokenizer

import (
	"fmt"

	"github.com/activedns/activedns-cli/internal/hostname"
)

// A Tokenizer is the one canonical encoder: it always applies the same
// normalization, the same numeric policy and the same ranked merges as
// training did. There is no sampling and no dropout, so a label has exactly
// one encoding.
//
// A label having one encoding does not mean the generator can only reach a
// string one way: ftp can be built as [ftp] or as [f][t][p]. The generator
// handles that explicitly with best-path scoring.
type Tokenizer struct {
	vocab    *Vocab
	merges   []Merge
	rank     map[string]int
	families *Families
}

// New returns a tokenizer over a vocabulary, ranked merges and a family set.
func New(v *Vocab, merges []Merge, fs *Families) *Tokenizer {
	rank := make(map[string]int, len(merges))
	for i, m := range merges {
		if _, dup := rank[m.Left+"\x00"+m.Right]; !dup {
			rank[m.Left+"\x00"+m.Right] = i
		}
	}
	return &Tokenizer{vocab: v, merges: merges, rank: rank, families: fs}
}

// Vocab returns the vocabulary.
func (t *Tokenizer) Vocab() *Vocab { return t.vocab }

// Merges returns the ranked merges.
func (t *Tokenizer) Merges() []Merge { return t.merges }

// Families returns the numeric policy.
func (t *Tokenizer) Families() *Families { return t.families }

// An Encoded label is its token sequence together with the concrete value of
// each numeric slot. The values are kept as strings so that 01 and 1 stay
// distinct and leading zeros survive.
type Encoded struct {
	Label  string
	Tokens []TokenID
	Slots  []int    // positions in Tokens that hold a numeric pattern
	Values []string // the value of each slot, in the same order
}

// String is the inspect form of the token sequence.
func (e Encoded) String(v *Vocab) string {
	s := ""
	for i, id := range e.Tokens {
		if i > 0 {
			s += " "
		}
		tok := v.Token(id)
		if tok.Kind == KindLiteral {
			s += "[" + tok.Literal + "]"
		} else {
			s += tok.String()
		}
	}
	return s
}

// EncodeLabel normalizes label and encodes it.
//
// A digit span becomes a {Nw} token when the label's shape is an approved
// family and that slot generalizes; otherwise its digits stay literal, one
// token each. The remaining text is split on hyphens, each hyphen is its own
// protected token, and the learned merges are applied inside each alphabetic
// span only.
func (t *Tokenizer) EncodeLabel(label string) (Encoded, error) {
	s, err := hostname.NormalizeLabel(label)
	if err != nil {
		return Encoded{}, err
	}
	sk := MakeSketch(s)
	fam := t.families.Lookup(sk.Key())
	enc := Encoded{Label: s}

	for i, part := range sk.Parts {
		if i > 0 {
			value := sk.Values[i-1]
			if fam != nil && fam.Generalized[i-1] {
				id, ok := t.vocab.NumericID(uint8(len(value)))
				if !ok {
					return Encoded{}, fmt.Errorf("tokenizing %q: no {N%d} token in the vocabulary", s, len(value))
				}
				enc.Slots = append(enc.Slots, len(enc.Tokens))
				enc.Values = append(enc.Values, value)
				enc.Tokens = append(enc.Tokens, id)
			} else {
				for j := 0; j < len(value); j++ {
					id, err := t.literal(s, value[j:j+1])
					if err != nil {
						return Encoded{}, err
					}
					enc.Tokens = append(enc.Tokens, id)
				}
			}
		}
		for _, unit := range letterUnits(part) {
			if unit == "-" {
				id, err := t.literal(s, unit)
				if err != nil {
					return Encoded{}, err
				}
				enc.Tokens = append(enc.Tokens, id)
				continue
			}
			for _, sym := range t.mergeSpan(unit) {
				id, err := t.literal(s, sym)
				if err != nil {
					return Encoded{}, err
				}
				enc.Tokens = append(enc.Tokens, id)
			}
		}
	}
	return enc, nil
}

func (t *Tokenizer) literal(label, s string) (TokenID, error) {
	id, ok := t.vocab.LiteralID(s)
	if !ok {
		return 0, fmt.Errorf("tokenizing %q: no token for %q in the vocabulary", label, s)
	}
	return id, nil
}

// mergeSpan applies the ranked merges to one alphabetic span: in each round
// the lowest ranked applicable pair is merged at every non-overlapping
// occurrence, left to right, exactly as during training.
func (t *Tokenizer) mergeSpan(span string) []string {
	syms := make([]string, len(span))
	for i := 0; i < len(span); i++ {
		syms[i] = span[i : i+1]
	}
	if len(t.rank) == 0 {
		return syms
	}
	for len(syms) > 1 {
		bestRank, bestAt := -1, -1
		for i := 0; i+1 < len(syms); i++ {
			if r, ok := t.rank[syms[i]+"\x00"+syms[i+1]]; ok && (bestRank < 0 || r < bestRank) {
				bestRank, bestAt = r, i
			}
		}
		if bestAt < 0 {
			break
		}
		l, r := syms[bestAt], syms[bestAt+1]
		out := make([]string, 0, len(syms))
		for i := 0; i < len(syms); {
			if i+1 < len(syms) && syms[i] == l && syms[i+1] == r {
				out = append(out, l+r)
				i += 2
			} else {
				out = append(out, syms[i])
				i++
			}
		}
		syms = out
	}
	return syms
}

// LetterSpans returns the maximal alphabetic spans of a label: the only places
// a merge may happen.
func LetterSpans(label string) []string {
	var out []string
	start := -1
	for i := 0; i < len(label); i++ {
		if isLetter(label[i]) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out = append(out, label[start:i])
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, label[start:])
	}
	return out
}

// letterUnits splits a part that holds no digits into alphabetic spans and
// single hyphens, keeping their order.
func letterUnits(part string) []string {
	var out []string
	start := -1
	for i := 0; i < len(part); i++ {
		if isLetter(part[i]) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out = append(out, part[start:i])
			start = -1
		}
		out = append(out, part[i:i+1]) // a hyphen
	}
	if start >= 0 {
		out = append(out, part[start:])
	}
	return out
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' }
