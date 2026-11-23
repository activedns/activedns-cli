package cli

import (
	"bytes"
	"context"
	"flag"
	"strings"
	"testing"
	"time"

	activedns "github.com/activedns/activedns-go"
)

func TestOutputFormat(t *testing.T) {
	page := &activedns.Page{Records: []activedns.Record{
		{Domain: "example.com", IPAddress: "192.0.2.1", ASN: 64496, Observed: time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)},
		{Domain: "www.example.com", IPAddress: "2001:db8::1", Observed: time.Date(2026, 9, 20, 8, 30, 0, 0, time.UTC)},
	}}
	tests := []struct {
		args []string
		want string
	}{
		{nil, "example.com 192.0.2.1 64496 2026-09-21T12:00:00Z\n" +
			"www.example.com 2001:db8::1 - 2026-09-20T08:30:00Z\n"},
		{[]string{"-format", "ip,domain"}, "192.0.2.1 example.com\n2001:db8::1 www.example.com\n"},
		{[]string{"-format", "domain, as", "-sep", "\t"}, "example.com\t64496\nwww.example.com\t-\n"},
		{[]string{"-format", "domain", "-limit", "1"}, "example.com\n"},
		{[]string{"-json", "-limit", "1"}, `{"id":0,"ip_address":"192.0.2.1","domain":"example.com","observed":"2026-09-21T12:00:00Z","first_seen":"0001-01-01T00:00:00Z","ip_version":0,"asn":64496}` + "\n"},
	}
	for _, tt := range tests {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		var out output
		out.register(fs)
		if err := fs.Parse(tt.args); err != nil {
			t.Fatal(err)
		}
		if err := out.check(fs); err != nil {
			t.Fatalf("%v: %v", tt.args, err)
		}
		var buf bytes.Buffer
		n, pages, err := out.print(context.Background(), nil, page, nil, &buf, nil)
		if err != nil {
			t.Fatalf("%v: %v", tt.args, err)
		}
		if buf.String() != tt.want {
			t.Errorf("%v:\n got %q\nwant %q", tt.args, buf.String(), tt.want)
		}
		// The counts are what the status line reports: records printed, and
		// the one page they came from.
		if want := strings.Count(tt.want, "\n"); n != want {
			t.Errorf("%v: printed %d records, want %d", tt.args, n, want)
		}
		if pages != 1 {
			t.Errorf("%v: %d pages, want 1", tt.args, pages)
		}
	}
}

// A record is held by the name that owns the address, so a wildcard answered
// through a CNAME used to print the host the chain ends at and never the name
// asked for. "domain" is the name that matched; the owner is "cname_target".
func TestOutputAliasColumns(t *testing.T) {
	aliased := activedns.Record{
		Domain:    "mps-mde-prd-weu-4-service-tag.westeurope.cloudapp.azure.com",
		IPAddress: "72.145.163.250",
		ASN:       8075,
		Observed:  time.Date(2026, 11, 19, 10, 50, 55, 0, time.UTC),
		Aliases: []activedns.Alias{
			{Name: "api-eu.security.microsoft.com", Chain: []string{
				"wdatpapi-eu-prd.trafficmanager.net",
				"mps-mde-prd-weu-4-service-tag.westeurope.cloudapp.azure.com"}},
			{Name: "api-eu.securitycenter.microsoft.com"},
		},
	}
	// The owner is itself under the wildcard, so it is not relabelled.
	owner := activedns.Record{
		Domain:    "www.microsoft.com",
		IPAddress: "192.0.2.7",
		Observed:  time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC),
		Aliases:   []activedns.Alias{{Name: "m.microsoft.com"}},
	}
	// An address search carries no aliases, only the names pointing at it.
	reverse := activedns.Record{
		Domain:    "edge.example.net",
		IPAddress: "192.0.2.9",
		Observed:  time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC),
		KnownAs:   []activedns.Alias{{Name: "a.example.com"}, {Name: "b.example.com"}},
	}
	tests := []struct {
		name    string
		query   string
		records []activedns.Record
		args    []string
		want    string
	}{
		{"wildcard names the alias, not the owner", "*.microsoft.com",
			[]activedns.Record{aliased}, []string{"-format", "domain"},
			"api-eu.security.microsoft.com\n"},
		{"the owner stays in cname_target", "*.microsoft.com",
			[]activedns.Record{aliased}, []string{"-format", "domain,cname_target"},
			"api-eu.security.microsoft.com mps-mde-prd-weu-4-service-tag.westeurope.cloudapp.azure.com\n"},
		{"an owner under the wildcard is left alone", "*.microsoft.com",
			[]activedns.Record{owner}, []string{"-format", "domain,cname_target"},
			"www.microsoft.com -\n"},
		{"an exact name is the alias it was reached by", "api-eu.security.microsoft.com",
			[]activedns.Record{aliased}, []string{"-format", "domain"},
			"api-eu.security.microsoft.com\n"},
		{"every matching alias has its chain", "*.microsoft.com",
			[]activedns.Record{aliased}, []string{"-format", "chain"},
			"api-eu.security.microsoft.com>wdatpapi-eu-prd.trafficmanager.net>" +
				"mps-mde-prd-weu-4-service-tag.westeurope.cloudapp.azure.com|" +
				"api-eu.securitycenter.microsoft.com>" +
				"mps-mde-prd-weu-4-service-tag.westeurope.cloudapp.azure.com\n"},
		{"an address search keeps its owner and lists known_as", "192.0.2.9",
			[]activedns.Record{reverse}, []string{"-format", "domain,known_as,chain"},
			"edge.example.net a.example.com,b.example.com -\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			var out output
			out.register(fs)
			if err := fs.Parse(tt.args); err != nil {
				t.Fatal(err)
			}
			if err := out.check(fs); err != nil {
				t.Fatal(err)
			}
			out.query = tt.query
			var buf bytes.Buffer
			page := &activedns.Page{Records: tt.records}
			if _, _, err := out.print(context.Background(), nil, page, nil, &buf, nil); err != nil {
				t.Fatal(err)
			}
			if buf.String() != tt.want {
				t.Errorf("\n got %q\nwant %q", buf.String(), tt.want)
			}
		})
	}
}
