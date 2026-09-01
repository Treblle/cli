package output

import (
	"strings"
	"testing"
	"time"
)

func TestCountAbbreviates(t *testing.T) {
	cases := map[int]string{
		0: "0", 42: "42", 999: "999",
		1000: "1K", 1234: "1.2K",
		1_200_000: "1.2M", 1_000_000: "1M",
		2_500_000_000: "2.5B",
	}
	for in, want := range cases {
		if got := Count(in); got != want {
			t.Errorf("Count(%d) = %q, want %q", in, got, want)
		}
	}
}

// A nil timestamp means the event never happened - an API with no traffic, for
// example - and must not be rendered as a zero date.
func TestSinceRendersNilAsNever(t *testing.T) {
	if got := Since(nil); got != "never" {
		t.Errorf("Since(nil) = %q, want never", got)
	}
	empty := ""
	if got := Since(&empty); got != "never" {
		t.Errorf("Since(\"\") = %q, want never", got)
	}
}

func TestSinceRendersRelativeAge(t *testing.T) {
	ts := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	if got := Since(&ts); got != "2h ago" {
		t.Errorf("Since(2h ago) = %q", got)
	}
}

// An unparseable timestamp is shown as-is rather than silently becoming
// "never", which would misreport a real value.
func TestSincePassesThroughUnparseableValue(t *testing.T) {
	weird := "not-a-date"
	if got := Since(&weird); got != weird {
		t.Errorf("Since(%q) = %q, want it unchanged", weird, got)
	}
}

func TestParseFormat(t *testing.T) {
	for _, in := range []string{"", "table", "TABLE", " table "} {
		if got, err := ParseFormat(in); err != nil || got != FormatTable {
			t.Errorf("ParseFormat(%q) = %q, %v", in, got, err)
		}
	}
	if got, err := ParseFormat("json"); err != nil || got != FormatJSON {
		t.Errorf("ParseFormat(json) = %q, %v", got, err)
	}
	if _, err := ParseFormat("yaml"); err == nil {
		t.Error("expected an error for an unsupported format")
	}
}

func TestTableRendersHeadersAndRows(t *testing.T) {
	var b strings.Builder
	err := Table(&b, []string{"NAME", "SDK"}, [][]string{{"Billing", "Laravel"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"NAME", "SDK", "Billing", "Laravel"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("table missing %q:\n%s", want, b.String())
		}
	}
}

func TestDash(t *testing.T) {
	if Dash("") != "-" || Dash("  ") != "-" {
		t.Error("empty values should render as a dash")
	}
	if Dash("x") != "x" {
		t.Error("non-empty values should pass through")
	}
}
