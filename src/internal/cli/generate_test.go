package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func outLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func TestGenerate(t *testing.T) {
	chain := trainFixture(t)
	code, stdout, stderr := cli(t, "generate", "-chain", chain, "-zone", "example.com", "-offline", "-limit", "25")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	got := outLines(stdout)
	if len(got) != 25 {
		t.Fatalf("got %d candidates, want 25", len(got))
	}
	// One FQDN per line, no trailing dot, no banner, nothing but results: the
	// output has to pipe straight into another tool.
	seen := map[string]bool{}
	for _, name := range got {
		if !strings.HasSuffix(name, ".example.com") {
			t.Errorf("%q is not under the target domain", name)
		}
		if strings.HasSuffix(name, ".") || strings.ContainsAny(name, " \t") {
			t.Errorf("%q is not a bare FQDN", name)
		}
		if seen[name] {
			t.Errorf("%q appears twice", name)
		}
		seen[name] = true
	}
	// The summary is on stderr, where it cannot disturb the pipe.
	if !strings.Contains(stderr, "generate: 25 candidates") {
		t.Errorf("stderr does not summarize the run: %q", stderr)
	}
}

// TestGenerateLimitSaysWhatToSet checks that hitting a resource limit leaves
// the caller able to act. Naming the cap that was reached is not enough: the
// frontier grows with the number of candidates, so the message has to carry
// the rate and what it implies for the -limit that was asked for.
func TestGenerateLimitSaysWhatToSet(t *testing.T) {
	chain := trainFixture(t)
	code, stdout, stderr := cli(t, "generate", "-chain", chain, "-zone", "example.com",
		"-offline", "-limit", "100000", "-max-frontier", "500")
	if code != exitError {
		t.Fatalf("exit %d, want %d: an incomplete result is an error", code, exitError)
	}
	// Everything printed before the stop is still a correct prefix of the
	// ranking, and still only result data.
	if len(outLines(stdout)) == 0 {
		t.Error("the run printed no candidates at all before stopping")
	}
	for _, want := range []string{
		"the frontier limit of 500 was reached",
		"the result is incomplete",
		"search states per candidate",
		"no fixed cap serves an unbounded one",
		"-limit 100000 needs about -max-frontier ",
		"-max-expanded ",
		"an estimate from one point",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr does not contain %q:\n%s", want, stderr)
		}
	}
	// The suggestion is a number a caller can pass straight back in, and it
	// has to be larger than the cap that just failed.
	suggested := 0
	if _, err := fmt.Sscanf(stderr[strings.Index(stderr, "-max-frontier "):], "-max-frontier %d", &suggested); err != nil {
		t.Fatalf("no number after -max-frontier in:\n%s", stderr)
	}
	if suggested <= 500 {
		t.Errorf("the suggested -max-frontier %d is not above the 500 that failed", suggested)
	}
	// A limit nothing could serve gets the rate and a plain statement, not a
	// flag value that would not help either.
	_, _, stderr = cli(t, "generate", "-chain", chain, "-zone", "example.com",
		"-offline", "-limit", fmt.Sprint(1<<62), "-max-frontier", "500")
	if !strings.Contains(stderr, "is past anything those rates can reach") {
		t.Errorf("an unservable -limit got no plain answer:\n%s", stderr)
	}
	if strings.Contains(stderr, "needs about -max-frontier") {
		t.Errorf("an unservable -limit still got a flag suggestion:\n%s", stderr)
	}
}

// TestGenerateMakesNoNetworkCall is the offline guarantee: the test fails on
// any attempt to build a client or to send a request.
func TestGenerateMakesNoNetworkCall(t *testing.T) {
	chain := trainFixture(t) // already installs the network guard
	cases := [][]string{
		{"generate", "-chain", chain, "-zone", "example.com", "-offline", "-limit", "10"},
		{"generate", "-chain", chain, "-zone", "example.com", "-limit", "10"},
		{"generate", "-chain", chain, "-words", "-offline", "-limit", "10"},
		{"generate", "-chain", chain, "-zone", "example.com", "-subzones",
			"-zones-file", "testdata/zones.txt", "-offline", "-limit", "10"},
		{"zones", "-zone", "example.com", "-zones-file", "testdata/zones.txt", "-offline"},
		{"markov-inspect", "-chain", chain},
	}
	for _, args := range cases {
		t.Run(strings.Join(args[:1], " ")+" "+strings.Join(args[1:], " "), func(t *testing.T) {
			if code, _, stderr := cli(t, args...); code != exitOK {
				t.Fatalf("exit %d: %s", code, stderr)
			}
		})
	}
}

func TestGenerateSubzones(t *testing.T) {
	chain := trainFixture(t)
	code, stdout, stderr := cli(t, "generate", "-chain", chain, "-zone", "example.com",
		"-subzones", "-zones-file", "testdata/zones.txt", "-offline", "-limit", "40")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	got := outLines(stdout)
	if len(got) != 40 {
		t.Fatalf("got %d candidates, want 40 in total across the anchors", len(got))
	}
	// The limit is global, and all four starting points share it.
	anchors := map[string]int{}
	for _, name := range got {
		for _, a := range []string{
			"dev.example.com", "prod.eu.example.com", "customer-12341.example.com", "example.com",
		} {
			if strings.HasSuffix(name, "."+a) {
				anchors[a]++
				break
			}
		}
	}
	if len(anchors) != 4 {
		t.Errorf("candidates came from %d of the 4 starting points: %v", len(anchors), anchors)
	}
	if !strings.Contains(stderr, "4 starting points") {
		t.Errorf("stderr does not mention the starting points: %q", stderr)
	}
}

// TestGenerateSubzonesWithoutASource checks the two cases where no anchor
// source is available. Neither may fall back to the root silently, and neither
// may present a built-in list as real.
func TestGenerateSubzonesWithoutASource(t *testing.T) {
	chain := trainFixture(t)

	// Offline and with no file: a usage error, and no network attempt.
	code, stdout, stderr := cli(t, "generate", "-chain", chain, "-zone", "example.com", "-subzones", "-offline")
	if code != exitUsage {
		t.Errorf("exit %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "-offline") {
		t.Errorf("stderr %q does not explain the conflict", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}

	// Online and with no file: the automatic lookup is not implemented, which
	// is reported as such.
	code, stdout, stderr = cli(t, "generate", "-chain", chain, "-zone", "example.com", "-subzones")
	if code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "not implemented yet") {
		t.Errorf("stderr %q does not say the lookup is unimplemented", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
}

func TestGenerateWords(t *testing.T) {
	chain := trainFixture(t)
	code, stdout, stderr := cli(t, "generate", "-chain", chain, "-words", "-offline", "-limit", "10")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	got := outLines(stdout)
	if len(got) != 10 {
		t.Fatalf("got %d labels, want 10", len(got))
	}
	for _, label := range got {
		if strings.Contains(label, ".") {
			t.Errorf("%q has a domain suffix, but -words generates relative labels", label)
		}
	}
}

func TestGenerateOutputFile(t *testing.T) {
	chain := trainFixture(t)
	out := filepath.Join(t.TempDir(), "candidates.txt")
	code, stdout, stderr := cli(t, "generate", "-chain", chain, "-zone", "example.com",
		"-offline", "-limit", "15", "-output", out)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing when -output is used", stdout)
	}
	content, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(outLines(string(content))); n != 15 {
		t.Errorf("the file holds %d candidates, want 15", n)
	}
	// Written through a temporary file and renamed, so nothing is left over.
	entries, err := os.ReadDir(filepath.Dir(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("the directory holds %d files, want only the output", len(entries))
	}
}

// TestGenerateOutputFileNotReplacedOnFailure checks that a failing run leaves
// an earlier complete file alone instead of replacing it with a partial one.
func TestGenerateOutputFileNotReplacedOnFailure(t *testing.T) {
	chain := trainFixture(t)
	out := filepath.Join(t.TempDir(), "candidates.txt")
	if err := os.WriteFile(out, []byte("already-here.example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The frontier limit stops the run part way through.
	code, _, stderr := cli(t, "generate", "-chain", chain, "-zone", "example.com",
		"-offline", "-limit", "10000", "-max-frontier", "20", "-output", out)
	if code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "incomplete") {
		t.Errorf("stderr %q does not say the result is incomplete", stderr)
	}
	content, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "already-here.example.com\n" {
		t.Errorf("the earlier file was replaced: %q", content)
	}
}

func TestGenerateJSON(t *testing.T) {
	chain := trainFixture(t)
	code, stdout, stderr := cli(t, "generate", "-chain", chain, "-zone", "example.com",
		"-offline", "-limit", "3", "-json")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	got := outLines(stdout)
	if len(got) != 3 {
		t.Fatalf("got %d records, want 3", len(got))
	}
	for _, line := range got {
		var rec struct {
			Hostname string  `json:"hostname"`
			Anchor   string  `json:"anchor"`
			Cost     float64 `json:"cost"`
			ModelID  string  `json:"model_id"`
			RankMode string  `json:"rank_mode"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		if rec.Hostname == "" || rec.Anchor != "example.com" || rec.Cost <= 0 ||
			!strings.HasPrefix(rec.ModelID, "sha256:") || rec.RankMode != "best_path" {
			t.Errorf("incomplete record: %+v", rec)
		}
	}
	// The score is reported as a cost, never as a probability of existing.
	for _, forbidden := range []string{"existence_probability", "confidence", "probability"} {
		if strings.Contains(stdout, forbidden) {
			t.Errorf("the JSON output contains %q", forbidden)
		}
	}
}

func TestGenerateExclude(t *testing.T) {
	chain := trainFixture(t)
	_, stdout, _ := cli(t, "generate", "-chain", chain, "-zone", "example.com", "-offline", "-limit", "5")
	full := outLines(stdout)
	if len(full) != 5 {
		t.Fatalf("got %d candidates, want 5", len(full))
	}

	// The excluded names are normalized the same way a candidate is, so a
	// different case and a trailing dot still match.
	exclude := filepath.Join(t.TempDir(), "known.txt")
	content := "# already known\n" + strings.ToUpper(full[0]) + ".\n" + full[1] + "\n"
	if err := os.WriteFile(exclude, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := cli(t, "generate", "-chain", chain, "-zone", "example.com",
		"-offline", "-limit", "5", "-exclude", exclude)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	got := outLines(stdout)
	// Filtered names do not count against the limit, so the budget is full.
	if len(got) != 5 {
		t.Errorf("got %d candidates, want 5: an excluded name must not use up the budget", len(got))
	}
	for _, name := range full[:2] {
		if slices.Contains(got, name) {
			t.Errorf("%q was excluded but still printed", name)
		}
	}
	if !strings.Contains(stderr, "2 candidates left out by -exclude") {
		t.Errorf("stderr does not report the exclusions: %q", stderr)
	}
}

func TestGenerateDeterministic(t *testing.T) {
	chain := trainFixture(t)
	args := []string{"generate", "-chain", chain, "-zone", "example.com", "-offline", "-limit", "100"}
	_, first, _ := cli(t, args...)
	for i := 0; i < 3; i++ {
		if _, again, _ := cli(t, args...); again != first {
			t.Fatal("two identical runs produced different output")
		}
	}
}

func TestGenerateUsageErrors(t *testing.T) {
	chain := trainFixture(t)
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"generate"}, "needs -chain"},
		{[]string{"generate", "-chain", chain}, "needs -zone"},
		{[]string{"generate", "-chain", chain, "-words", "-zone", "example.com"}, "-words"},
		{[]string{"generate", "-chain", chain, "-words", "-subzones"}, "-words"},
		{[]string{"generate", "-chain", chain, "-zone", "example.com", "-zones-file", "x"}, "-subzones"},
		{[]string{"generate", "-chain", chain, "-zone", "example.com", "-limit", "0"}, "-limit"},
		{[]string{"generate", "-chain", chain, "-zone", "not a domain"}, "-zone"},
		{[]string{"generate", "-chain", chain, "-zone", "192.0.2.1"}, "-zone"},
		{[]string{"generate", "-chain", chain, "-zone", "example.com", "extra"}, "no arguments"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			code, stdout, stderr := cli(t, tt.args...)
			if code != exitUsage {
				t.Errorf("exit %d, want %d (stderr: %s)", code, exitUsage, stderr)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Errorf("stderr %q does not mention %q", stderr, tt.want)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing on a usage error", stdout)
			}
		})
	}
}

// TestGenerateFlagsComeAfterTheCommand checks the form the plan asks for: the
// target is a flag, so flags and the target can be given in any order without
// running into the flag package's rule about interspersed arguments.
func TestGenerateFlagsComeAfterTheCommand(t *testing.T) {
	chain := trainFixture(t)
	orders := [][]string{
		{"generate", "-chain", chain, "-zone", "example.com", "-offline", "-limit", "5"},
		{"generate", "-zone", "example.com", "-chain", chain, "-limit", "5", "-offline"},
		{"generate", "-offline", "-limit", "5", "-zone", "example.com", "-chain", chain},
	}
	var first string
	for i, args := range orders {
		code, stdout, stderr := cli(t, args...)
		if code != exitOK {
			t.Fatalf("order %d: exit %d: %s", i, code, stderr)
		}
		if i == 0 {
			first = stdout
		} else if stdout != first {
			t.Errorf("order %d gave different output", i)
		}
	}
}

func TestGenerateMissingModel(t *testing.T) {
	code, stdout, stderr := cli(t, "generate", "-chain", "no-such-model.mc", "-zone", "example.com", "-offline")
	if code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "no-such-model.mc") {
		t.Errorf("stderr %q does not name the missing file", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
}

func TestZones(t *testing.T) {
	forbidNetwork(t)
	code, stdout, stderr := cli(t, "zones", "-zone", "example.com", "-zones-file", "testdata/zones.txt", "-offline")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	got := outLines(stdout)
	want := []string{
		"example.com", "customer-12341.example.com", "dev.example.com", "prod.eu.example.com",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("zones = %v, want %v", got, want)
	}
	// The source of each name is reported, so a known zone is never confused
	// with the target itself.
	if !strings.Contains(stderr, "zone-file 3") || !strings.Contains(stderr, "target 1") {
		t.Errorf("stderr does not report the sources: %q", stderr)
	}
}

func TestZonesWithoutASource(t *testing.T) {
	forbidNetwork(t)
	// Offline with no local file is a usage error.
	if code, _, stderr := cli(t, "zones", "-zone", "example.com", "-offline"); code != exitUsage {
		t.Errorf("exit %d, want %d (stderr: %s)", code, exitUsage, stderr)
	}
	// Online with no local file says the provider is not implemented, rather
	// than returning a built-in list as though it were real.
	code, stdout, stderr := cli(t, "zones", "-zone", "example.com")
	if code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "not implemented yet") {
		t.Errorf("stderr %q does not say the lookup is unimplemented", stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want no zones at all", stdout)
	}
}

func TestZonesUsageErrors(t *testing.T) {
	forbidNetwork(t)
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"zones"}, "needs -zone"},
		{[]string{"zones", "-zone", "example.com", "extra"}, "no arguments"},
		{[]string{"zones", "-zone", "not a domain"}, "-zone"},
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

func TestZonesRejectsBadZoneFile(t *testing.T) {
	forbidNetwork(t)
	path := filepath.Join(t.TempDir(), "zones.txt")
	if err := os.WriteFile(path, []byte("dev.example.com\nbadexample.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := cli(t, "zones", "-zone", "example.com", "-zones-file", path, "-offline")
	if code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "badexample.com") || !strings.Contains(stderr, "not below") {
		t.Errorf("stderr %q does not report the zone outside the target", stderr)
	}
}

// brokenWriter stands in for a pipe whose reader has gone away, as with
// 'activedns generate ... | head'.
type brokenWriter struct{ written int }

func (w *brokenWriter) Write(p []byte) (int, error) {
	if w.written > 64 {
		return 0, syscall.EPIPE
	}
	w.written += len(p)
	return len(p), nil
}

// TestGenerateClosedPipe checks that a reader closing the pipe ends the run
// quietly: exit 0, no error message and no stack trace.
func TestGenerateClosedPipe(t *testing.T) {
	chain := trainFixture(t)
	var stderr bytes.Buffer
	code := Run(context.Background(),
		[]string{"generate", "-chain", chain, "-zone", "example.com", "-offline", "-limit", "10000"},
		&brokenWriter{}, &stderr)
	if code != exitOK {
		t.Errorf("exit %d, want %d: a closed pipe is an ordinary end to the run", code, exitOK)
	}
	if strings.Contains(stderr.String(), "activedns:") || strings.Contains(stderr.String(), "goroutine") {
		t.Errorf("a closed pipe produced noise on stderr: %q", stderr.String())
	}
}

func TestIsBrokenPipe(t *testing.T) {
	if !isBrokenPipe(fmt.Errorf("writing: %w", syscall.EPIPE)) {
		t.Error("a wrapped EPIPE was not recognized")
	}
	if isBrokenPipe(errors.New("a disk error")) {
		t.Error("an ordinary error was treated as a closed pipe")
	}
}
