//go:build e2e

// End-to-end tests against the live API, with the CLI's public token. They
// send about ten requests and are left out of plain 'go test':
//
//	go test -tags e2e -run E2E -count=1 ./...
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	activedns "github.com/activedns/activedns-go"
)

// run runs the CLI with the public token and returns its exit code and output.
func run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	t.Setenv("ACTIVEDNS_TOKEN", "")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var out, errOut bytes.Buffer
	code = Run(ctx, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// lines runs a search that must succeed and returns its output lines.
func lines(t *testing.T, args ...string) []string {
	t.Helper()
	code, stdout, stderr := run(t, args...)
	if code != exitOK {
		t.Fatalf("%v: exit code %d, stderr: %s", args, code, stderr)
	}
	ls := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(ls) == 0 || ls[0] == "" {
		t.Fatalf("%v: no records", args)
	}
	return ls
}

// checkLine checks one line of the default format: domain ip as time.
func checkLine(t *testing.T, line string) (domain string, ip netip.Addr) {
	t.Helper()
	f := strings.Split(line, " ")
	if len(f) != 4 {
		t.Fatalf("line %q: %d fields, want 4", line, len(f))
	}
	ip, err := netip.ParseAddr(f[1])
	if err != nil {
		t.Errorf("line %q: ip: %v", line, err)
	}
	if _, err := strconv.Atoi(f[2]); err != nil && f[2] != "-" {
		t.Errorf("line %q: as %q is neither a number nor -", line, f[2])
	}
	if _, err := time.Parse(time.RFC3339, f[3]); err != nil {
		t.Errorf("line %q: time: %v", line, err)
	}
	return f[0], ip
}

func TestE2EQueryDomain(t *testing.T) {
	for _, line := range lines(t, "query", "-limit", "5", "example.com") {
		if domain, _ := checkLine(t, line); domain != "example.com" {
			t.Errorf("line %q: domain %q, want example.com", line, domain)
		}
	}
}

func TestE2EQueryWildcard(t *testing.T) {
	for _, line := range lines(t, "query", "-limit", "20", "*.example.com") {
		if domain, _ := checkLine(t, line); domain != "example.com" && !strings.HasSuffix(domain, ".example.com") {
			t.Errorf("line %q: domain %q is not under example.com", line, domain)
		}
	}
}

func TestE2EQueryNetworkPaging(t *testing.T) {
	// 150 records take two pages of 100: the second comes from Next
	network := netip.MustParsePrefix("104.20.23.0/24")
	ls := lines(t, "query", "-limit", "150", network.String())
	if len(ls) != 150 {
		t.Errorf("got %d records, want 150", len(ls))
	}
	for _, line := range ls {
		if _, ip := checkLine(t, line); !network.Contains(ip) {
			t.Errorf("line %q: %s is not in %s", line, ip, network)
		}
	}
}

func TestE2EFormatAndSep(t *testing.T) {
	for _, line := range lines(t, "query", "-limit", "5", "-format", "ip,domain", "-sep", ";", "example.com") {
		f := strings.Split(line, ";")
		if len(f) != 2 {
			t.Fatalf("line %q: %d fields, want 2", line, len(f))
		}
		if _, err := netip.ParseAddr(f[0]); err != nil {
			t.Errorf("line %q: first field: %v", line, err)
		}
		if f[1] != "example.com" {
			t.Errorf("line %q: domain %q, want example.com", line, f[1])
		}
	}
}

func TestE2EJSON(t *testing.T) {
	ls := lines(t, "query", "-limit", "5", "-json", "example.com")
	if len(ls) > 5 {
		t.Errorf("got %d records, want at most 5", len(ls))
	}
	for _, line := range ls {
		var r activedns.Record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		if r.Domain != "example.com" || r.IPAddress == "" || r.Observed.IsZero() {
			t.Errorf("line %q: incomplete record %+v", line, r)
		}
	}
}

// TestE2EZones checks the zone lookup against the live zone database: every
// name it prints is a zone below the domain asked about, and the domain itself
// is not among them.
func TestE2EZones(t *testing.T) {
	ls := lines(t, "zones", "gov.it")
	for _, line := range ls {
		if line == "gov.it" {
			t.Error("the domain asked about was listed as one of its own children")
		}
		if !strings.HasSuffix(line, ".gov.it") {
			t.Errorf("zone %q is not below gov.it", line)
		}
		if strings.ContainsAny(line, " \t") {
			t.Errorf("zone %q: stdout carries something besides the name", line)
		}
	}
	// A delegation has a first and a last sighting.
	for _, line := range lines(t, "zones", "-json", "-limit", "5", "gov.it") {
		var row struct {
			Zone     string    `json:"zone"`
			LastSeen time.Time `json:"last_seen"`
			Source   string    `json:"source"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		if row.Zone == "" || row.LastSeen.IsZero() || row.Source != "zonedb-children" {
			t.Errorf("line %q: incomplete record %+v", line, row)
		}
	}
}

// TestE2EZonesPaging checks that more than one page is fetched, on a zone with
// more children than a page holds, and that -limit is what stops it.
func TestE2EZonesPaging(t *testing.T) {
	ls := lines(t, "zones", "-limit", "150", "it")
	if len(ls) != 150 {
		t.Errorf("got %d zones, want 150 from two pages", len(ls))
	}
	seen := make(map[string]bool, len(ls))
	for _, line := range ls {
		if seen[line] {
			t.Errorf("zone %q was printed twice", line)
		}
		seen[line] = true
	}
}

// The public token may not make these queries: the API's refusal must reach
// the user as an error, not as an empty result.
func TestE2ERefused(t *testing.T) {
	for _, args := range [][]string{
		{"query", "AS13335"},
		{"combined", "-domain", "*.example.com", "-asn", "13335"},
	} {
		code, stdout, stderr := run(t, args...)
		if code != exitError || !strings.Contains(stderr, "403") || stdout != "" {
			t.Errorf("%v: exit code %d, stdout %q, stderr %q; want exit code %d and a 403",
				args, code, stdout, stderr, exitError)
		}
	}
}
