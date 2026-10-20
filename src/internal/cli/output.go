package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	activedns "github.com/activedns/activedns-go"
)

// fields are the columns -format can name, and how each is written.
// An unknown value is written as "-", so every line has the same number of
// columns.
var fields = map[string]func(activedns.Record) string{
	"domain": func(r activedns.Record) string { return r.Domain },
	"ip":     func(r activedns.Record) string { return r.IPAddress },
	"as": func(r activedns.Record) string {
		if r.ASN == 0 {
			return "-"
		}
		return strconv.Itoa(r.ASN)
	},
	"time": func(r activedns.Record) string { return r.Observed.UTC().Format(time.RFC3339) },
}

const fieldNames = "domain, ip, as, time"

// output holds the flags shared by the search commands.
type output struct {
	limit   int
	json    bool
	format  string
	sep     string
	quiet   bool
	columns []func(activedns.Record) string
}

func (o *output) register(fs *flag.FlagSet) {
	fs.IntVar(&o.limit, "limit", 100, "stop after this many records; further pages are fetched as needed (0: no limit)")
	fs.BoolVar(&o.json, "json", false, "print records as JSON, one per line")
	fs.StringVar(&o.format, "format", "domain,ip,as,time", "comma-separated fields to print: "+fieldNames)
	fs.StringVar(&o.sep, "sep", " ", "separator between the fields of -format")
	fs.BoolVar(&o.quiet, "q", false, "leave the status line off standard error")
}

// check validates the output flags after fs is parsed.
func (o *output) check(fs *flag.FlagSet) error {
	if o.json {
		var conflict string
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "format" || f.Name == "sep" {
				conflict = f.Name
			}
		})
		if conflict != "" {
			return usageError{"-json and -" + conflict + " cannot be used together"}
		}
		return nil
	}
	o.columns = nil
	for _, name := range strings.Split(o.format, ",") {
		field, ok := fields[strings.TrimSpace(name)]
		if !ok {
			return usageError{fmt.Sprintf("-format: unknown field %q (fields: %s)", name, fieldNames)}
		}
		o.columns = append(o.columns, field)
	}
	return nil
}

// print writes the records of page and of the pages after it, until the
// limit is reached or there are no more. It returns how many records it
// printed and how many pages that took, for the status line: both counts are
// what happened, including when the run ended early.
//
// h is the status line, which is told how far along the printing is so that a
// terminal can show it. It may be nil.
func (o *output) print(ctx context.Context, client *activedns.Client, page *activedns.Page, err error, w io.Writer, h *header) (int, int, error) {
	bw := bufio.NewWriter(h.guard(w))
	defer bw.Flush()
	enc := json.NewEncoder(bw)
	values := make([]string, len(o.columns))

	printed, pages := 0, 0
	for err == nil {
		pages++
		total, approx := o.expected(page)
		for _, r := range page.Records {
			if o.limit > 0 && printed >= o.limit {
				return printed, pages, nil
			}
			if o.json {
				if err := enc.Encode(r); err != nil {
					return printed, pages, err
				}
			} else {
				for i, column := range o.columns {
					values[i] = column(r)
				}
				if _, err := fmt.Fprintln(bw, strings.Join(values, o.sep)); err != nil {
					return printed, pages, err
				}
			}
			printed++
		}
		if !page.HasMore || (o.limit > 0 && printed >= o.limit) {
			return printed, pages, nil
		}
		// show what we have before waiting for the next page
		if err := bw.Flush(); err != nil {
			return printed, pages, err
		}
		// A frame belongs here and nowhere else in this loop: the records
		// have just been flushed, so the cursor is at the start of a line,
		// which is the only place a live line may be drawn when the records
		// go to the same terminal. A page is also the only unit this loop
		// learns anything new in.
		h.step(progress{n: printed, noun: "record", total: total, approx: approx, pages: pages})
		page, err = client.Next(ctx, page)
	}
	if errors.Is(err, activedns.ErrNoMore) {
		return printed, pages, nil
	}
	return printed, pages, err
}

// expected is how many records this run will print if nothing stops it, for
// the progress meter: the smaller of what the query matches and what -limit
// allows. The API count can be an estimate or a lower bound, and approx says
// so; without a count and without a limit there is no total and the live line
// shows a spinner instead of a bar.
func (o *output) expected(page *activedns.Page) (int, bool) {
	known, approx := page.Count, page.CountEstimated || page.CountCapped
	switch {
	case o.limit <= 0:
		return known, approx
	case known <= 0:
		// Nothing says how many there are, so the limit is an upper bound.
		return o.limit, true
	case o.limit < known:
		// A limit below the count is reached exactly, whatever the count's
		// own precision.
		return o.limit, false
	}
	return known, approx
}
