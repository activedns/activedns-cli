package model_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/activedns/activedns-cli/internal/model"
)

func writeBytes(t *testing.T, m *model.Model) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := model.Write(&buf, m); err != nil {
		t.Fatalf("Write: %v", err)
	}
	return buf.Bytes()
}

// TestRoundTrip checks that a model written and read back holds the same
// content and generates the same way, without needing the training corpus.
func TestRoundTrip(t *testing.T) {
	m := train(t, fixture, defaults())
	back, err := model.Read(bytes.NewReader(writeBytes(t, m)))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	if back.ID != m.ID {
		t.Errorf("model id %s became %s", m.ID, back.ID)
	}
	if back.CorpusFingerprint != m.CorpusFingerprint || back.ConfigFingerprint != m.ConfigFingerprint {
		t.Error("a fingerprint changed over the round trip")
	}
	if back.Training != m.Training {
		t.Errorf("training config %+v became %+v", m.Training, back.Training)
	}
	if back.Vocab().Len() != m.Vocab().Len() || len(back.Merges) != len(m.Merges) {
		t.Errorf("the vocabulary or the merges changed size")
	}
	if len(back.Transitions) != len(m.Transitions) || len(back.Contexts) != len(m.Contexts) ||
		len(back.PatternValues) != len(m.PatternValues) {
		t.Error("a table changed size")
	}
	// The learned merges must be reused identically, which is what makes a
	// label tokenize the same way after a reload.
	for _, label := range fixture {
		a, err := m.Tokenizer().EncodeLabel(label)
		if err != nil {
			t.Fatal(err)
		}
		b, err := back.Tokenizer().EncodeLabel(label)
		if err != nil {
			t.Fatal(err)
		}
		if a.String(m.Vocab()) != b.String(back.Vocab()) {
			t.Errorf("%q tokenized as %s before and %s after", label, a.String(m.Vocab()), b.String(back.Vocab()))
		}
	}
	// And the weights must come back the same.
	for _, c := range m.Contexts {
		before, after := m.FullDist(c.History), back.FullDist(c.History)
		for i := range before {
			if before[i] != after[i] {
				t.Fatalf("context %v: the weight of token %d changed from %v to %v", c.History, i, before[i], after[i])
			}
		}
	}
	// A reloaded model recomputes the same identity from its own content.
	if err := back.SetID(); err != nil {
		t.Fatal(err)
	}
	if back.ID != m.ID {
		t.Errorf("recomputing the identity of the reloaded model gave %s, want %s", back.ID, m.ID)
	}
}

// TestDeterministicBytes checks that repeated writes of the same model give
// identical bytes, which needs the gzip header to carry no timestamp and no
// file name.
func TestDeterministicBytes(t *testing.T) {
	m := train(t, fixture, defaults())
	first := writeBytes(t, m)
	for i := 0; i < 3; i++ {
		if !bytes.Equal(first, writeBytes(t, m)) {
			t.Fatal("two writes of the same model gave different bytes")
		}
	}
	// And training twice from the same data gives the same bytes, not just
	// the same structure.
	again := train(t, fixture, defaults())
	if !bytes.Equal(first, writeBytes(t, again)) {
		t.Error("two training runs on the same data gave different bytes")
	}
}

func TestReadPlainJSON(t *testing.T) {
	m := train(t, fixture, defaults())
	payload, err := model.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	// The format is decided by the content, not by a file name, so an
	// uncompressed payload reads too.
	back, err := model.Read(bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("Read of plain JSON: %v", err)
	}
	if back.ID != m.ID {
		t.Errorf("model id %s became %s", m.ID, back.ID)
	}
}

// mutated marshals a good model, applies a change to the decoded JSON and
// returns the result, so that each rejection test changes exactly one thing.
func mutated(t *testing.T, change func(doc map[string]any)) []byte {
	t.Helper()
	payload, err := model.Marshal(train(t, fixture, defaults()))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(payload, &doc); err != nil {
		t.Fatal(err)
	}
	change(doc)
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReadRejectsBadModels(t *testing.T) {
	tests := []struct {
		name   string
		change func(doc map[string]any)
		want   string
	}{
		{
			name:   "unknown format version",
			change: func(d map[string]any) { d["format_version"] = 99 },
			want:   "format version",
		},
		{
			// A file from another version also has fields this build does
			// not know. The version has to be reported, not the first
			// unknown field: "unknown field \"s\"" tells a reader nothing
			// about what to do, and "train the model again" does.
			name: "a version 1 file, with its old field names",
			change: func(d map[string]any) {
				d["format_version"] = 1
				for _, t := range d["transitions"].([]any) {
					for _, n := range t.(map[string]any)["n"].([]any) {
						e := n.(map[string]any)
						e["s"], e["w"] = e["w"], nil
						delete(e, "w")
					}
				}
			},
			want: "format version 1 is not supported",
		},
		{
			name:   "unknown model kind",
			change: func(d map[string]any) { d["model_kind"] = "neural_something" },
			want:   "model kind",
		},
		{
			name:   "unknown capability",
			change: func(d map[string]any) { d["capabilities"] = []any{"single_label", "telepathy"} },
			want:   "capability",
		},
		{
			name:   "unknown support kind",
			change: func(d map[string]any) { d["support_kind"] = "domain_count" },
			want:   "support kind",
		},
		{
			name:   "unknown rank semantics",
			change: func(d map[string]any) { d["rank_semantics"] = "existence_probability" },
			want:   "rank semantics",
		},
		{
			name: "unknown normalization profile",
			change: func(d map[string]any) {
				d["normalization"] = map[string]any{"profile": "unicode_v9", "numeric_policy": "supported_families_v1"}
			},
			want: "profile",
		},
		{
			name: "unknown token kind",
			change: func(d map[string]any) {
				d["tokens"] = append(d["tokens"].([]any), map[string]any{"kind": "alphanumeric", "width": 12})
			},
			want: "kind",
		},
		{
			name: "numeric width of zero",
			change: func(d map[string]any) {
				d["tokens"] = append(d["tokens"].([]any), map[string]any{"kind": "numeric"})
			},
			want: "width",
		},
		{
			name: "numeric width over the limit",
			change: func(d map[string]any) {
				d["tokens"] = append(d["tokens"].([]any), map[string]any{"kind": "numeric", "width": 200})
			},
			want: "width",
		},
		{
			name: "a transition to a token that does not exist",
			change: func(d map[string]any) {
				d["transitions"] = append(d["transitions"].([]any),
					map[string]any{"h": []any{0}, "n": []any{map[string]any{"t": 999999, "w": 1}}})
			},
			want: "outside the vocabulary",
		},
		{
			name: "a transition predicting <bos>",
			change: func(d map[string]any) {
				d["transitions"] = append(d["transitions"].([]any),
					map[string]any{"h": []any{2}, "n": []any{map[string]any{"t": 0, "w": 1}}})
			},
			want: "<bos>",
		},
		{
			name: "a transition with no context support",
			change: func(d map[string]any) {
				d["transitions"] = append(d["transitions"].([]any),
					map[string]any{"h": []any{3, 3, 3}, "n": []any{map[string]any{"t": 1, "w": 1}}})
			},
			want: "context support",
		},
		{
			name: "zero weight",
			change: func(d map[string]any) {
				d["transitions"] = append(d["transitions"].([]any),
					map[string]any{"h": []any{0}, "n": []any{map[string]any{"t": 1, "w": 0}}})
			},
			want: "zero weight",
		},
		{
			name: "a context longer than the configured context",
			change: func(d map[string]any) {
				d["context_support"] = append(d["context_support"].([]any),
					map[string]any{"h": []any{1, 1, 1, 1, 1, 1}, "s": 1})
			},
			want: "max_context_tokens",
		},
		{
			name: "a NaN smoothing parameter",
			change: func(d map[string]any) {
				tr := d["training"].(map[string]any)
				tr["tau"] = "NaN" // JSON has no NaN, so a string stands in
			},
			want: "",
		},
		{
			name: "a negative smoothing parameter",
			change: func(d map[string]any) {
				d["training"].(map[string]any)["alpha"] = -1
			},
			want: "alpha",
		},
		{
			name: "epsilon above one",
			change: func(d map[string]any) {
				d["training"].(map[string]any)["epsilon"] = 2
			},
			want: "epsilon",
		},
		{
			name: "a pattern value that is not its stated width",
			change: func(d map[string]any) {
				d["pattern_values"] = append(d["pattern_values"].([]any), map[string]any{
					"h": []any{}, "w": 2, "v": []any{map[string]any{"v": "7", "w": 1}},
				})
			},
			want: "digits",
		},
		{
			name: "a pattern value that is not decimal",
			change: func(d map[string]any) {
				d["pattern_values"] = append(d["pattern_values"].([]any), map[string]any{
					"h": []any{}, "w": 2, "v": []any{map[string]any{"v": "0x", "w": 1}},
				})
			},
			want: "decimal",
		},
		{
			name: "a merge whose result is not a token",
			change: func(d map[string]any) {
				d["merges"] = append(d["merges"].([]any), []any{"zz", "zz"})
			},
			want: "not in the vocabulary",
		},
		{
			name: "a pattern family with no generalized slot",
			change: func(d map[string]any) {
				d["pattern_families"] = append(d["pattern_families"].([]any), map[string]any{
					"parts": []any{"x", ""}, "widths": []any{2}, "generalized": []any{false}, "support": 2,
				})
			},
			want: "generalized",
		},
		{
			name:   "an unknown field",
			change: func(d map[string]any) { d["eval"] = "rm -rf /" },
			want:   "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := model.Read(bytes.NewReader(mutated(t, tt.change)))
			if err == nil {
				t.Fatal("the model was accepted")
			}
			if tt.want != "" && !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q does not mention %q", err, tt.want)
			}
		})
	}
}

func TestReadRejectsCorruptInput(t *testing.T) {
	for name, in := range map[string][]byte{
		"empty":           nil,
		"not JSON":        []byte("this is not a model"),
		"truncated JSON":  []byte(`{"format_version":1,"tokens":[`),
		"truncated gzip":  writeBytes(t, train(t, fixture, defaults()))[:40],
		"gzip of garbage": gzipOf(t, []byte("still not a model")),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := model.Read(bytes.NewReader(in)); err == nil {
				t.Error("corrupt input was accepted as a model")
			}
		})
	}
}

func gzipOf(t *testing.T, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := newGzip(&buf)
	if _, err := zw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestWriteFileIsAtomic checks that a complete earlier model is not left
// replaced by a half written one, and that no temporary file is left behind.
func TestWriteFileIsAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "model.mc")
	m := train(t, fixture, defaults())
	if err := model.WriteFile(path, m); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := model.WriteFile(path, m); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Error("rewriting the same model changed the file")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "model.mc" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("the directory holds %v, want only model.mc", names)
	}

	if _, err := model.ReadFile(filepath.Join(dir, "missing.mc")); err == nil {
		t.Error("reading a missing model succeeded")
	}
}

func TestMarshalHasNoNaN(t *testing.T) {
	m := train(t, fixture, defaults())
	payload, err := model.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"NaN", "Inf"} {
		if bytes.Contains(payload, []byte(bad)) {
			t.Errorf("the payload contains %q", bad)
		}
	}
	if math.IsNaN(m.Statistics.TokensPerEntry) {
		t.Error("TokensPerEntry is NaN")
	}
}

// newGzip is a tiny helper so the corrupt-input test can build a gzip stream
// that is not a model.
func newGzip(w *bytes.Buffer) *gzip.Writer { return gzip.NewWriter(w) }
