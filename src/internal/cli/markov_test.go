package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	activedns "github.com/activedns/activedns-go"
)

// forbidNetwork makes every network attempt a test failure: both a call that
// would build an API client and any request through the default transport.
// The offline commands must not touch either.
func forbidNetwork(t *testing.T) {
	t.Helper()
	original := newClient
	newClient = func() (*activedns.Client, error) {
		t.Error("the command built an API client, which an offline command must never do")
		return nil, errors.New("network forbidden in this test")
	}
	t.Cleanup(func() { newClient = original })

	transport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("the command sent a request to %s", r.URL)
		return nil, errors.New("network forbidden in this test")
	})
	t.Cleanup(func() { http.DefaultTransport = transport })
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// cli runs the command line and returns the exit code and both streams.
func cli(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// trainFixture trains the test model and returns its path.
func trainFixture(t *testing.T, extra ...string) string {
	t.Helper()
	forbidNetwork(t)
	path := filepath.Join(t.TempDir(), "fixture.mc")
	args := append([]string{
		"markov-train",
		"-input", "testdata/words.txt",
		"-output", path,
		"-context", "3", "-vocab-size", "128", "-numeric-max-width", "3",
	}, extra...)
	code, stdout, stderr := cli(t, args...)
	if code != exitOK {
		t.Fatalf("markov-train failed with %d: %s", code, stderr)
	}
	if stdout != "" {
		t.Errorf("markov-train wrote to stdout: %q", stdout)
	}
	if !strings.Contains(stderr, "model id sha256:") {
		t.Errorf("stderr does not report the model id: %s", stderr)
	}
	return path
}

func TestMarkovTrain(t *testing.T) {
	path := trainFixture(t)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() == 0 {
		t.Fatal("the model file is empty")
	}
	// No temporary file is left next to it.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("the output directory holds %d files, want only the model", len(entries))
	}
}

// TestMarkovTrainStatisticsToStderr checks that training statistics and the
// reasons lines were skipped go to stderr, so stdout stays clean.
func TestMarkovTrainStatisticsToStderr(t *testing.T) {
	forbidNetwork(t)
	dir := t.TempDir()
	input := filepath.Join(dir, "words.txt")
	if err := os.WriteFile(input, []byte("ftp\nprod\n_tcp\nwww.example.com\nftp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := cli(t, "markov-train", "-input", input, "-output", filepath.Join(dir, "m.mc"))
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	for _, want := range []string{
		"read 5 lines", "3 usable", "2 unique",
		"skipped 1 line: character outside a-z",
		"skipped 1 line: contains a dot",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr does not contain %q:\n%s", want, stderr)
		}
	}
}

func TestMarkovTrainStdin(t *testing.T) {
	forbidNetwork(t)
	// "-" reads standard input, which is what makes training pipeable.
	path := filepath.Join(t.TempDir(), "m.mc")
	stdin, err := os.Open("testdata/words.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	original := os.Stdin
	os.Stdin = stdin
	defer func() { os.Stdin = original }()

	if code, _, stderr := cli(t, "markov-train", "-input", "-", "-output", path); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() == 0 {
		t.Errorf("no model was written from standard input: %v", err)
	}
}

func TestMarkovTrainStrict(t *testing.T) {
	forbidNetwork(t)
	dir := t.TempDir()
	input := filepath.Join(dir, "words.txt")
	if err := os.WriteFile(input, []byte("ftp\n_tcp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "m.mc")
	code, _, stderr := cli(t, "markov-train", "-input", input, "-output", out, "-strict")
	if code != exitError {
		t.Errorf("exit %d, want %d: strict mode should stop at the first bad line", code, exitError)
	}
	if !strings.Contains(stderr, "line 2") {
		t.Errorf("stderr does not name the line: %s", stderr)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Error("a model file was written even though training failed")
	}
}

// TestMarkovTrainEmptyCorpus checks that an input with nothing usable is an
// error and leaves no model behind.
func TestMarkovTrainEmptyCorpus(t *testing.T) {
	forbidNetwork(t)
	dir := t.TempDir()
	input := filepath.Join(dir, "words.txt")
	if err := os.WriteFile(input, []byte("# only comments\n\n_tcp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "m.mc")
	code, _, stderr := cli(t, "markov-train", "-input", input, "-output", out)
	if code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "no valid training data") {
		t.Errorf("stderr = %q, want it to say there was no usable data", stderr)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Error("a model file was written for an empty corpus")
	}
}

func TestMarkovTrainUsageErrors(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"markov-train"}, "needs -input"},
		{[]string{"markov-train", "-input", "testdata/words.txt"}, "needs -output"},
		{[]string{"markov-train", "-input", "x", "-output", "y", "extra"}, "no arguments"},
		{[]string{"markov-train", "-input", "x", "-output", "y", "-numeric-max-width", "99"}, "numeric-max-width"},
		{[]string{"markov-train", "-input", "x", "-output", "y", "-context", "99"}, "context"},
		{[]string{"markov-train", "-input", "x", "-output", "y", "-epsilon", "2"}, "epsilon"},
		{[]string{"markov-train", "-input", "x", "-output", "y", "-tau", "-1"}, "tau"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			code, _, stderr := cli(t, tt.args...)
			if code != exitUsage {
				t.Errorf("exit %d, want %d (stderr: %s)", code, exitUsage, stderr)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Errorf("stderr %q does not mention %q", stderr, tt.want)
			}
		})
	}
}

// TestMarkovTrainReproducible checks that two training runs from the same
// input give byte-identical model files.
func TestMarkovTrainReproducible(t *testing.T) {
	first, err := os.ReadFile(trainFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(trainFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Error("two training runs on the same wordlist produced different files")
	}
}

func TestMarkovInspect(t *testing.T) {
	path := trainFixture(t)
	code, stdout, stderr := cli(t, "markov-inspect", "-chain", path)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	// The inspect output is the command's result, so it belongs on stdout.
	for _, want := range []string{
		"format version:", "hybrid_token_markov",
		"model id:", "capabilities:", "single_label", "numeric_patterns",
		"rank semantics:", "best_path", "label_dictionary",
		"support unit:", "unique_entry", "not a domain count",
		"corpus fingerprint:", "config fingerprint:",
		"tokenizer:", "protected_bpe_v1", "vocabulary policy:",
		"context tokens:", "numeric max width:", "support thresholds:", "smoothing:",
		"training entries:", "tokens:", "pattern families:", "contexts:", "transitions:",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the inspect output does not contain %q", want)
		}
	}
	if stderr != "" {
		t.Errorf("markov-inspect wrote to stderr: %q", stderr)
	}
	// The words come from the data, so the fixture's own vocabulary shows up.
	if !strings.Contains(stdout, "first merges:") || !strings.Contains(stdout, "first families:") {
		t.Error("the inspect output does not show the learned merges and families")
	}
	if !strings.Contains(stdout, "{N2}") {
		t.Errorf("no {N2} family in the inspect output:\n%s", stdout)
	}
}

func TestMarkovInspectText(t *testing.T) {
	path := trainFixture(t)
	code, stdout, stderr := cli(t, "markov-inspect", "-chain", path, "-text", "WWW-04")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{
		"normalized:           www-04",
		"[www] [-] {N2}",
		"{N2}=04",
		"canonical_path_cost:",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the inspect output does not contain %q:\n%s", want, stdout)
		}
	}
}

func TestMarkovInspectErrors(t *testing.T) {
	path := trainFixture(t)
	tests := []struct {
		args []string
		code int
		want string
	}{
		{[]string{"markov-inspect"}, exitUsage, "needs -chain"},
		{[]string{"markov-inspect", "-chain", path, "extra"}, exitUsage, "no arguments"},
		{[]string{"markov-inspect", "-chain", "no-such-file.mc"}, exitError, "no-such-file.mc"},
		{[]string{"markov-inspect", "-chain", path, "-text", "_tcp"}, exitError, "a-z"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			code, _, stderr := cli(t, tt.args...)
			if code != tt.code {
				t.Errorf("exit %d, want %d (stderr: %s)", code, tt.code, stderr)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Errorf("stderr %q does not mention %q", stderr, tt.want)
			}
		})
	}
}

// TestMarkovInspectRejectsCorruptModel checks that a damaged file is a
// controlled error rather than a panic.
func TestMarkovInspectRejectsCorruptModel(t *testing.T) {
	path := trainFixture(t)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(t.TempDir(), "broken.mc")
	if err := os.WriteFile(broken, content[:len(content)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := cli(t, "markov-inspect", "-chain", broken); code != exitError {
		t.Errorf("exit %d, want %d (stderr: %s)", code, exitError, stderr)
	}
}

func TestExistingCommandsUnchanged(t *testing.T) {
	// The new commands appear in the usage text, and the old ones still work
	// the way they did.
	code, stdout, _ := cli(t, "help")
	if code != exitOK {
		t.Fatalf("help exited %d", code)
	}
	for _, want := range []string{"query", "combined", "markov-train", "generate", "markov-inspect", "zones", "version"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the usage text does not list %q", want)
		}
	}
	if code, _, stderr := cli(t, "query"); code != exitUsage || !strings.Contains(stderr, "exactly one query") {
		t.Errorf("query changed behaviour: exit %d, stderr %q", code, stderr)
	}
}

// trainCounted trains on the counted fixture and returns the model path.
func trainCounted(t *testing.T, extra ...string) string {
	t.Helper()
	forbidNetwork(t)
	path := filepath.Join(t.TempDir(), "counted.mc")
	args := append([]string{
		"markov-train",
		"-input", "testdata/counts.txt",
		"-output", path,
		"-context", "3", "-vocab-size", "128", "-numeric-max-width", "3",
	}, extra...)
	code, _, stderr := cli(t, args...)
	if code != exitOK {
		t.Fatalf("markov-train failed with %d: %s", code, stderr)
	}
	return path
}

// TestMarkovTrainCounts is the counted format end to end: what the command
// says it read, what the model records, and the ranking the counts produce.
func TestMarkovTrainCounts(t *testing.T) {
	forbidNetwork(t)
	path := filepath.Join(t.TempDir(), "counted.mc")
	code, _, stderr := cli(t, "markov-train", "-input", "testdata/counts.txt",
		"-output", path, "-vocab-size", "128")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	// The counts in the fixture, summed.
	if !strings.Contains(stderr, "every line carried a count, 40474 in total") {
		t.Errorf("stderr does not report the counts it read:\n%s", stderr)
	}
	if !strings.Contains(stderr, "counts scale the transition probabilities") {
		t.Errorf("stderr does not say what the counts do:\n%s", stderr)
	}

	code, stdout, _ := cli(t, "markov-inspect", "-chain", path)
	if code != exitOK {
		t.Fatalf("markov-inspect exit %d", code)
	}
	for _, want := range []string{
		"line_counts_v1",
		"input counts scale the transition probabilities only",
		"20 with a count",
		"total weight 40474",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("markov-inspect does not report %q:\n%s", want, stdout)
		}
	}
}

// TestCountsChangeTheRanking is the point of the format. The two models are
// trained on the same word set, so a different order can only come from the
// counts.
func TestCountsChangeTheRanking(t *testing.T) {
	counted := trainCounted(t)
	plain := trainFixture(t)

	top := func(chain string) []string {
		t.Helper()
		code, stdout, stderr := cli(t, "generate", "-chain", chain, "-words", "-offline", "-limit", "5", "-quiet")
		if code != exitOK {
			t.Fatalf("generate exit %d: %s", code, stderr)
		}
		return outLines(stdout)
	}
	withCounts, without := top(counted), top(plain)
	if strings.Join(withCounts, ",") == strings.Join(without, ",") {
		t.Fatalf("the counts changed nothing; both models start %v", withCounts)
	}
	// www is 14830 of the fixture's 40474 and leads the next label by better
	// than three to two, so it comes first when the counts are read.
	if withCounts[0] != "www" {
		t.Errorf("the counted model starts with %q, want www, the most counted label", withCounts[0])
	}
}

// TestMixedCountsAreReported checks that a file where only some lines carry a
// count says so. It is accepted, because the format allows the mixture, but it
// is usually a mistake and must not pass in silence.
func TestMixedCountsAreReported(t *testing.T) {
	forbidNetwork(t)
	dir := t.TempDir()
	input := filepath.Join(dir, "mixed.txt")
	if err := os.WriteFile(input, []byte("500 www\napi\nftp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := cli(t, "markov-train", "-input", input, "-output", filepath.Join(dir, "m.mc"))
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "1 line of 3 carried a count and the rest did not") {
		t.Errorf("stderr does not report the mixture:\n%s", stderr)
	}
}

// TestReversedCountIsReported checks the common typo: the count after the
// label. The lines are skipped with a reason that names the mistake.
func TestReversedCountIsReported(t *testing.T) {
	forbidNetwork(t)
	dir := t.TempDir()
	input := filepath.Join(dir, "reversed.txt")
	if err := os.WriteFile(input, []byte("www 500\nmail 9\napi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := cli(t, "markov-train", "-input", input, "-output", filepath.Join(dir, "m.mc"))
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "skipped 2 lines: first field is not a count") {
		t.Errorf("stderr does not name the mistake:\n%s", stderr)
	}
	if !strings.Contains(stderr, "no counts in the input") {
		t.Errorf("stderr does not say the model ended up unweighted:\n%s", stderr)
	}
}

// TestStrictRejectsReversedCounts checks that -strict turns the same typo into
// a failure with no model written.
func TestStrictRejectsReversedCounts(t *testing.T) {
	forbidNetwork(t)
	dir := t.TempDir()
	input := filepath.Join(dir, "reversed.txt")
	if err := os.WriteFile(input, []byte("www 500\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "m.mc")
	code, _, stderr := cli(t, "markov-train", "-input", input, "-output", out, "-strict")
	if code != exitError {
		t.Fatalf("exit %d, want %d: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, "first field is not a count") {
		t.Errorf("stderr does not name the mistake:\n%s", stderr)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a model was written although training failed")
	}
}
