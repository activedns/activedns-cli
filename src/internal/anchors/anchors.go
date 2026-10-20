// Package anchors supplies the starting points a generator builds names in
// front of: the target domain and, with -subzones, its known descendant
// zones.
//
// A known zone and an observed subname are not the same thing, so every anchor
// carries the source it came from and nothing presents observed names as
// delegations.
package anchors

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/activedns/activedns-cli/internal/hostname"
)

// Anchor sources.
const (
	// SourceTarget is the target domain itself, always a starting point.
	SourceTarget = "target"
	// SourceZoneFile is a local file of known zones.
	SourceZoneFile = "zone-file"
	// SourceZoneDBChildren is a zone's delegations from the ActiveDNS zone
	// database, read by a [ChildrenProvider].
	SourceZoneDBChildren = "zonedb-children"
	// SourceObservedWildcard is a subname seen in passive DNS, which is not
	// the same as a delegated zone. No provider reads these: a name under a
	// domain is what 'activedns query *.example.com' answers, and calling
	// one a zone here would blur the two.
	SourceObservedWildcard = "observed-wildcard"
)

// An Anchor is one starting point with the source it came from.
type Anchor struct {
	Name   string
	Source string
}

// A Provider lists the known descendant zones of a root. An implementation
// must not hide pagination by returning only the first page: a
// [ChildrenProvider] pages to its own cap and says in its stats that it
// stopped there.
type Provider interface {
	Descendants(ctx context.Context, root string) ([]Anchor, error)
}

// ErrNoProvider means no anchor source is configured for this run. It is
// returned instead of inventing zones or quietly falling back to the root.
var ErrNoProvider = errors.New("no zone source is configured")

// A FileProvider reads known zones from a local file, one name per line, with
// blank lines and '#' comments ignored. It makes no network call.
type FileProvider struct {
	Path string
}

// Descendants returns the zones in the file that lie below root. A name
// outside root is an error: a file of the wrong zones is a mistake worth
// reporting, not something to filter away silently.
func (p FileProvider) Descendants(ctx context.Context, root string) ([]Anchor, error) {
	f, err := os.Open(p.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readZones(ctx, f, root, p.Path)
}

func readZones(ctx context.Context, r io.Reader, root, path string) ([]Anchor, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), 1<<16)
	var out []Anchor
	seen := make(map[string]struct{})
	for line := 1; sc.Scan(); line++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s := strings.TrimSpace(sc.Text())
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		name, err := hostname.NormalizeName(s)
		if err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, line, err)
		}
		// A label boundary comparison: badexample.com is not below
		// example.com, and neither is example.com.evil.net.
		if !hostname.IsDescendant(name, root) && name != root {
			return nil, fmt.Errorf("%s line %d: %q is not below %q", path, line, name, root)
		}
		if name == root {
			continue // the root is added once by Collect
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, Anchor{Name: name, Source: SourceZoneFile})
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	slices.SortFunc(out, func(a, b Anchor) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// Collect returns the anchors for a run: root first, then the provider's zones
// if there is one. Root is included exactly once even when the source lists it
// too, and the order is stable so that repeated runs generate identically.
func Collect(ctx context.Context, root string, p Provider) ([]Anchor, error) {
	out := []Anchor{{Name: root, Source: SourceTarget}}
	if p == nil {
		return out, nil
	}
	zones, err := p.Descendants(ctx, root)
	if err != nil {
		return nil, err
	}
	seen := map[string]struct{}{root: {}}
	for _, a := range zones {
		if _, dup := seen[a.Name]; dup {
			continue
		}
		seen[a.Name] = struct{}{}
		out = append(out, a)
	}
	return out, nil
}

// Names returns just the names, in anchor order.
func Names(as []Anchor) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.Name
	}
	return out
}
