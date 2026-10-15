package cli

import (
	"context"
	"flag"
	"fmt"
	"io"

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

	client, err := newClient()
	if err != nil {
		return err
	}
	page, err := client.Query(ctx, fs.Arg(0), pageSize(out.limit)...)
	return out.print(ctx, client, page, err, stdout)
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

	client, err := newClient()
	if err != nil {
		return err
	}
	page, err := client.QueryCombined(ctx, q, pageSize(out.limit)...)
	return out.print(ctx, client, page, err, stdout)
}

func pageSize(limit int) []activedns.QueryOption {
	if limit > 0 && limit < 100 {
		return []activedns.QueryOption{activedns.WithPageSize(limit)}
	}
	return nil
}
