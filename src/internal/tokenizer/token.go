// Package tokenizer turns a DNS label into the token sequence the model is
// trained and generated over. One sequence mixes three kinds of unit: single
// characters, learned sub-words, and typed numeric patterns such as {N2}. A
// pattern is one atomic token in the Markov context, never the characters
// '{', 'N', '2', '}'.
package tokenizer

import (
	"fmt"
	"strconv"
)

// A TokenID indexes a model's vocabulary.
type TokenID uint32

// Kind is what a token is. A single character and a learned word are both
// KindLiteral: only the length differs, which is what lets one chain produce
// ftp-prod-04 without choosing between a word and a character generator.
type Kind uint8

const (
	KindLiteral Kind = iota
	KindNumeric
	KindBOS
	KindEOS
	KindLabelStart
	KindLabelEnd
)

var kindNames = [...]string{
	KindLiteral:    "literal",
	KindNumeric:    "numeric",
	KindBOS:        "bos",
	KindEOS:        "eos",
	KindLabelStart: "label_start",
	KindLabelEnd:   "label_end",
}

func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "kind(" + strconv.Itoa(int(k)) + ")"
}

// ParseKind is the inverse of Kind.String, for reading a stored model.
func ParseKind(s string) (Kind, bool) {
	for i, name := range kindNames {
		if name == s {
			return Kind(i), true
		}
	}
	return 0, false
}

// A Token is one unit of the chain. Width belongs to KindNumeric and is the
// exact number of digits, so {N2} covers 00 to 99 and keeps leading zeros.
type Token struct {
	Kind    Kind
	Literal string
	Width   uint8
}

// String is the human readable form used by inspect output and tests. It is a
// presentation form: the stored model keeps the typed value.
func (t Token) String() string {
	switch t.Kind {
	case KindLiteral:
		return t.Literal
	case KindNumeric:
		return fmt.Sprintf("{N%d}", t.Width)
	case KindBOS:
		return "<bos>"
	case KindEOS:
		return "<eos>"
	case KindLabelStart:
		return "<label-start>"
	case KindLabelEnd:
		return "<label-end>"
	}
	return "<?>"
}

// The structural tokens have fixed IDs so that a stored model's tables can be
// validated without resolving names first.
const (
	IDBOS        TokenID = 0
	IDEOS        TokenID = 1
	IDLabelStart TokenID = 2
	IDLabelEnd   TokenID = 3
	// NumFixed is how many structural tokens every vocabulary starts with.
	NumFixed = 4
)

var fixedTokens = []Token{
	IDBOS:        {Kind: KindBOS},
	IDEOS:        {Kind: KindEOS},
	IDLabelStart: {Kind: KindLabelStart},
	IDLabelEnd:   {Kind: KindLabelEnd},
}

// MaxNumericWidth is the widest numeric pattern the format allows. It bounds
// the value space of one slot to 10^MaxNumericWidth.
const MaxNumericWidth = 9

// A Vocab is a model's token table. IDs are positions in it and are stable:
// the stored order is the order loaded back.
type Vocab struct {
	tokens []Token
	byKey  map[string]TokenID
}

// NewVocab returns a vocabulary holding only the structural tokens.
func NewVocab() *Vocab {
	v := &Vocab{byKey: make(map[string]TokenID)}
	for _, t := range fixedTokens {
		v.Add(t)
	}
	return v
}

// VocabFrom rebuilds a vocabulary from a stored token table.
func VocabFrom(tokens []Token) (*Vocab, error) {
	if len(tokens) < NumFixed {
		return nil, fmt.Errorf("vocabulary has %d tokens, want at least the %d structural ones", len(tokens), NumFixed)
	}
	for i, want := range fixedTokens {
		if tokens[i] != want {
			return nil, fmt.Errorf("token %d is %v, want the structural token %v", i, tokens[i].Kind, want.Kind)
		}
	}
	v := &Vocab{byKey: make(map[string]TokenID, len(tokens))}
	for i, t := range tokens {
		switch t.Kind {
		case KindLiteral:
			if t.Literal == "" {
				return nil, fmt.Errorf("token %d: empty literal", i)
			}
			if t.Width != 0 {
				return nil, fmt.Errorf("token %d: literal with a width", i)
			}
		case KindNumeric:
			if t.Width < 1 || t.Width > MaxNumericWidth {
				return nil, fmt.Errorf("token %d: numeric width %d outside 1..%d", i, t.Width, MaxNumericWidth)
			}
			if t.Literal != "" {
				return nil, fmt.Errorf("token %d: numeric pattern with literal text", i)
			}
		case KindBOS, KindEOS, KindLabelStart, KindLabelEnd:
			if i >= NumFixed {
				return nil, fmt.Errorf("token %d: a second %v token", i, t.Kind)
			}
		default:
			return nil, fmt.Errorf("token %d: unknown kind %d", i, t.Kind)
		}
		if _, dup := v.byKey[tokenKey(t)]; dup {
			return nil, fmt.Errorf("token %d: duplicate of an earlier token", i)
		}
		v.byKey[tokenKey(t)] = TokenID(i)
	}
	v.tokens = tokens
	return v, nil
}

func tokenKey(t Token) string {
	switch t.Kind {
	case KindLiteral:
		return "l" + t.Literal
	case KindNumeric:
		return "n" + string([]byte{t.Width})
	default:
		return "s" + string([]byte{byte(t.Kind)})
	}
}

// Add returns the ID of t, adding it if it is new.
func (v *Vocab) Add(t Token) TokenID {
	k := tokenKey(t)
	if id, ok := v.byKey[k]; ok {
		return id
	}
	id := TokenID(len(v.tokens))
	v.tokens = append(v.tokens, t)
	v.byKey[k] = id
	return id
}

// Len is the number of tokens.
func (v *Vocab) Len() int { return len(v.tokens) }

// Token returns the token with the given ID.
func (v *Vocab) Token(id TokenID) Token { return v.tokens[id] }

// Tokens returns the token table in ID order.
func (v *Vocab) Tokens() []Token { return v.tokens }

// ID returns the ID of t.
func (v *Vocab) ID(t Token) (TokenID, bool) {
	id, ok := v.byKey[tokenKey(t)]
	return id, ok
}

// LiteralID returns the ID of the literal token s.
func (v *Vocab) LiteralID(s string) (TokenID, bool) {
	return v.ID(Token{Kind: KindLiteral, Literal: s})
}

// NumericID returns the ID of the {Nw} token.
func (v *Vocab) NumericID(w uint8) (TokenID, bool) {
	return v.ID(Token{Kind: KindNumeric, Width: w})
}

// BaseLiterals are the single-character literals every vocabulary contains:
// the hyphen, the digits and the letters. They keep the characters a merge was
// built from available on their own, and they make every normalized label
// encodable even when none of its parts was ever seen.
func BaseLiterals() []string {
	out := []string{"-"}
	for c := byte('0'); c <= '9'; c++ {
		out = append(out, string([]byte{c}))
	}
	for c := byte('a'); c <= 'z'; c++ {
		out = append(out, string([]byte{c}))
	}
	return out
}

// IsBaseAlpha reports whether t is one of the single alphabetic characters.
// Those get the small additive floor in the model's base distribution, so that
// learned merges cannot make them unreachable.
func IsBaseAlpha(t Token) bool {
	return t.Kind == KindLiteral && len(t.Literal) == 1 &&
		t.Literal[0] >= 'a' && t.Literal[0] <= 'z'
}
