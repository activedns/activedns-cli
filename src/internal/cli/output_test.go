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
