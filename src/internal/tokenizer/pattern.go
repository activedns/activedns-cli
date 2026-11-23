package tokenizer

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// A Sketch is a label split into fixed literal parts and its maximal digit
// spans: the shape a numeric pattern family may generalize. Parts is always
// one longer than Values, and either end may be empty.
type Sketch struct {
	Parts  []string
	Values []string
}

// MakeSketch splits label on its maximal digit spans.
func MakeSketch(label string) Sketch {
	var s Sketch
	start := 0
	for i := 0; i < len(label); {
		if !isDigit(label[i]) {
			i++
			continue
		}
		j := i
		for j < len(label) && isDigit(label[j]) {
			j++
		}
		s.Parts = append(s.Parts, label[start:i])
		s.Values = append(s.Values, label[i:j])
		start, i = j, j
	}
	s.Parts = append(s.Parts, label[start:])
	return s
}

// Key identifies the sketch: the literal parts and the width of each digit
// span. Width is part of the identity, so www-01 and www-1 are different
// sketches and 01 and 1 are never mixed into one value space.
func (s Sketch) Key() string {
	widths := make([]uint8, len(s.Values))
	for i, v := range s.Values {
		widths[i] = uint8(len(v))
	}
	return sketchKey(s.Parts, widths)
}

// sketchKey encodes the parts and widths unambiguously: a label in this
// profile cannot contain a NUL, so the separator cannot occur in a part.
func sketchKey(parts []string, widths []uint8) string {
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			b.WriteByte(0)
			b.WriteString(strconv.Itoa(int(widths[i-1])))
			b.WriteByte(0)
		}
		b.WriteString(p)
	}
	return b.String()
}

// A Family is a sketch the training data supports well enough to generate
// from. The literal parts stay fixed; a generalized slot becomes a {Nw} token
// whose concrete value the model's value distribution ranks. A slot that did
// not qualify keeps its digits as ordinary literal tokens.
type Family struct {
	Parts       []string
	Widths      []uint8
	Generalized []bool
	Support     uint64
}

// Key is the sketch key this family answers for.
func (f *Family) Key() string { return sketchKey(f.Parts, f.Widths) }

// String is the inspect form. A generalized slot is shown as {N2}, a slot that
// did not qualify and keeps its digits literal as (N2).
func (f *Family) String() string {
	var b strings.Builder
	for i, p := range f.Parts {
		if i > 0 {
			if f.Generalized[i-1] {
				fmt.Fprintf(&b, "{N%d}", f.Widths[i-1])
			} else {
				fmt.Fprintf(&b, "(N%d)", f.Widths[i-1])
			}
		}
		b.WriteString(p)
	}
	return b.String()
}

// Families is a model's numeric policy: the sketches that generalize, and
// which of their slots do. It is stored in the model so a candidate is
// tokenized the same way at generation time as during training.
type Families struct {
	byKey map[string]*Family
	list  []*Family
}

// NewFamilies builds a family set from stored families.
func NewFamilies(list []*Family) (*Families, error) {
	fs := &Families{byKey: make(map[string]*Family, len(list))}
	for i, f := range list {
		if len(f.Parts) != len(f.Widths)+1 || len(f.Generalized) != len(f.Widths) {
			return nil, fmt.Errorf("pattern family %d: %d parts, %d widths and %d flags are inconsistent",
				i, len(f.Parts), len(f.Widths), len(f.Generalized))
		}
		if len(f.Widths) == 0 {
			return nil, fmt.Errorf("pattern family %d: no digit span", i)
		}
		for _, w := range f.Widths {
			if w < 1 || w > MaxNumericWidth {
				return nil, fmt.Errorf("pattern family %d: width %d outside 1..%d", i, w, MaxNumericWidth)
			}
		}
		if !slices.Contains(f.Generalized, true) {
			return nil, fmt.Errorf("pattern family %d: no generalized slot", i)
		}
		if _, dup := fs.byKey[f.Key()]; dup {
			return nil, fmt.Errorf("pattern family %d: duplicate shape %s", i, f)
		}
		fs.byKey[f.Key()] = f
	}
	fs.list = list
	return fs, nil
}

// Lookup returns the family for a sketch key, or nil when the shape does not
// generalize and every digit span stays literal.
func (fs *Families) Lookup(key string) *Family {
	if fs == nil {
		return nil
	}
	return fs.byKey[key]
}

// All returns the families in stored order.
func (fs *Families) All() []*Family {
	if fs == nil {
		return nil
	}
	return fs.list
}

// Widths returns the widths that at least one family generalizes, ascending.
// Those are the {Nw} tokens a vocabulary needs.
func (fs *Families) Widths() []uint8 {
	if fs == nil {
		return nil
	}
	var out []uint8
	for _, f := range fs.list {
		for i, w := range f.Widths {
			if f.Generalized[i] && !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	slices.Sort(out)
	return out
}

// AnalyzeFamilies implements the supported_families_v1 policy: a digit span is
// only generalized when its shape has enough distinct source units behind it
// and the slot itself was seen with at least two different values. A lone
// ipv6 therefore does not become a claim that ipv0 to ipv9 are equally
// interesting, while www-01 and www-02 do become a family.
//
// maxWidth caps how wide a generalized slot may be; 0 disables patterns
// entirely, which is the ablation without them.
func AnalyzeFamilies(labels []string, minSupport uint64, maxWidth uint8) *Families {
	if minSupport == 0 {
		minSupport = 1
	}
	type shape struct {
		parts   []string
		widths  []uint8
		support uint64
		values  []map[string]struct{}
	}
	shapes := make(map[string]*shape)
	order := make([]string, 0)
	for _, label := range labels {
		sk := MakeSketch(label)
		if len(sk.Values) == 0 {
			continue
		}
		key := sk.Key()
		sh := shapes[key]
		if sh == nil {
			sh = &shape{parts: sk.Parts, widths: make([]uint8, len(sk.Values)), values: make([]map[string]struct{}, len(sk.Values))}
			for i, v := range sk.Values {
				sh.widths[i] = uint8(len(v))
				sh.values[i] = make(map[string]struct{})
			}
			shapes[key] = sh
			order = append(order, key)
		}
		sh.support++
		for i, v := range sk.Values {
			sh.values[i][v] = struct{}{}
		}
	}

	slices.Sort(order)
	var list []*Family
	for _, key := range order {
		sh := shapes[key]
		if sh.support < minSupport {
			continue
		}
		gen := make([]bool, len(sh.widths))
		any := false
		for i, w := range sh.widths {
			if w >= 1 && w <= maxWidth && len(sh.values[i]) >= 2 {
				gen[i], any = true, true
			}
		}
		if !any {
			continue
		}
		list = append(list, &Family{Parts: sh.parts, Widths: sh.widths, Generalized: gen, Support: sh.support})
	}
	fs, err := NewFamilies(list)
	if err != nil {
		// AnalyzeFamilies builds the invariants NewFamilies checks.
		panic("tokenizer: inconsistent family analysis: " + err.Error())
	}
	return fs
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
