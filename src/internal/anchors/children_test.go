package anchors

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	activedns "github.com/activedns/activedns-go"
)

// fakeLister answers from a list of pages, so the paging can be tested without
// a server. Calls records what was asked for.
type fakeLister struct {
	pages []*activedns.ZonePage
	err   error // returned by NextZones after the first page
	at    int
	calls []string
}

func (f *fakeLister) Zones(ctx context.Context, by activedns.ZonesBy, value string, opts ...activedns.QueryOption) (*activedns.ZonePage, error) {
	f.calls = append(f.calls, fmt.Sprintf("zones by=%s value=%s", by, value))
	if f.err != nil && len(f.pages) == 0 {
		return nil, f.err
	}
	f.at = 0
	return f.pages[0], nil
}

func (f *fakeLister) NextZones(ctx context.Context, page *activedns.ZonePage) (*activedns.ZonePage, error) {
	f.calls = append(f.calls, fmt.Sprintf("next cursor=%d", page.NextCursor))
	if f.err != nil {
		return nil, f.err
	}
	f.at++
	if f.at >= len(f.pages) {
		return nil, activedns.ErrNoMore
	}
	return f.pages[f.at], nil
}

var seenAt = time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)

// page builds one page of zones. more is whether a page follows it, cursor the
// offset it reports for the next one.
func page(count int, capped bool, more bool, cursor int, names ...string) *activedns.ZonePage {
	p := &activedns.ZonePage{
		By: activedns.ByChildren, Value: "example.com",
		Count: activedns.Count{N: count, Capped: capped}, HasMore: more, NextCursor: cursor,
	}
	for _, n := range names {
		p.Zones = append(p.Zones, activedns.ListedZone{Name: n, FirstSeen: seenAt, LastSeen: seenAt})
	}
	return p
}

func TestChildren(t *testing.T) {
	f := &fakeLister{pages: []*activedns.ZonePage{
		page(4, false, true, 2, "dev.example.com", "prod.eu.example.com"),
		page(4, false, false, 0, "customer-12341.example.com", "api.dev.example.com"),
	}}
	p := &ChildrenProvider{Client: f, Max: 10}
	got, err := p.Children(context.Background(), "example.com")
	if err != nil {
		t.Fatalf("Children: %v", err)
	}
	// The API's order is kept: the most recently seen zone first.
	want := "dev.example.com,prod.eu.example.com,customer-12341.example.com,api.dev.example.com"
	if names := childNames(got); names != want {
		t.Errorf("children = %s, want %s", names, want)
	}
	if got[0].LastSeen != seenAt {
		t.Errorf("the dates were dropped: %+v", got[0])
	}
	if p.Stats.Pages != 2 || p.Stats.Known != 4 || p.Stats.Truncated || p.Stats.TokenLimited {
		t.Errorf("stats = %+v, want two pages of a complete list of 4", p.Stats)
	}
	// The request asked for the children of the root, and paging used the
	// cursor the page gave.
	// Two requests for two pages: the last page says it is the last, so no
	// request is spent to find that out.
	if strings.Join(f.calls, "; ") != "zones by=children value=example.com; next cursor=2" {
		t.Errorf("calls = %v", f.calls)
	}
}

// TestChildrenDescendantsSorted checks that the generator's view is sorted,
// since two runs over the same zones must generate in the same order, while
// Children keeps the order the API gave.
func TestChildrenDescendantsSorted(t *testing.T) {
	f := &fakeLister{pages: []*activedns.ZonePage{
		page(3, false, false, 0, "prod.example.com", "api.example.com", "dev.example.com"),
	}}
	p := &ChildrenProvider{Client: f}
	got, err := p.Descendants(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	want := "api.example.com,dev.example.com,prod.example.com"
	if names := anchorNames(got); names != want {
		t.Errorf("Descendants = %s, want %s", names, want)
	}
	for _, a := range got {
		if a.Source != SourceZoneDBChildren {
			t.Errorf("%s has source %q, want %q", a.Name, a.Source, SourceZoneDBChildren)
		}
	}
}

// TestChildrenTruncates checks that the cap stops the walk and that stopping
// is reported rather than passed off as the whole list.
func TestChildrenTruncates(t *testing.T) {
	f := &fakeLister{pages: []*activedns.ZonePage{
		page(10000, true, true, 2, "a.example.com", "b.example.com"),
		page(10000, true, true, 4, "c.example.com", "d.example.com"),
	}}
	p := &ChildrenProvider{Client: f, Max: 3}
	got, err := p.Children(context.Background(), "example.com")
	if err != nil {
		t.Fatalf("Children: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d zones, want the cap of 3", len(got))
	}
	if !p.Stats.Truncated {
		t.Error("the cap stopped the walk and Stats does not say so")
	}
	if p.Stats.Known != 10000 || !p.Stats.KnownCapped {
		t.Errorf("stats = %+v, want at least 10000 known", p.Stats)
	}
}

func TestChildrenDefaultMax(t *testing.T) {
	var names []string
	for i := 0; i < DefaultMaxZones+10; i++ {
		names = append(names, fmt.Sprintf("z%d.example.com", i))
	}
	f := &fakeLister{pages: []*activedns.ZonePage{page(len(names), false, false, 0, names...)}}
	p := &ChildrenProvider{Client: f}
	got, err := p.Children(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != DefaultMaxZones || !p.Stats.Truncated {
		t.Errorf("got %d zones (truncated %v), want the default cap of %d",
			len(got), p.Stats.Truncated, DefaultMaxZones)
	}
}

// TestChildrenOffRoot checks the label-boundary comparison: a name that merely
// ends with the root is not below it, and is left out and counted rather than
// used as a starting point.
func TestChildrenOffRoot(t *testing.T) {
	f := &fakeLister{pages: []*activedns.ZonePage{page(4, false, false, 0,
		"dev.example.com", "badexample.com", "example.com.evil.net", "example.com")}}
	p := &ChildrenProvider{Client: f}
	got, err := p.Children(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if names := childNames(got); names != "dev.example.com" {
		t.Errorf("children = %s, want only the zone below the root", names)
	}
	if p.Stats.OffRoot != 3 {
		t.Errorf("OffRoot = %d, want 3 (the root itself is not one of its own children)", p.Stats.OffRoot)
	}
}

func TestChildrenDeduplicates(t *testing.T) {
	f := &fakeLister{pages: []*activedns.ZonePage{
		page(3, false, true, 2, "dev.example.com", "DEV.example.com."),
		page(3, false, false, 0, "dev.example.com"),
	}}
	p := &ChildrenProvider{Client: f}
	got, err := p.Children(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if names := childNames(got); names != "dev.example.com" {
		t.Errorf("children = %s, want one entry", names)
	}
}

// TestChildrenCursorStuck checks that a cursor that does not move ends the
// walk with an error instead of paging over the same zones for ever.
func TestChildrenCursorStuck(t *testing.T) {
	f := &fakeLister{pages: []*activedns.ZonePage{
		page(4, false, true, 2, "a.example.com"),
		page(4, false, true, 2, "b.example.com"),
	}}
	p := &ChildrenProvider{Client: f, Max: 100}
	_, err := p.Children(context.Background(), "example.com")
	if err == nil {
		t.Fatal("a repeated cursor was accepted")
	}
	if !strings.Contains(err.Error(), "repeated the cursor") {
		t.Errorf("error %q does not say what went wrong", err)
	}
}

// TestChildrenTokenLimit checks the difference between the token refusing to
// page deeper, which keeps the zones already read, and a network failure,
// which must not be presented as a short list.
func TestChildrenTokenLimit(t *testing.T) {
	first := page(10000, true, true, 2, "a.example.com", "b.example.com")

	forbidden := &fakeLister{pages: []*activedns.ZonePage{first}, err: &activedns.APIError{StatusCode: 403, Message: "cursor beyond your token's limit of 100"}}
	p := &ChildrenProvider{Client: forbidden, Max: 1000}
	got, err := p.Children(context.Background(), "example.com")
	if err != nil {
		t.Fatalf("a 403 on a later page ended the run: %v", err)
	}
	if len(got) != 2 || !p.Stats.TokenLimited {
		t.Errorf("got %d zones (token limited %v), want the first page and a note", len(got), p.Stats.TokenLimited)
	}

	broken := &fakeLister{pages: []*activedns.ZonePage{first}, err: errors.New("connection reset")}
	p = &ChildrenProvider{Client: broken, Max: 1000}
	if _, err := p.Children(context.Background(), "example.com"); err == nil {
		t.Error("a network failure was reported as a complete list")
	} else if !strings.Contains(err.Error(), "connection reset") {
		t.Errorf("error %q hides the cause", err)
	}
}

func TestChildrenFirstPageFails(t *testing.T) {
	f := &fakeLister{err: &activedns.APIError{StatusCode: 403, Message: "cursor beyond your token's limit of 100"}}
	p := &ChildrenProvider{Client: f}
	if _, err := p.Children(context.Background(), "example.com"); err == nil {
		t.Error("a refused first page was reported as no zones at all")
	}
}

func TestChildrenNoClient(t *testing.T) {
	p := &ChildrenProvider{}
	if _, err := p.Children(context.Background(), "example.com"); err == nil {
		t.Error("the provider ran without a client")
	}
}

func TestChildrenCancelled(t *testing.T) {
	f := &fakeLister{pages: []*activedns.ZonePage{
		page(4, false, true, 2, "a.example.com"),
		page(4, false, false, 0, "b.example.com"),
	}}
	ctx, cancel := context.WithCancel(context.Background())
	p := &ChildrenProvider{Client: f, Max: 100}
	cancel()
	if _, err := p.Children(ctx, "example.com"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func childNames(cs []Child) string {
	var names []string
	for _, c := range cs {
		names = append(names, c.Name)
	}
	return strings.Join(names, ",")
}

func anchorNames(as []Anchor) string { return strings.Join(Names(as), ",") }

// TestChildrenProgress checks what the walk reports as it goes: the zones
// taken so far, the total it is heading for, and the pages requested. The
// total is the smaller of the count and Max, and is marked approximate only
// when it is not a number the walk can actually reach.
func TestChildrenProgress(t *testing.T) {
	f := &fakeLister{pages: []*activedns.ZonePage{
		page(5, false, true, 2, "a.example.com", "b.example.com"),
		page(5, false, true, 4, "c.example.com", "d.example.com"),
		page(5, false, false, 0, "e.example.com"),
	}}
	var got []string
	p := &ChildrenProvider{Client: f, Max: 100, Progress: func(taken, total int, approx bool, pages int) {
		got = append(got, fmt.Sprintf("%d/%d approx=%v pages=%d", taken, total, approx, pages))
	}}
	if _, err := p.Children(context.Background(), "example.com"); err != nil {
		t.Fatalf("Children: %v", err)
	}
	want := []string{
		"2/5 approx=false pages=1",
		"4/5 approx=false pages=2",
		"5/5 approx=false pages=3",
	}
	if len(got) != len(want) {
		t.Fatalf("progress = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("progress %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestChildrenProgressTotals covers the two totals that are not simply the
// count: the local cap below it, and no count at all.
func TestChildrenProgressTotals(t *testing.T) {
	tests := []struct {
		name  string
		count int
		max   int
		want  string
	}{
		{name: "the cap is below the count", count: 500, max: 3, want: "2/3 approx=false pages=1"},
		{name: "the count is below the cap", count: 500, max: 1000, want: "2/500 approx=false pages=1"},
		{name: "no count", count: 0, max: 50, want: "2/50 approx=true pages=1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeLister{pages: []*activedns.ZonePage{
				page(tt.count, false, false, 0, "a.example.com", "b.example.com"),
			}}
			var got string
			p := &ChildrenProvider{Client: f, Max: tt.max, Progress: func(taken, total int, approx bool, pages int) {
				got = fmt.Sprintf("%d/%d approx=%v pages=%d", taken, total, approx, pages)
			}}
			if _, err := p.Children(context.Background(), "example.com"); err != nil {
				t.Fatalf("Children: %v", err)
			}
			if got != tt.want {
				t.Errorf("progress = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestChildrenProgressCappedCount: past 10,000 the count is a lower bound, so
// a walk heading for it is heading for an approximate number.
func TestChildrenProgressCappedCount(t *testing.T) {
	f := &fakeLister{pages: []*activedns.ZonePage{
		page(10000, true, false, 0, "a.example.com"),
	}}
	var got string
	p := &ChildrenProvider{Client: f, Max: 20000, Progress: func(taken, total int, approx bool, pages int) {
		got = fmt.Sprintf("%d/%d approx=%v", taken, total, approx)
	}}
	if _, err := p.Children(context.Background(), "example.com"); err != nil {
		t.Fatalf("Children: %v", err)
	}
	if got != "1/10000 approx=true" {
		t.Errorf("progress = %q, want 1/10000 approx=true", got)
	}
}
