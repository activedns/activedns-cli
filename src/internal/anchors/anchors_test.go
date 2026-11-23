package anchors

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "zones.txt")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFileProvider(t *testing.T) {
	path := writeFile(t, `# known zones
dev.example.com
prod.eu.example.com
customer-12341.example.com

DEV.EXAMPLE.COM.
example.com
`)
	got, err := FileProvider{Path: path}.Descendants(context.Background(), "example.com")
	if err != nil {
		t.Fatalf("Descendants: %v", err)
	}
	var names []string
	for _, a := range got {
		names = append(names, a.Name)
		if a.Source != SourceZoneFile {
			t.Errorf("%s has source %q, want %q", a.Name, a.Source, SourceZoneFile)
		}
	}
	// A duplicate in another case or with a trailing dot is one anchor, and
	// the root itself is left to Collect so it appears exactly once.
	want := "customer-12341.example.com,dev.example.com,prod.eu.example.com"
	if strings.Join(names, ",") != want {
		t.Errorf("zones = %v, want %s", names, want)
	}
}

// TestFileProviderRejectsOutsiders checks the label boundary comparison. A
// file of the wrong zones is a mistake worth reporting, not something to
// filter away silently.
func TestFileProviderRejectsOutsiders(t *testing.T) {
	for _, line := range []string{
		"badexample.com",
		"example.com.evil.net",
		"example.org",
		"notexample.com",
		"com",
	} {
		path := writeFile(t, "dev.example.com\n"+line+"\n")
		_, err := FileProvider{Path: path}.Descendants(context.Background(), "example.com")
		if err == nil {
			t.Errorf("%q was accepted as a zone below example.com", line)
			continue
		}
		if !strings.Contains(err.Error(), "line 2") {
			t.Errorf("the error for %q does not name the line: %v", line, err)
		}
	}
}

func TestFileProviderRejectsBadNames(t *testing.T) {
	for _, line := range []string{"not a name.example.com", "192.0.2.1", "https://dev.example.com"} {
		path := writeFile(t, line+"\n")
		if _, err := (FileProvider{Path: path}).Descendants(context.Background(), "example.com"); err == nil {
			t.Errorf("%q was accepted", line)
		}
	}
}

func TestFileProviderMissingFile(t *testing.T) {
	_, err := FileProvider{Path: filepath.Join(t.TempDir(), "absent.txt")}.Descendants(context.Background(), "example.com")
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("err = %v, want a not-exist error", err)
	}
}

func TestCollect(t *testing.T) {
	root := "example.com"

	// Without a provider the target is the only starting point.
	got, err := Collect(context.Background(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != root || got[0].Source != SourceTarget {
		t.Fatalf("Collect without a provider = %v, want just the target", got)
	}

	// With one, the target comes first and exactly once, even though the file
	// lists it too.
	path := writeFile(t, "example.com\ndev.example.com\ndev.example.com\n")
	got, err = Collect(context.Background(), root, FileProvider{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != root || got[1].Name != "dev.example.com" {
		t.Errorf("Collect = %v, want the target then dev.example.com", Names(got))
	}
	count := 0
	for _, a := range got {
		if a.Name == root {
			count++
		}
	}
	if count != 1 {
		t.Errorf("the target appears %d times, want 1", count)
	}

	// An empty but valid file leaves the target as a usable starting point.
	empty := writeFile(t, "# nothing known yet\n")
	got, err = Collect(context.Background(), root, FileProvider{Path: empty})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != root {
		t.Errorf("Collect with an empty source = %v, want just the target", Names(got))
	}
}

func TestCollectCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	path := writeFile(t, "dev.example.com\n")
	if _, err := Collect(ctx, "example.com", FileProvider{Path: path}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}
