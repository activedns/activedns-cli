package hostname

import (
	"strings"
	"testing"
)

func TestNormalizeLabel(t *testing.T) {
	tests := []struct {
		in     string
		want   string
		reason Reason
	}{
		{in: "ftp", want: "ftp"},
		{in: "FTP-Prod", want: "ftp-prod"},
		{in: "www-01", want: "www-01"},
		{in: "0", want: "0"},
		{in: "1a", want: "1a"}, // RFC 1123: a label may start with a digit
		{in: strings.Repeat("a", 63), want: strings.Repeat("a", 63)},
		{in: strings.Repeat("a", 64), reason: ReasonLabelLong},
		{in: "", reason: ReasonEmpty},
		{in: "-ftp", reason: ReasonHyphen},
		{in: "ftp-", reason: ReasonHyphen},
		{in: "ftp.example", reason: ReasonDot},
		{in: "_tcp", reason: ReasonCharacter},
		{in: "_acme-challenge", reason: ReasonCharacter},
		{in: "www{N2}", reason: ReasonCharacter},
		{in: "ftp prod", reason: ReasonCharacter},
		{in: "ftp/prod", reason: ReasonCharacter},
		{in: "blåbær", reason: ReasonNonASCII},
		{in: "xn--blbr-rrad", reason: ReasonPunycode},
	}
	for _, tt := range tests {
		got, err := NormalizeLabel(tt.in)
		switch {
		case tt.reason != "":
			if err == nil {
				t.Errorf("NormalizeLabel(%q) = %q, want the error %q", tt.in, got, tt.reason)
				continue
			}
			if r := ReasonOf(err); r != tt.reason {
				t.Errorf("NormalizeLabel(%q) rejected with %q, want %q", tt.in, r, tt.reason)
			}
		case err != nil:
			t.Errorf("NormalizeLabel(%q): %v", tt.in, err)
		case got != tt.want:
			t.Errorf("NormalizeLabel(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestNormalizeLabelDoesNotMutateInput guards against lowercasing in place,
// which would corrupt the caller's string.
func TestNormalizeLabelDoesNotMutateInput(t *testing.T) {
	in := "FTP"
	if _, err := NormalizeLabel(in); err != nil {
		t.Fatal(err)
	}
	if in != "FTP" {
		t.Errorf("the input became %q", in)
	}
}

func TestNormalizeName(t *testing.T) {
	// The wire length is len(name)+2, so 253 bytes is the longest name.
	longest := strings.Repeat("a.", 126) + "a" // 253 bytes
	tooLong := longest + "a"

	tests := []struct {
		in     string
		want   string
		reason Reason
	}{
		{in: "example.com", want: "example.com"},
		{in: "EXAMPLE.com.", want: "example.com"},
		{in: "dev.example.com", want: "dev.example.com"},
		{in: "customer-12341.example.com", want: "customer-12341.example.com"},
		{in: "xn--blbr-rrad.example.com", want: "xn--blbr-rrad.example.com"}, // only compared, never generated
		{in: longest, want: longest},
		{in: tooLong, reason: ReasonNameLong},
		{in: "", reason: ReasonEmpty},
		{in: ".", reason: ReasonEmpty},
		{in: "example..com", reason: ReasonEmpty},
		{in: "192.0.2.1", reason: ReasonIP},
		{in: "2001:db8::1", reason: ReasonIP},
		{in: "https://example.com", reason: ReasonCharacter},
		{in: "example.com/path", reason: ReasonCharacter},
		{in: "exam ple.com", reason: ReasonCharacter},
	}
	for _, tt := range tests {
		got, err := NormalizeName(tt.in)
		switch {
		case tt.reason != "":
			if err == nil {
				t.Errorf("NormalizeName(%q) = %q, want the error %q", tt.in, got, tt.reason)
				continue
			}
			if r := ReasonOf(err); r != tt.reason {
				t.Errorf("NormalizeName(%q) rejected with %q, want %q", tt.in, r, tt.reason)
			}
		case err != nil:
			t.Errorf("NormalizeName(%q): %v", tt.in, err)
		case got != tt.want:
			t.Errorf("NormalizeName(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestWireLen(t *testing.T) {
	// One length byte per label, the label bytes, and the root byte.
	tests := []struct {
		name string
		want int
	}{
		{"", 1},
		{"a", 3},            // 1+1 + 1
		{"example.com", 13}, // 1+7 + 1+3 + 1
		{"a.b.c", 7},        // three times 1+1, plus 1
		{strings.Repeat("a", 253), 255},
	}
	for _, tt := range tests {
		if got := WireLen(tt.name); got != tt.want {
			t.Errorf("WireLen(%q) = %d, want %d", tt.name, got, tt.want)
		}
	}
	// The presentation length is not the wire length: a 254 byte name is one
	// over the limit even though len(name) is still under 255.
	if n := WireLen(strings.Repeat("a.", 127)[:254]); n <= MaxWireBytes {
		t.Errorf("a 254 byte name has wire length %d, want more than %d", n, MaxWireBytes)
	}
}

func TestIsDescendant(t *testing.T) {
	tests := []struct {
		name, root string
		want       bool
	}{
		{"dev.example.com", "example.com", true},
		{"prod.eu.example.com", "example.com", true},
		{"customer-12341.example.com", "example.com", true},
		{"example.com", "example.com", false}, // the root is not below itself
		{"badexample.com", "example.com", false},
		{"example.com.evil.net", "example.com", false},
		{"example.org", "example.com", false},
		{"com", "example.com", false},
	}
	for _, tt := range tests {
		if got := IsDescendant(tt.name, tt.root); got != tt.want {
			t.Errorf("IsDescendant(%q, %q) = %v, want %v", tt.name, tt.root, got, tt.want)
		}
	}
	if !InTarget("example.com", "example.com") {
		t.Error("InTarget should accept the root itself")
	}
	if InTarget("badexample.com", "example.com") {
		t.Error("InTarget accepted a name outside the target")
	}
}
