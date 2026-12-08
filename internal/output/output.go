// Package output renders command results as a table or as JSON.
package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
)

// Format is the rendering mode chosen with --output.
type Format string

const (
	FormatTable Format = "table"
	FormatJSON  Format = "json"
)

func ParseFormat(s string) (Format, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(FormatTable):
		return FormatTable, nil
	case string(FormatJSON):
		return FormatJSON, nil
	default:
		return "", fmt.Errorf("unknown output format %q (want: table, json)", s)
	}
}

// JSON writes v as indented JSON.
func JSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// IndentedJSON encodes v the way JSON does, for a caller assembling a larger
// document piece by piece. prefix is the indentation of the enclosing level;
// the result has no trailing newline and its first line is not prefixed.
func IndentedJSON(v any, prefix string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent(prefix, "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

var (
	headerStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("39"))
	cellStyle   = lipgloss.NewStyle().PaddingRight(2)
	borderStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
)

// Sanitize makes a string from the API safe to print on one line of a terminal.
//
// Much of what the CLI renders is written by third parties: a logged request's
// path, URL, device and user id come from whoever called the customer's API.
// Printed raw, an escape sequence in one of them could retitle or clear the
// terminal, or rewrite what the reader sees. Control characters are dropped
// (leaving the rest of a sequence as visible text, which is the honest
// rendering), line breaks and tabs become spaces so a value cannot forge extra
// rows, and bidirectional overrides are removed so text cannot be reordered.
func Sanitize(s string) string {
	return sanitize(s, false)
}

// SanitizeMultiline is Sanitize for text that is legitimately several lines,
// such as an error message: line breaks are kept, everything else is treated
// the same.
func SanitizeMultiline(s string) string {
	return sanitize(s, true)
}

func sanitize(s string, keepNewlines bool) string {
	clean := true
	for _, r := range s {
		if unicode.IsControl(r) || isBidiControl(r) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' && keepNewlines:
			b.WriteRune(r)
		case r == '\n' || r == '\t' || r == '\r':
			b.WriteRune(' ')
		case unicode.IsControl(r) || isBidiControl(r):
			// dropped
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// isBidiControl reports the Unicode embedding, override and isolate characters.
func isBidiControl(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

func sanitizeAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = Sanitize(s)
	}
	return out
}

// Table writes a bordered table. Every cell is passed through Sanitize. Colour is dropped automatically when the
// destination is not a terminal or NO_COLOR is set, so piped output stays clean.
func Table(w io.Writer, headers []string, rows [][]string) error {
	safe := make([][]string, len(rows))
	for i, row := range rows {
		safe[i] = sanitizeAll(row)
	}
	headers, rows = sanitizeAll(headers), safe

	t := table.New().
		Border(lipgloss.NormalBorder()).
		BorderStyle(borderStyle).
		Headers(headers...).
		Rows(rows...).
		StyleFunc(func(row, _ int) lipgloss.Style {
			if row == table.HeaderRow {
				return headerStyle.PaddingRight(2)
			}
			return cellStyle
		})

	_, err := fmt.Fprintln(w, t.Render())
	return err
}

// Count abbreviates large numbers so a column stays narrow: 1234 -> 1.2K.
func Count(n int) string {
	switch abs := math.Abs(float64(n)); {
	case abs >= 1_000_000_000:
		return trimZero(float64(n)/1_000_000_000) + "B"
	case abs >= 1_000_000:
		return trimZero(float64(n)/1_000_000) + "M"
	case abs >= 1_000:
		return trimZero(float64(n)/1_000) + "K"
	default:
		return fmt.Sprintf("%d", n)
	}
}

func trimZero(f float64) string {
	s := fmt.Sprintf("%.1f", f)
	return strings.TrimSuffix(s, ".0")
}

// Since renders an ISO-8601 timestamp as a relative age.
//
// A nil timestamp means the event never happened (an API with no traffic, for
// example) and is rendered as "never" rather than as a zero time.
func Since(iso *string) string {
	if iso == nil || *iso == "" {
		return "never"
	}
	t, err := time.Parse(time.RFC3339, *iso)
	if err != nil {
		return *iso
	}
	return Ago(time.Since(t))
}

func Ago(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return fmt.Sprintf("%dy ago", int(d.Hours()/24/365))
	}
}

// Dash renders an empty value as a placeholder so columns stay readable.
func Dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

var labelStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("39"))

// Field is one label/value pair in a detail view.
type Field struct {
	Label string
	Value string
}

// Fields renders a single record as aligned label/value lines.
//
// A detail view is a borderless two-column layout rather than a Table: one
// record in a bordered table reads as a table with a missing body, and values
// here (a URL, a description) are long enough that a bordered cell would wrap
// badly. Labels and values are passed through Sanitize.
func Fields(w io.Writer, fields []Field) error {
	width := 0
	safe := make([]Field, len(fields))
	for i, f := range fields {
		safe[i] = Field{Label: Sanitize(f.Label), Value: Sanitize(f.Value)}
	}
	fields = safe

	for _, f := range fields {
		if n := lipgloss.Width(f.Label); n > width {
			width = n
		}
	}

	var b strings.Builder
	for _, f := range fields {
		label := labelStyle.Render(f.Label + ":")
		// Pad after styling so the escape sequences do not count towards the
		// column width.
		pad := width - lipgloss.Width(f.Label)
		b.WriteString(label)
		b.WriteString(strings.Repeat(" ", pad+2))
		b.WriteString(f.Value)
		b.WriteString("\n")
	}

	_, err := fmt.Fprint(w, b.String())
	return err
}

// Bool renders a boolean as yes/no, which reads better in a detail view than
// Go's true/false.
func Bool(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// Number renders a float that is conceptually a count, dropping the decimal
// when it is whole. The API returns request counts as floats.
func Number(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return Count(int(f))
	}
	return trimZero(f)
}

// Decimal renders a float to at most two places, dropping trailing zeros. It is
// for measured values, where Count's K/M abbreviation would be wrong: 1840
// milliseconds is not "1.8K" of anything.
func Decimal(f float64) string {
	s := strconv.FormatFloat(f, 'f', 2, 64)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}
