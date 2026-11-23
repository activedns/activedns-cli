package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	activedns "github.com/activedns/activedns-go"
)

// fakeAPI points the CLI's client at a test server. The client is given that
// server's own HTTP client, so the guard forbidNetwork puts on
// http.DefaultTransport stays in place for everything else.
func fakeAPI(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	original := newClient
	newClient = func() (*activedns.Client, error) {
		return activedns.NewClient("activedns-cli-test/0",
			activedns.WithToken("test-token"),
			activedns.WithBaseURL(srv.URL),
			activedns.WithHTTPClient(srv.Client()))
	}
	t.Cleanup(func() { newClient = original })
	return srv
}

// zonePage is one page the fake API serves.
type zonePage struct {
	names []string
	// count is what the API reports as the size of the whole list. Zero
	// means the pages add up to it.
	count  int
	capped bool
	// status, when set, is served instead of the page: a refusal of this
	// page rather than an answer.
	status int
}

var zoneSeen = time.Date(2026, 10, 19, 9, 30, 0, 0, time.UTC)

// zonePages serves /api/v2/zones from pages, cut at the offsets the pages
// imply, and checks that the request asked for the children of a zone.
func zonePages(t *testing.T, pages ...zonePage) http.HandlerFunc {
	t.Helper()
	total, offsets := 0, make([]int, len(pages)+1)
	for i, p := range pages {
		total += len(p.names)
		offsets[i+1] = total
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/zones" {
			t.Errorf("request to %s, want /api/v2/zones", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("by") != "children" {
			t.Errorf("by = %q, want children", q.Get("by"))
		}
		cursor, _ := strconv.Atoi(q.Get("cursor"))
		i := -1
		for n, start := range offsets[:len(pages)] {
			if start == cursor {
				i = n
				break
			}
		}
		if i < 0 {
			t.Errorf("cursor %d is not the start of a page (starts %v)", cursor, offsets[:len(pages)])
			http.Error(w, `{"error":"bad cursor"}`, http.StatusBadRequest)
			return
		}
		p := pages[i]
		if p.status != 0 {
			http.Error(w, `{"error":"cursor beyond your token's limit"}`, p.status)
			return
		}
		count := p.count
		if count == 0 {
			count = total
		}
		out := map[string]any{
			"by":          "children",
			"value":       q.Get("value"),
			"count":       map[string]any{"n": count, "capped": p.capped},
			"has_more":    i+1 < len(pages),
			"next_cursor": offsets[i+1],
		}
		zones := []map[string]any{}
		for _, name := range p.names {
			zones = append(zones, map[string]any{
				"name":       name,
				"first_seen": zoneSeen.Format(time.RFC3339),
				"last_seen":  zoneSeen.Format(time.RFC3339),
			})
		}
		out["zones"] = zones
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(out); err != nil {
			t.Error(err)
		}
	}
}

func TestZones(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, zonePages(t, zonePage{names: []string{"agid.gov.it", "pagopa.gov.it", "agenziaentrate.gov.it"}}))

	code, stdout, stderr := cli(t, "zones", "gov.it")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	// Only the delegated zones, one per line and nothing else, in the order
	// the API gave: the domain asked about is not one of its own children.
	want := []string{"agid.gov.it", "pagopa.gov.it", "agenziaentrate.gov.it"}
	if got := outLines(stdout); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("zones = %v, want %v", got, want)
	}
	// One line of status, naming the site that was asked and what came back.
	if !strings.HasPrefix(stderr, "# ActiveDNS (activedns.net): the zones gov.it delegates ... done (3 zones, ") {
		t.Errorf("stderr is not the status line: %q", stderr)
	}
	if strings.Count(stderr, "\n") != 1 {
		t.Errorf("stderr is more than one line: %q", stderr)
	}
	if strings.Contains(stderr, "page") {
		t.Errorf("one page was counted out loud: %q", stderr)
	}
}

// TestZonesNormalizesTheDomain checks that the domain is read as a name, so a
// trailing dot or upper case asks the same question.
func TestZonesNormalizesTheDomain(t *testing.T) {
	forbidNetwork(t)
	var asked string
	fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query().Get("value")
		zonePages(t, zonePage{names: []string{"agid.gov.it"}})(w, r)
	})
	if code, _, stderr := cli(t, "zones", "GOV.IT."); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if asked != "gov.it" {
		t.Errorf("the API was asked about %q, want gov.it", asked)
	}
}

func TestZonesJSON(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, zonePages(t, zonePage{names: []string{"agid.gov.it"}}))

	code, stdout, stderr := cli(t, "zones", "-json", "gov.it")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var row struct {
		Zone      string    `json:"zone"`
		FirstSeen time.Time `json:"first_seen"`
		LastSeen  time.Time `json:"last_seen"`
		Source    string    `json:"source"`
	}
	if err := json.Unmarshal([]byte(stdout), &row); err != nil {
		t.Fatalf("stdout is not one JSON record per line: %v (%q)", err, stdout)
	}
	if row.Zone != "agid.gov.it" || row.Source != "zonedb-children" {
		t.Errorf("record = %+v, want the zone marked as a delegation", row)
	}
	if !row.LastSeen.Equal(zoneSeen) {
		t.Errorf("last_seen = %s, want %s", row.LastSeen, zoneSeen)
	}
}

// TestZonesPagesAndSaysWhenItStopped checks that more than one page is
// fetched, and that -limit cutting the list short is reported with the number
// the API says there is.
func TestZonesPagesAndSaysWhenItStopped(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, zonePages(t,
		zonePage{names: []string{"a.gov.it", "b.gov.it"}, count: 10000, capped: true},
		zonePage{names: []string{"c.gov.it", "d.gov.it"}, count: 10000, capped: true},
	))

	code, stdout, stderr := cli(t, "zones", "-limit", "3", "gov.it")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got := outLines(stdout); len(got) != 3 {
		t.Fatalf("got %d zones, want the 3 asked for: %v", len(got), got)
	}
	if !strings.Contains(stderr, "done (3 zones, 2 pages, ") {
		t.Errorf("stderr does not report the pages it took: %q", stderr)
	}
	if !strings.Contains(stderr, "stopped at -limit 3 of at least 10000 known") {
		t.Errorf("stderr does not say the list was cut short: %q", stderr)
	}
}

// TestZonesTokenLimited checks the difference between the token refusing a
// later page, which keeps what was read and says so, and nothing being known.
func TestZonesTokenLimited(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, zonePages(t,
		zonePage{names: []string{"a.gov.it", "b.gov.it"}, count: 500},
		zonePage{status: http.StatusForbidden},
	))

	code, stdout, stderr := cli(t, "zones", "-limit", "100", "gov.it")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got := outLines(stdout); len(got) != 2 {
		t.Errorf("got %d zones, want the 2 from the page that was answered", len(got))
	}
	if !strings.Contains(stderr, "would not page deeper") || !strings.Contains(stderr, "ACTIVEDNS_TOKEN") {
		t.Errorf("stderr does not say why the list is short: %q", stderr)
	}
}

func TestZonesEmpty(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, zonePages(t, zonePage{}))

	code, stdout, stderr := cli(t, "zones", "example.com")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	if !strings.Contains(stderr, "done (0 zones, ") {
		t.Errorf("stderr %q does not report an empty answer as one", stderr)
	}
	if !strings.Contains(stderr, "nothing is known as delegated under example.com") {
		t.Errorf("stderr %q does not say what an empty answer means", stderr)
	}
}

func TestZonesAPIFailure(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"service unavailable"}`, http.StatusNotImplemented)
	})
	code, stdout, stderr := cli(t, "zones", "gov.it")
	if code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	if strings.Contains(stderr, "nothing is known") || strings.Contains(stderr, "done (") {
		t.Errorf("a failed lookup was reported as an answer: %q", stderr)
	}
	if !strings.Contains(stderr, "failed after") {
		t.Errorf("stderr leaves the status line unfinished: %q", stderr)
	}
}

// TestZonesQuiet checks that -q leaves standard error empty while standard
// output is unchanged, which is what makes the status line safe to have on by
// default.
func TestZonesQuiet(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, zonePages(t, zonePage{names: []string{"agid.gov.it", "pagopa.gov.it"}}))

	code, stdout, stderr := cli(t, "zones", "-q", "gov.it")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
	if got := outLines(stdout); strings.Join(got, ",") != "agid.gov.it,pagopa.gov.it" {
		t.Errorf("-q changed stdout: %v", got)
	}
}

// TestZonesQuietKeepsTheNotes checks that -q silences the reasons a list is
// short as well: they are status, and an unasked-for answer is not improved
// by half of it.
func TestZonesQuietKeepsErrors(t *testing.T) {
	forbidNetwork(t)
	fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"nope"}`, http.StatusInternalServerError)
	})
	code, _, stderr := cli(t, "zones", "-q", "gov.it")
	if code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "activedns:") {
		t.Errorf("-q silenced the error as well: %q", stderr)
	}
	if strings.Contains(stderr, "# ActiveDNS") {
		t.Errorf("-q left the status line in: %q", stderr)
	}
}

// TestZonesFromFile checks the local source, which makes no request: the same
// output from a file of known zones.
func TestZonesFromFile(t *testing.T) {
	forbidNetwork(t)
	code, stdout, stderr := cli(t, "zones", "-zones-file", "testdata/zones.txt", "-offline", "example.com")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := []string{"customer-12341.example.com", "dev.example.com", "prod.eu.example.com"}
	if got := outLines(stdout); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("zones = %v, want %v", got, want)
	}
	// Nothing was asked of activedns.net, so the status line does not say it
	// was; it names the file instead.
	if !strings.HasPrefix(stderr, "# ActiveDNS: the zones under example.com in testdata/zones.txt ... done (3 zones, ") {
		t.Errorf("stderr is not the local status line: %q", stderr)
	}
	if strings.Contains(stderr, "activedns.net") {
		t.Errorf("a local read named the site it never asked: %q", stderr)
	}
}

func TestZonesUsageErrors(t *testing.T) {
	forbidNetwork(t)
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"zones"}, "exactly one domain"},
		{[]string{"zones", "example.com", "extra"}, "exactly one domain"},
		{[]string{"zones", "not a domain"}, "character outside"},
		{[]string{"zones", "-limit", "0", "example.com"}, "-limit"},
		{[]string{"zones", "-offline", "example.com"}, "-offline"},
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
				t.Errorf("stdout = %q, want nothing", stdout)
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
	code, _, stderr := cli(t, "zones", "-zones-file", path, "-offline", "example.com")
	if code != exitError {
		t.Errorf("exit %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "badexample.com") || !strings.Contains(stderr, "not below") {
		t.Errorf("stderr %q does not report the zone outside the target", stderr)
	}
}
