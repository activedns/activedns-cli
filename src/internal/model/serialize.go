package model

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/activedns/activedns-cli/internal/tokenizer"
)

// Limits on reading a model. A model is data, never code: nothing in a file is
// evaluated, and the sizes and table lengths are checked before anything large
// is allocated.
const (
	// MaxFileBytes is the largest model file that is read.
	MaxFileBytes = 1 << 28 // 256 MiB
	// MaxJSONBytes is the largest decompressed payload that is read.
	MaxJSONBytes = 1 << 31 // 2 GiB
	// MaxTokens bounds the vocabulary.
	MaxTokens = 1 << 20
	// MaxTableEntries bounds each of the large tables.
	MaxTableEntries = 1 << 26
)

// ErrTooLarge is returned when a model file exceeds the read limits.
var ErrTooLarge = errors.New("model file is larger than the read limit")

// The wire types are the stored format. They are deliberately separate from
// the in-memory types so the format does not become whatever the Go structs
// happen to be, and so every field can be validated on the way in.
type wireModel struct {
	FormatVersion int           `json:"format_version"`
	ModelKind     string        `json:"model_kind"`
	Capabilities  []string      `json:"capabilities"`
	SupportKind   string        `json:"support_kind"`
	RankSemantics string        `json:"rank_semantics"`
	Normalization wireNorm      `json:"normalization"`
	Training      Training      `json:"training"`
	Tokens        []wireToken   `json:"tokens"`
	Merges        [][2]string   `json:"merges"`
	Families      []wireFamily  `json:"pattern_families"`
	Transitions   []wireTrans   `json:"transitions"`
	Contexts      []wireContext `json:"context_support"`
	PatternValues []wireValues  `json:"pattern_values"`
	Statistics    Statistics    `json:"statistics"`
	Corpus        string        `json:"corpus_fingerprint"`
	Config        string        `json:"config_fingerprint"`
	ModelID       string        `json:"model_id"`
}

type wireNorm struct {
	Profile       string `json:"profile"`
	NumericPolicy string `json:"numeric_policy"`
}

type wireToken struct {
	Kind    string `json:"kind"`
	Literal string `json:"literal,omitempty"`
	Width   uint8  `json:"width,omitempty"`
}

type wireFamily struct {
	Parts       []string `json:"parts"`
	Widths      []uint8  `json:"widths"`
	Generalized []bool   `json:"generalized"`
	Support     uint64   `json:"support"`
}

type wireTrans struct {
	History []TokenID  `json:"h"`
	Next    []wireNext `json:"n"`
}

type wireNext struct {
	Token  TokenID `json:"t"`
	Weight uint64  `json:"w"`
}

type wireContext struct {
	History []TokenID `json:"h"`
	Support uint64    `json:"s"`
}

type wireValues struct {
	History []TokenID   `json:"h"`
	Width   uint8       `json:"w"`
	Values  []wireValue `json:"v"`
}

type wireValue struct {
	Value  string `json:"v"`
	Weight uint64 `json:"w"`
}

func toWire(m *Model) *wireModel {
	w := &wireModel{
		FormatVersion: m.FormatVersion,
		ModelKind:     m.Kind,
		Capabilities:  m.Capabilities,
		SupportKind:   m.SupportKind,
		RankSemantics: m.RankSemantics,
		Normalization: wireNorm{Profile: m.Profile, NumericPolicy: m.NumericPolicy},
		Training:      m.Training,
		Statistics:    m.Statistics,
		Corpus:        m.CorpusFingerprint,
		Config:        m.ConfigFingerprint,
		ModelID:       m.ID,
	}
	w.Tokens = make([]wireToken, len(m.Tokens))
	for i, t := range m.Tokens {
		w.Tokens[i] = wireToken{Kind: t.Kind.String(), Literal: t.Literal, Width: t.Width}
	}
	w.Merges = make([][2]string, len(m.Merges))
	for i, mg := range m.Merges {
		w.Merges[i] = [2]string{mg.Left, mg.Right}
	}
	w.Families = make([]wireFamily, len(m.Families))
	for i, f := range m.Families {
		w.Families[i] = wireFamily{Parts: f.Parts, Widths: f.Widths, Generalized: f.Generalized, Support: f.Support}
	}
	w.Transitions = make([]wireTrans, len(m.Transitions))
	for i, t := range m.Transitions {
		next := make([]wireNext, len(t.Next))
		for j, n := range t.Next {
			next[j] = wireNext{Token: n.Token, Weight: n.Weight}
		}
		w.Transitions[i] = wireTrans{History: t.History, Next: next}
	}
	w.Contexts = make([]wireContext, len(m.Contexts))
	for i, c := range m.Contexts {
		w.Contexts[i] = wireContext{History: c.History, Support: c.Support}
	}
	w.PatternValues = make([]wireValues, len(m.PatternValues))
	for i, s := range m.PatternValues {
		vals := make([]wireValue, len(s.Values))
		for j, v := range s.Values {
			vals[j] = wireValue{Value: v.Value, Weight: v.Weight}
		}
		w.PatternValues[i] = wireValues{History: s.History, Width: s.Width, Values: vals}
	}
	return w
}

func fromWire(w *wireModel) (*Model, error) {
	if len(w.Tokens) > MaxTokens {
		return nil, fmt.Errorf("model has %d tokens, over the limit of %d", len(w.Tokens), MaxTokens)
	}
	for _, n := range []struct {
		name string
		n    int
	}{
		{"transitions", len(w.Transitions)},
		{"contexts", len(w.Contexts)},
		{"pattern value sets", len(w.PatternValues)},
		{"merges", len(w.Merges)},
		{"pattern families", len(w.Families)},
	} {
		if n.n > MaxTableEntries {
			return nil, fmt.Errorf("model has %d %s, over the limit of %d", n.n, n.name, MaxTableEntries)
		}
	}

	m := &Model{
		FormatVersion:     w.FormatVersion,
		Kind:              w.ModelKind,
		Capabilities:      w.Capabilities,
		SupportKind:       w.SupportKind,
		RankSemantics:     w.RankSemantics,
		Profile:           w.Normalization.Profile,
		NumericPolicy:     w.Normalization.NumericPolicy,
		Training:          w.Training,
		Statistics:        w.Statistics,
		CorpusFingerprint: w.Corpus,
		ConfigFingerprint: w.Config,
		ID:                w.ModelID,
	}
	m.Tokens = make([]tokenizer.Token, len(w.Tokens))
	for i, t := range w.Tokens {
		kind, ok := tokenizer.ParseKind(t.Kind)
		if !ok {
			return nil, fmt.Errorf("token %d: unknown kind %q", i, t.Kind)
		}
		m.Tokens[i] = tokenizer.Token{Kind: kind, Literal: t.Literal, Width: t.Width}
	}
	m.Merges = make([]tokenizer.Merge, len(w.Merges))
	for i, mg := range w.Merges {
		m.Merges[i] = tokenizer.Merge{Left: mg[0], Right: mg[1]}
	}
	m.Families = make([]*tokenizer.Family, len(w.Families))
	for i, f := range w.Families {
		m.Families[i] = &tokenizer.Family{Parts: f.Parts, Widths: f.Widths, Generalized: f.Generalized, Support: f.Support}
	}
	m.Transitions = make([]Transition, len(w.Transitions))
	for i, t := range w.Transitions {
		next := make([]Next, len(t.Next))
		for j, n := range t.Next {
			next[j] = Next{Token: n.Token, Weight: n.Weight}
		}
		m.Transitions[i] = Transition{History: t.History, Next: next}
	}
	m.Contexts = make([]Context, len(w.Contexts))
	for i, c := range w.Contexts {
		m.Contexts[i] = Context{History: c.History, Support: c.Support}
	}
	m.PatternValues = make([]ValueSet, len(w.PatternValues))
	for i, s := range w.PatternValues {
		vals := make([]Value, len(s.Values))
		for j, v := range s.Values {
			vals[j] = Value{Value: v.Value, Weight: v.Weight}
		}
		m.PatternValues[i] = ValueSet{History: s.History, Width: s.Width, Values: vals}
	}
	return m, nil
}

// Marshal returns the deterministic JSON payload of a model. The same
// normalized input and the same configuration give the same bytes: every
// table is sorted, and nothing about the build host or the time is in it.
func Marshal(m *Model) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(toWire(m)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// SetID computes the model identity over the whole payload except its own
// identity field and the counts describing the raw input file. The same
// normalized labels and the same configuration must give the same identity,
// and how many lines a particular file had to skip on the way to those labels
// is provenance, not model content. A change in tokenization or in score
// semantics does change the identity, which is the point of it.
func (m *Model) SetID() error {
	w := toWire(m)
	w.ModelID = ""
	w.Statistics.InputLines = 0
	w.Statistics.SkippedLines = 0
	w.Statistics.CountedLines = 0
	w.Statistics.SkipReasons = nil

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(w); err != nil {
		return err
	}
	sum := sha256.Sum256(buf.Bytes())
	m.ID = "sha256:" + hex.EncodeToString(sum[:])
	return nil
}

// Write writes a gzipped model. The gzip header carries no timestamp and no
// file name, so repeated runs produce identical bytes.
func Write(w io.Writer, m *Model) error {
	payload, err := Marshal(m)
	if err != nil {
		return err
	}
	zw, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return err
	}
	zw.Header = gzip.Header{OS: 255} // 255: unknown, and a zero ModTime
	if _, err := zw.Write(payload); err != nil {
		return err
	}
	return zw.Close()
}

// WriteFile writes a model to path through a temporary file in the same
// directory, renamed into place only after a complete write, so an earlier
// model is never replaced by a truncated one.
func WriteFile(path string, m *Model) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		f.Close()
		os.Remove(tmp) // a no-op once the rename succeeded
	}()
	bw := bufio.NewWriter(f)
	if err := Write(bw, m); err != nil {
		return err
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Read reads a model, gzipped or plain JSON. The format is decided by the
// content and the stored format version, never by a file name.
func Read(r io.Reader) (*Model, error) {
	br := bufio.NewReader(io.LimitReader(r, MaxFileBytes+1))
	magic, err := br.Peek(2)
	if err != nil && err != io.EOF {
		return nil, err
	}
	var src io.Reader = br
	if len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		zr, err := gzip.NewReader(br)
		if err != nil {
			return nil, fmt.Errorf("reading the compressed model: %w", err)
		}
		defer zr.Close()
		src = zr
	}
	// The whole payload is read once and then decoded twice: first loosely,
	// for the format version alone, and then strictly. A file from another
	// version has fields this build does not know, and the strict decode
	// would report one of those instead of the version, which is the one
	// thing that would tell a reader what is actually wrong.
	payload, err := io.ReadAll(&limitReader{r: src, left: MaxJSONBytes + 1})
	if err != nil {
		if errors.Is(err, ErrTooLarge) {
			return nil, err
		}
		return nil, fmt.Errorf("reading the model: %w", err)
	}
	var version struct {
		FormatVersion int `json:"format_version"`
	}
	if err := json.Unmarshal(payload, &version); err != nil {
		return nil, fmt.Errorf("the model file is not a valid model: %w", err)
	}
	if version.FormatVersion != FormatVersion {
		return nil, fmt.Errorf("model format version %d is not supported (this build reads version %d); train the model again",
			version.FormatVersion, FormatVersion)
	}
	var w wireModel
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return nil, fmt.Errorf("the model file is not a valid model: %w", err)
	}
	m, err := fromWire(&w)
	if err != nil {
		return nil, err
	}
	if err := m.Prepare(); err != nil {
		return nil, err
	}
	return m, nil
}

// ReadFile reads a model from a file.
func ReadFile(path string) (*Model, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	m, err := Read(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// limitReader fails with ErrTooLarge instead of ending the stream, so an
// oversized payload is an error and not a truncated model.
type limitReader struct {
	r    io.Reader
	left int64
}

func (l *limitReader) Read(p []byte) (int, error) {
	if l.left <= 0 {
		return 0, ErrTooLarge
	}
	if int64(len(p)) > l.left {
		p = p[:l.left]
	}
	n, err := l.r.Read(p)
	l.left -= int64(n)
	if l.left <= 0 && err == nil {
		return n, ErrTooLarge
	}
	return n, err
}
