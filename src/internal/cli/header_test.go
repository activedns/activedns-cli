package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	activedns "github.com/activedns/activedns-go"
)

// recordPages serves /api/v2/query with n records per page, for as many pages
// as the counts list, so the status line's page count can be checked.
func recordPages(t *testing.T, perPage ...int) http.HandlerFunc {
	t.Helper()
	total, offsets := 0, make([]int, len(perPage)+1)
	for i, n := range perPage {
		total += n
		offsets[i+1] = total
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/query" {
			t.Errorf("request to %s, want /api/v2/query", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		cursor, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
		i := -1
		for n, start := range offsets[:len(perPage)] {
			if start == cursor {
				i = n
				break
			}
		}
		if i < 0 {
			t.Errorf("cursor %d is not the start of a page (starts %v)", cursor, offsets[:len(perPage)])
			http.Error(w, `{"error":"bad cursor"}`, http.StatusBadRequest)
			return
		}
		records := []map[string]any{}
		for k := 0; k < perPage[i]; k++ {
			records = append(records, map[string]any{
				"id":         offsets[i] + k + 1,
				"domain":     fmt.Sprintf("host%d.example.com", offsets[i]+k),
				"ip_address": fmt.Sprintf("192.0.2.%d", (offsets[i]+k)%256),
				"observed":   time.Date(2026, 10, 19, 9, 0, 0, 0, time.UTC).Format(time.RFC3339),
				"ip_version": 4,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"records":     records,
			"count":       total,
			"has_more":    i+1 < len(perPage),
			"next_cursor": offsets[i+1],
			"query":       r.URL.Query().Get("query"),
			"query_type":  "wildcard_domain",
		}); err != nil {
			t.Error(err)
		}
	}
}

// endsWithTime matches the time at the end of a status line, in any of its units.
var endsWithTime = regexp.MustCompile(`(<1 ms|\d+ ms|\d+\.\d s|\d+m\d\ds)\)\n$`)

func TestQueryHeader(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, recordPages(t, 3))

	code, stdout, stderr := cli(t, "query", "*.example.com")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if len(outLines(stdout)) != 3 {
		t.Fatalf("stdout = %q, want 3 records", stdout)
	}
	const want = "# ActiveDNS (activedns.net): querying *.example.com ... done (3 records, "
	if !strings.HasPrefix(stderr, want) {
		t.Errorf("stderr = %q, want it to start %q", stderr, want)
	}
	if !endsWithTime.MatchString(stderr) {
		t.Errorf("stderr = %q, want it to end with a time", stderr)
	}
	if strings.Count(stderr, "\n") != 1 {
		t.Errorf("stderr = %q, want a single line", stderr)
	}
}

// TestQueryHeaderPages checks that the pages are counted in the header when
// there was more than one, and not mentioned when there was not.
func TestQueryHeaderPages(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, recordPages(t, 100, 100, 37))

	code, stdout, stderr := cli(t, "query", "-limit", "300", "*.example.com")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if n := len(outLines(stdout)); n != 237 {
		t.Fatalf("got %d records, want 237", n)
	}
	if !strings.Contains(stderr, "done (237 records, 3 pages, ") {
		t.Errorf("stderr = %q, want the record and page counts", stderr)
	}
}

// TestQueryHeaderStopsAtTheLimit checks that the header counts what was
// printed, not what the first page held or what the API says matches.
func TestQueryHeaderStopsAtTheLimit(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, recordPages(t, 100, 100))

	code, stdout, stderr := cli(t, "query", "-limit", "120", "*.example.com")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if n := len(outLines(stdout)); n != 120 {
		t.Fatalf("got %d records, want 120", n)
	}
	if !strings.Contains(stderr, "done (120 records, 2 pages, ") {
		t.Errorf("stderr = %q, want 120 records over 2 pages", stderr)
	}
}

func TestQueryHeaderFailure(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
	})
	code, stdout, stderr := cli(t, "query", "AS64496")
	if code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	// The line is closed before the error, and a refusal is never "done".
	if !strings.Contains(stderr, "... failed after ") {
		t.Errorf("stderr = %q, want the status line closed as a failure", stderr)
	}
	if strings.Contains(stderr, "done (") {
		t.Errorf("stderr = %q reports a failure as an answer", stderr)
	}
	if !strings.Contains(stderr, "403") {
		t.Errorf("stderr = %q does not carry the error", stderr)
	}
}

func TestQueryQuiet(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, recordPages(t, 3))

	code, stdout, stderr := cli(t, "query", "-q", "*.example.com")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
	if len(outLines(stdout)) != 3 {
		t.Errorf("-q changed stdout: %q", stdout)
	}
}

// TestQuietLeavesStdoutAlone is the property that matters for a pipe: -q
// removes status and nothing else.
func TestQuietLeavesStdoutAlone(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, recordPages(t, 5))
	_, loud, _ := cli(t, "query", "*.example.com")
	fakeAPI(t, recordPages(t, 5))
	_, quiet, _ := cli(t, "query", "-q", "*.example.com")
	if loud != quiet {
		t.Errorf("-q changed the result:\n%q\n%q", loud, quiet)
	}
}

func TestCombinedHeader(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, recordPages(t, 2))

	code, _, stderr := cli(t, "combined", "-domain", "*.example.com", "-asn", "64496")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	const want = "# ActiveDNS (activedns.net): querying *.example.com in AS64496 ... done (2 records, "
	if !strings.HasPrefix(stderr, want) {
		t.Errorf("stderr = %q, want it to start %q", stderr, want)
	}
}

func TestDescribeCombined(t *testing.T) {
	tests := []struct {
		domain, ip string
		asn        int
		want       string
	}{
		{domain: "*.example.com", want: "*.example.com"},
		{domain: "*.example.com", asn: 64496, want: "*.example.com in AS64496"},
		{domain: "*.example.com", ip: "192.0.2.0/24", want: "*.example.com in 192.0.2.0/24"},
		{ip: "192.0.2.0/24", asn: 64496, want: "in 192.0.2.0/24 in AS64496"},
	}
	for _, tt := range tests {
		got := describeCombined(activedns.Combined{Domain: tt.domain, IP: tt.ip, ASN: tt.asn})
		if got != tt.want {
			t.Errorf("describeCombined = %q, want %q", got, tt.want)
		}
	}
}

func TestDescribeCount(t *testing.T) {
	tests := []struct {
		n     int
		noun  string
		pages int
		want  string
	}{
		{n: 0, noun: "record", want: "0 records"},
		{n: 1, noun: "record", pages: 1, want: "1 record"},
		{n: 37, noun: "record", pages: 1, want: "37 records"},
		{n: 237, noun: "record", pages: 3, want: "237 records, 3 pages"},
		{n: 20, noun: "zone", pages: 1, want: "20 zones"},
	}
	for _, tt := range tests {
		if got := describe(tt.n, tt.noun, tt.pages); got != tt.want {
			t.Errorf("describe(%d, %q, %d) = %q, want %q", tt.n, tt.noun, tt.pages, got, tt.want)
		}
	}
}

func TestSince(t *testing.T) {
	now := time.Now()
	tests := []struct {
		ago  time.Duration
		want string
	}{
		{ago: 100 * time.Microsecond, want: "<1 ms"},
		{ago: 18 * time.Millisecond, want: "18 ms"},
		{ago: 1400 * time.Millisecond, want: "1.4 s"},
		{ago: 65 * time.Second, want: "1m05s"},
	}
	for _, tt := range tests {
		// since measures from a point in the past, so the time it reports is
		// at least tt.ago and the unit is what is under test.
		if got := since(now.Add(-tt.ago)); got != tt.want {
			t.Errorf("since(%s ago) = %q, want %q", tt.ago, got, tt.want)
		}
	}
}

// TestQuietOnEveryCommand checks that -q is accepted everywhere, so that a
// script need not know which command writes status.
func TestQuietOnEveryCommand(t *testing.T) {
	chain := trainFixture(t)
	words := "testdata/words.txt"
	for _, args := range [][]string{
		{"markov-train", "-input", words, "-output", filepath.Join(t.TempDir(), "q.mc"), "-q"},
		{"markov-inspect", "-chain", chain, "-q"},
		{"generate", "-chain", chain, "-zone", "example.com", "-offline", "-limit", "5", "-q"},
		{"generate", "-chain", chain, "-words", "-offline", "-limit", "5", "-q"},
		{"zones", "-zones-file", "testdata/zones.txt", "-offline", "-q", "example.com"},
	} {
		t.Run(args[0]+" "+strings.Join(args[1:], " "), func(t *testing.T) {
			code, _, stderr := cli(t, args...)
			if code != exitOK {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if stderr != "" {
				t.Errorf("-q left %q on standard error", stderr)
			}
		})
	}
}
