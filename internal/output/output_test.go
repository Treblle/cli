package output

import (
	"bytes"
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

func TestFieldsAlignsValuesPastTheLongestLabel(t *testing.T) {
	var b bytes.Buffer
	err := Fields(&b, []Field{
		{Label: "Path", Value: "/v1/invoices"},
		{Label: "Average load time", Value: "142ms"},
	})
	if err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected one line per field, got %d:\n%s", len(lines), b.String())
	}
	// Values line up in a single column regardless of label length.
	var cols []int
	for _, l := range lines {
		cols = append(cols, strings.Index(l, strings.Fields(l)[len(strings.Fields(l))-1]))
	}
	if cols[0] != cols[1] {
		t.Errorf("values are not aligned (columns %v):\n%s", cols, b.String())
	}
}

func TestBoolReadsAsYesNo(t *testing.T) {
	if Bool(true) != "yes" || Bool(false) != "no" {
		t.Errorf("Bool renders %q/%q, want yes/no", Bool(true), Bool(false))
	}
}

// The API returns counts as floats. A whole one must not render as "1200000.0".
func TestNumberDropsTheDecimalOnWholeCounts(t *testing.T) {
	if got := Number(1200000); got != "1.2M" {
		t.Errorf("Number(1200000) = %q, want 1.2M", got)
	}
	if got := Number(0); got != "0" {
		t.Errorf("Number(0) = %q, want 0", got)
	}
}

// Count's K/M abbreviation is for counts. A measured value must not pick it up:
// 1840 milliseconds is not "1.8K" of anything.
func TestDecimalKeepsMeasuredValuesUnabbreviated(t *testing.T) {
	cases := map[float64]string{
		1840: "1840", 142.4: "142.4", 142.456: "142.46", 0: "0", 1.2: "1.2",
	}
	for in, want := range cases {
		if got := Decimal(in); got != want {
			t.Errorf("Decimal(%v) = %q, want %q", in, got, want)
		}
	}
}

// Much of what is rendered is written by third parties - a logged request's
// path comes from whoever called the customer's API - so an escape sequence in
// it must not reach the terminal.
func TestSanitizeDropsControlCharacters(t *testing.T) {
	cases := map[string]string{
		"/plain/path":                   "/plain/path",
		"/a\x1b]0;PWNED\x07\x1b[2JEVIL": "/a]0;PWNED[2JEVIL",
		"one\ntwo\tthree\r":             "one two three ",
		"c1\u009b31m":                   "c131m",
		"rtl‮evil":                      "rtlevil",
		"unicode stays: žćč 日本":         "unicode stays: žćč 日本",
	}
	for in, want := range cases {
		if got := Sanitize(in); got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", in, got, want)
		}
	}
	if got := SanitizeMultiline("a\nb\x1b[2J"); got != "a\nb[2J" {
		t.Errorf("SanitizeMultiline should keep line breaks only: %q", got)
	}
}

func TestTableAndFieldsSanitizeValues(t *testing.T) {
	var b bytes.Buffer
	if err := Table(&b, []string{"PATH"}, [][]string{{"/a\x1b]0;PWNED\x07\nforged row"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "\x1b]0;") || strings.Contains(b.String(), "\x07") {
		t.Errorf("table passed an escape sequence through: %q", b.String())
	}

	b.Reset()
	if err := Fields(&b, []Field{{Label: "Path", Value: "/a\x1b[2J\nForged: line"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "\x1b[2J") {
		t.Errorf("fields passed an escape sequence through: %q", b.String())
	}
	if strings.Count(b.String(), "\n") != 1 {
		t.Errorf("a value must not be able to add lines: %q", b.String())
	}
}
