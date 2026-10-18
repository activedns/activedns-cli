// Package hostname normalizes and validates names in the ASCII hostname
// profile this generator works in: labels of a-z, 0-9 and '-', without a
// leading or trailing hyphen, at most 63 bytes per label, and a valid DNS wire
// length.
//
// The profile is narrower than DNS itself allows. RFC 2181 section 11 is
// explicit that DNS labels may hold more than conventional hostnames do, so
// this is the set of names the generator trains on and produces, not a claim
// about what DNS permits.
package hostname

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// The limits are from RFC 1035 sections 2.3.4 and 3.1.
const (
	// MaxLabelBytes is the longest a single label may be.
	MaxLabelBytes = 63
	// MaxWireBytes is the longest a name may be in the DNS wire format.
	MaxWireBytes = 255
)

// A Reason says why a name is outside the profile. The strings are stable:
// callers group skipped input lines by them and report the counts.
type Reason string

const (
	ReasonEmpty     Reason = "empty"
	ReasonLabelLong Reason = "label longer than 63 bytes"
	ReasonNameLong  Reason = "name longer than the DNS wire limit"
	ReasonNonASCII  Reason = "non-ASCII character"
	ReasonCharacter Reason = "character outside a-z, 0-9 and '-'"
	ReasonHyphen    Reason = "leading or trailing hyphen"
	ReasonDot       Reason = "contains a dot, but a single label was expected"
	ReasonPunycode  Reason = "punycode (xn--) label"
	ReasonIP        Reason = "IP address, not a hostname"
)

// An Error is input outside the hostname profile.
type Error struct {
	Input  string
	Reason Reason
}

func (e *Error) Error() string { return fmt.Sprintf("%q: %s", e.Input, e.Reason) }

// ReasonOf returns why err rejected a name, or "" if err is not an *Error.
func ReasonOf(err error) Reason {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return ""
}

// NormalizeLabel lowercases a single label and checks it against the training
// profile. A punycode label is rejected: this version has no IDNA support, and
// mutating xn-- text with learned tokens and numeric patterns would produce
// strings that only look like valid IDNA.
func NormalizeLabel(label string) (string, error) {
	s, err := normalizeLabel(label)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(s, "xn--") {
		return "", &Error{label, ReasonPunycode}
	}
	return s, nil
}

// normalizeLabel is NormalizeLabel without the punycode rule, which does not
// apply to a name we only compare and never generate from.
func normalizeLabel(label string) (string, error) {
	if label == "" {
		return "", &Error{label, ReasonEmpty}
	}
	b := []byte(label)
	for i, c := range b {
		switch {
		case c >= 0x80:
			return "", &Error{label, ReasonNonASCII}
		case c == '.':
			return "", &Error{label, ReasonDot}
		case c >= 'A' && c <= 'Z':
			b[i] = c + ('a' - 'A')
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-':
		default:
			return "", &Error{label, ReasonCharacter}
		}
	}
	if len(b) > MaxLabelBytes {
		return "", &Error{label, ReasonLabelLong}
	}
	if b[0] == '-' || b[len(b)-1] == '-' {
		return "", &Error{label, ReasonHyphen}
	}
	return string(b), nil
}

// NormalizeName lowercases a full name, drops one trailing dot and checks
// every label and the total wire length. It accepts a punycode label, unlike
// NormalizeLabel: a known zone or an excluded name is only ever compared.
func NormalizeName(name string) (string, error) {
	s := strings.TrimSuffix(name, ".")
	if s == "" {
		return "", &Error{name, ReasonEmpty}
	}
	// An address is syntactically a name but never a hostname, and accepting
	// one here would make it a generation target.
	if _, err := netip.ParseAddr(s); err == nil {
		return "", &Error{name, ReasonIP}
	}
	labels := strings.Split(s, ".")
	for i, l := range labels {
		n, err := normalizeLabel(l)
		if err != nil {
			return "", &Error{name, ReasonOf(err)}
		}
		labels[i] = n
	}
	s = strings.Join(labels, ".")
	if WireLen(s) > MaxWireBytes {
		return "", &Error{name, ReasonNameLong}
	}
	return s, nil
}

// WireLen returns the length of a valid name in the DNS wire format: a length
// byte and the bytes of every label, plus one byte for the root label. For n
// labels the dots in the presentation form are exactly one fewer than the
// length bytes, so this is len(name)+2 and not len(name), which is the limit
// often applied by mistake.
func WireLen(name string) int {
	if name == "" {
		return 1
	}
	return len(name) + 2
}

// IsDescendant reports whether name lies below root, comparing at a label
// boundary: badexample.com is not below example.com, and neither is
// example.com itself.
func IsDescendant(name, root string) bool {
	return len(name) > len(root)+1 &&
		strings.HasSuffix(name, root) &&
		name[len(name)-len(root)-1] == '.'
}

// InTarget reports whether name is root or lies below it. A generated
// candidate must never fall outside its target domain.
func InTarget(name, root string) bool {
	return name == root || IsDescendant(name, root)
}
