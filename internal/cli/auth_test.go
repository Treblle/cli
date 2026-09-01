package cli

import (
	"strings"
	"testing"
	"time"
)

// A token created with the "Never" expiry option reports a null expiry.
// Rendering that as anything resembling "expired" would send users to recreate
// a perfectly good token.
func TestDescribeExpiryNever(t *testing.T) {
	if got := describeExpiry(nil); got != "never expires" {
		t.Errorf("describeExpiry(nil) = %q, want never expires", got)
	}
	empty := ""
	if got := describeExpiry(&empty); got != "never expires" {
		t.Errorf("describeExpiry(\"\") = %q, want never expires", got)
	}
}

func TestDescribeExpiryFuture(t *testing.T) {
	ts := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	got := describeExpiry(&ts)
	if !strings.HasPrefix(got, "expires in") {
		t.Errorf("describeExpiry(future) = %q", got)
	}
}

func TestDescribeExpiryPastNamesTheFix(t *testing.T) {
	ts := time.Now().Add(-72 * time.Hour).UTC().Format(time.RFC3339)
	got := describeExpiry(&ts)
	if !strings.Contains(got, "EXPIRED") {
		t.Errorf("an expired token should say so: %q", got)
	}
	if !strings.Contains(got, "treblle auth login") {
		t.Errorf("an expired token should name the fix: %q", got)
	}
}

func TestParseTimestampFormats(t *testing.T) {
	for _, in := range []string{
		"2026-09-29T10:11:12Z",
		"2026-09-29T10:11:12.000000Z",
		"2026-09-29 10:11:12",
	} {
		if _, ok := parseTimestamp(in); !ok {
			t.Errorf("parseTimestamp(%q) failed", in)
		}
	}
	if _, ok := parseTimestamp("nonsense"); ok {
		t.Error("parseTimestamp should reject nonsense")
	}
}
