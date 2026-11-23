package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	activedns "github.com/activedns/activedns-go"
)

func runQuery(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("query", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: activedns query [options] <query>")
		fs.PrintDefaults()
	}
	var out output
	out.register(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := out.check(fs); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return usageError{"query takes exactly one query"}
	}
	out.query = fs.Arg(0)
	if out.quiet {
		stderr = io.Discard
	}

	client, err := newClient()
	if err != nil {
		return err
	}
	h := startHeader(stdout, stderr, out.quiet, "querying %s", fs.Arg(0))
	// Until the first page arrives there is nothing to count, and the line
	// says only that the wait is on the API. It ends before any record is
	// printed: the printing draws its own frames.
	ph := h.waiting()
	page, err := client.Query(ctx, fs.Arg(0), pageSize(out.limit)...)
	ph.end()
	n, pages, err := out.print(ctx, client, page, err, stdout, h)
	h.end(n, "record", pages, err)
	return err
}

func runCombined(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("combined", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: activedns combined -domain <domain> [-ip <network>] [-asn <number>] [options]")
		fs.PrintDefaults()
	}
	var q activedns.Combined
	fs.StringVar(&q.Domain, "domain", "", "domain or wildcard, e.g. '*.example.com'")
	fs.StringVar(&q.IP, "ip", "", "address or network, e.g. 192.0.2.0/24")
	fs.IntVar(&q.ASN, "asn", 0, "AS number")
	var out output
	out.register(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := out.check(fs); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return usageError{"combined takes no arguments, only options"}
	}
	out.query = q.Domain
	if out.quiet {
		stderr = io.Discard
	}

	client, err := newClient()
	if err != nil {
		return err
	}
	h := startHeader(stdout, stderr, out.quiet, "querying %s", describeCombined(q))
	ph := h.waiting()
	page, err := client.QueryCombined(ctx, q, pageSize(out.limit)...)
	ph.end()
	n, pages, err := out.print(ctx, client, page, err, stdout, h)
	h.end(n, "record", pages, err)
	return err
}

// describeCombined names a combined query for the status line: the parts that
// were given, in the order they are matched.
func describeCombined(q activedns.Combined) string {
	var parts []string
	if q.Domain != "" {
		parts = append(parts, q.Domain)
	}
	if q.IP != "" {
		parts = append(parts, "in "+q.IP)
	}
	if q.ASN != 0 {
		parts = append(parts, fmt.Sprintf("in AS%d", q.ASN))
	}
	return strings.Join(parts, " ")
}

func pageSize(limit int) []activedns.QueryOption {
	if limit > 0 && limit < 100 {
		return []activedns.QueryOption{activedns.WithPageSize(limit)}
	}
	return nil
}
