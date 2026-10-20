package anchors

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	activedns "github.com/activedns/activedns-go"

	"github.com/activedns/activedns-cli/internal/hostname"
)

// DefaultMaxZones is how many zones a ChildrenProvider takes when Max is not
// set. The API answers 100 zones per request, so the default is one request.
const DefaultMaxZones = 100

// A ZoneLister lists zones. It is the part of [activedns.Client] that
// ChildrenProvider uses, as an interface so that the paging can be tested
// without a server.
type ZoneLister interface {
	Zones(ctx context.Context, by activedns.ZonesBy, value string, opts ...activedns.QueryOption) (*activedns.ZonePage, error)
	NextZones(ctx context.Context, page *activedns.ZonePage) (*activedns.ZonePage, error)
}

// A ChildrenProvider lists the zones a zone delegates, from the ActiveDNS zone
// database. These are real delegations, which is not the same as every name
// seen below the domain: a name observed in passive DNS is found with
// 'activedns query *.example.com' and is not a zone.
//
// The zones known to the database are not every zone that exists, and a run
// may stop before the end of the list; Stats says which. Use a pointer: the
// walk records what it did there.
type ChildrenProvider struct {
	Client ZoneLister
	// Max is the most zones to take. Zero means [DefaultMaxZones]. Each 100
	// zones is one request against the rate limit.
	Max int
	// Progress, when set, is called once per page with the zones taken so
	// far, how many will be taken if nothing stops the walk, whether that
	// number is a lower bound, and the pages requested. It is for showing
	// how a long walk is coming along; it is told nothing the caller cannot
	// read from Stats afterwards.
	Progress func(taken, total int, approx bool, pages int)
	// Stats describes the last walk.
	Stats ChildrenStats
}

// ChildrenStats is what one walk of the zone list did. It separates the three
// ways a short answer happens: the zone delegates nothing that is known
// (Known 0), the local cap stopped the walk (Truncated), or the token's paging
// limit did (TokenLimited). A network failure is an error instead, never a
// short list.
type ChildrenStats struct {
	// Known is how many zones the API says there are in all, which can be
	// more than were taken. KnownCapped means Known is a lower bound.
	Known       int
	KnownCapped bool
	// Pages is how many requests the walk made.
	Pages int
	// Truncated is true when Max stopped the walk before the last page.
	Truncated bool
	// TokenLimited is true when the API refused a later page: the token may
	// not page that deep. The zones taken so far are still good.
	TokenLimited bool
	// OffRoot counts answered zones that were not below the root and were
	// left out.
	OffRoot int
}

// report tells Progress how the walk is coming along. The total is the
// smaller of what the API says there is and what Max allows; when the API
// says nothing, Max is an upper bound and not a target, which approx marks.
func (p *ChildrenProvider) report(taken, max int) {
	if p.Progress == nil {
		return
	}
	total, approx := p.Stats.Known, p.Stats.KnownCapped
	switch {
	case total <= 0:
		total, approx = max, true
	case max < total:
		total, approx = max, false
	}
	p.Progress(taken, total, approx, p.Stats.Pages)
}

// A Child is one delegated zone.
type Child struct {
	Name      string
	FirstSeen time.Time
	LastSeen  time.Time
}

// Children returns the zones root delegates, the most recently seen first, as
// the API orders them. It pages until Max zones are collected, the list ends,
// or the token may page no deeper.
//
// A zone that is not below root is left out and counted in Stats.OffRoot
// rather than returned: the comparison is on label boundaries, so
// badexample.com is not below example.com.
func (p *ChildrenProvider) Children(ctx context.Context, root string) ([]Child, error) {
	if p.Client == nil {
		return nil, errors.New("anchors: the zone lookup needs an API client")
	}
	max := p.Max
	if max <= 0 {
		max = DefaultMaxZones
	}
	p.Stats = ChildrenStats{}

	page, err := p.Client.Zones(ctx, activedns.ByChildren, root)
	if err != nil {
		return nil, fmt.Errorf("the zones delegated by %s: %w", root, err)
	}
	var out []Child
	seen := make(map[string]struct{})
	cursor := -1
	for {
		p.Stats.Pages++
		p.Stats.Known, p.Stats.KnownCapped = page.Count.N, page.Count.Capped
		for _, z := range page.Zones {
			if len(out) >= max {
				p.Stats.Truncated = true
				return out, nil
			}
			name, err := hostname.NormalizeName(z.Name)
			if err != nil || !hostname.IsDescendant(name, root) {
				p.Stats.OffRoot++
				continue
			}
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}
			out = append(out, Child{Name: name, FirstSeen: z.FirstSeen, LastSeen: z.LastSeen})
		}
		p.report(len(out), max)
		if !page.HasMore {
			return out, nil
		}
		// A cursor that does not move would page over the same zones for
		// ever. Stopping with an error is better than a silent loop.
		if page.NextCursor <= cursor {
			return out, fmt.Errorf("the zone list of %s repeated the cursor %d; the answer is incomplete", root, page.NextCursor)
		}
		cursor = page.NextCursor
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err = p.Client.NextZones(ctx, page)
		switch {
		case errors.Is(err, activedns.ErrNoMore):
			return out, nil
		case activedns.IsForbidden(err):
			// The token may not page this deep. What came before it is
			// still an answer, as long as the caller is told.
			p.Stats.TokenLimited = true
			return out, nil
		case err != nil:
			return nil, fmt.Errorf("the zones delegated by %s: %w", root, err)
		}
	}
}

// Descendants makes anchors of the delegated zones, sorted by name so that two
// runs over the same zone list generate in the same order.
func (p *ChildrenProvider) Descendants(ctx context.Context, root string) ([]Anchor, error) {
	children, err := p.Children(ctx, root)
	if err != nil {
		return nil, err
	}
	out := make([]Anchor, 0, len(children))
	for _, c := range children {
		out = append(out, Anchor{Name: c.Name, Source: SourceZoneDBChildren})
	}
	slices.SortFunc(out, func(a, b Anchor) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}
