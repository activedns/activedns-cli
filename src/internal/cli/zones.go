package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/activedns/activedns-cli/internal/anchors"
	"github.com/activedns/activedns-cli/internal/hostname"
)

// runZones lists the zones a domain delegates: 'activedns zones gov.it'
// answers with agid.gov.it and the rest of its children.
//
// These are delegations as the ActiveDNS zone database knows them, which is
// neither every zone that exists nor every name below the domain. The names
// seen below a domain are a different question with a different answer:
// 'activedns query *.gov.it'.
func runZones(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("zones", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: activedns zones [options] <domain>")
		fs.PrintDefaults()
	}
	limit := fs.Int("limit", anchors.DefaultMaxZones, "most zones to print; each 100 is one request")
	asJSON := fs.Bool("json", false, "print one JSON record per zone, with the dates it was seen")
	zonesFile := fs.String("zones-file", "", "read a local file of zones, one per line, instead of asking the API")
	offline := fs.Bool("offline", false, "forbid every network call; needs -zones-file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return usageError{"zones takes exactly one domain"}
	}
	if *limit <= 0 {
		return usageError{"-limit must be positive"}
	}
	root, err := hostname.NormalizeName(fs.Arg(0))
	if err != nil {
		return usageError{fmt.Sprintf("%v", err)}
	}

	var (
		rows   []zoneRow
		stats  anchors.ChildrenStats
		source string
	)
	switch {
	case *zonesFile != "":
		list, err := anchors.FileProvider{Path: *zonesFile}.Descendants(ctx, root)
		if err != nil {
			return err
		}
		if len(list) > *limit {
			list, stats.Truncated = list[:*limit], true
		}
		for _, a := range list {
			rows = append(rows, zoneRow{Zone: a.Name, Source: a.Source})
		}
		source = "read from " + *zonesFile
	case *offline:
		return usageError{"the zone lookup would need the network, and -offline forbids it; pass -zones-file with a local list"}
	default:
		client, err := newClient()
		if err != nil {
			return err
		}
		p := &anchors.ChildrenProvider{Client: client, Max: *limit}
		children, err := p.Children(ctx, root)
		if err != nil {
			return err
		}
		stats = p.Stats
		for _, c := range children {
			first, last := c.FirstSeen, c.LastSeen
			rows = append(rows, zoneRow{
				Zone:      c.Name,
				FirstSeen: &first,
				LastSeen:  &last,
				Source:    anchors.SourceZoneDBChildren,
			})
		}
		source = "as known to activedns.net"
	}

	bw := bufio.NewWriter(stdout)
	enc := json.NewEncoder(bw)
	for _, r := range rows {
		if *asJSON {
			if err := enc.Encode(r); err != nil {
				return err
			}
		} else if _, err := fmt.Fprintln(bw, r.Zone); err != nil {
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	reportZones(stderr, root, len(rows), source, *limit, stats)
	return nil
}

type zoneRow struct {
	Zone      string     `json:"zone"`
	FirstSeen *time.Time `json:"first_seen,omitempty"`
	LastSeen  *time.Time `json:"last_seen,omitempty"`
	Source    string     `json:"source"`
}

// reportZones says what the list is and, when it is short, which of the
// reasons made it short. An empty answer and a truncated one must not read
// alike.
func reportZones(stderr io.Writer, root string, n int, source string, limit int, st anchors.ChildrenStats) {
	if n == 0 {
		fmt.Fprintf(stderr, "zones: no zones are known as delegated under %s (%s)\n", root, source)
		return
	}
	fmt.Fprintf(stderr, "zones: %s delegated under %s, %s\n", plural(n, "zone"), root, source)
	switch {
	case st.Truncated:
		fmt.Fprintf(stderr, "zones: the list stopped at -limit %d of %s; raise it for more\n", limit, knownCount(st))
	case st.TokenLimited:
		fmt.Fprintf(stderr, "zones: the API would not page deeper with this token, of %s; set ACTIVEDNS_TOKEN for the rest\n",
			knownCount(st))
	}
	if st.OffRoot > 0 {
		were := "was"
		if st.OffRoot != 1 {
			were = "were"
		}
		fmt.Fprintf(stderr, "zones: %s %s not below %s and left out\n", plural(st.OffRoot, "answered zone"), were, root)
	}
}

// knownCount is how many zones the API says there are, as a phrase. The count
// stops at 10,000, so past that it is a lower bound and says so.
func knownCount(st anchors.ChildrenStats) string {
	if st.Known == 0 {
		return "an unknown number known"
	}
	if st.KnownCapped {
		return fmt.Sprintf("at least %d known", st.Known)
	}
	return fmt.Sprintf("%d known", st.Known)
}
