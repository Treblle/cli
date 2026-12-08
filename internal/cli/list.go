package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Treblle/cli/internal/client"
	"github.com/Treblle/cli/internal/output"
)

// listSpec describes one paginated list command.
//
// Every list the CLI offers has to do the same things around the actual
// request: warn that the server clamps --limit, walk the pages for --all, emit
// the response verbatim for --output json, and say so when a page was
// truncated. Keeping that here means a new list command supplies only its
// path, its query and its columns.
type listSpec struct {
	path  string
	query url.Values
	limit int
	all   bool

	// emptyMessage is printed instead of a table when the result set is empty.
	emptyMessage string
	// noun names the records in the "showing page 1 of 3" note, e.g. "APIs".
	noun string
	// headers and row draw the table. row turns one record into its cells;
	// attributes arrive raw so --output json can reproduce the response
	// exactly, including the fields the table omits.
	headers []string
	row     func(item client.Resource[json.RawMessage]) ([]string, error)
}

// allProgressPages is the size of an --all walk beyond which the CLI says what
// it is doing, so a long fetch does not look like a hang.
const allProgressPages = 10

// runList performs the request and renders it in the requested format.
func runList(cmd *cobra.Command, c *client.Client, format output.Format, spec listSpec) error {
	ctx := cmd.Context()
	errOut := cmd.ErrOrStderr()

	if spec.limit < 0 {
		return fmt.Errorf("--limit must be a positive number, got %d", spec.limit)
	}

	q := spec.query
	if q == nil {
		q = url.Values{}
	}

	switch {
	case spec.all:
		// Walking every page at the server's default page size costs several
		// times the round trips for the same rows, so --all asks for the
		// largest page unless a smaller one was chosen deliberately.
		perPage := client.MaxPerPage
		if spec.limit > 0 && spec.limit < perPage {
			perPage = spec.limit
		}
		q.Set("limit", strconv.Itoa(perPage))
	case spec.limit > 0:
		// The API clamps limit to 100 without saying so. Returning 100 rows for
		// --limit 500 would look like the whole result set.
		if spec.limit > client.MaxPerPage {
			fmt.Fprintf(errOut,
				"Note: the API caps a page at %d results, so --limit %d returns %d.\nUse --all to fetch every page.\n\n",
				client.MaxPerPage, spec.limit, client.MaxPerPage)
		}
		q.Set("limit", strconv.Itoa(spec.limit))
	}

	if spec.all {
		return runListAll(cmd, c, format, spec, q)
	}

	page, err := client.GetList[json.RawMessage](ctx, c, spec.path, q)
	if err != nil {
		return err
	}

	if format == output.FormatJSON {
		payload := map[string]any{
			"data":  page.Data,
			"meta":  page.Meta,
			"links": page.Links,
		}
		if len(page.Included) > 0 {
			payload["included"] = page.Included
		}
		return output.JSON(cmd.OutOrStdout(), payload)
	}

	rows, err := spec.rows(nil, page.Data)
	if err != nil {
		return err
	}
	if err := spec.renderTable(cmd, rows); err != nil {
		return err
	}

	// When a page was truncated, say so rather than letting the user assume
	// they have seen everything.
	if p := page.Meta.Pagination; len(rows) > 0 && p.TotalPages > 1 {
		fmt.Fprintf(errOut, "\nShowing page %d of %d (%d %s total). Use --all to fetch every page.\n",
			p.CurrentPage, p.TotalPages, p.Total, spec.noun)
	}
	return nil
}

// rows appends the table cells for items to rows.
func (spec listSpec) rows(rows [][]string, items []client.Resource[json.RawMessage]) ([][]string, error) {
	for _, item := range items {
		row, err := spec.row(item)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (spec listSpec) renderTable(cmd *cobra.Command, rows [][]string) error {
	if len(rows) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), spec.emptyMessage)
		return nil
	}
	return output.Table(cmd.OutOrStdout(), spec.headers, rows)
}

// runListAll walks every page for --all.
//
// A collection such as an API's request log can run to many thousands of
// pages, and each record carries far more than the table shows, so the pages
// are not accumulated: JSON is written out as each page arrives, and the table
// keeps only the cells it will print.
func runListAll(cmd *cobra.Command, c *client.Client, format output.Format, spec listSpec, q url.Values) error {
	ctx := cmd.Context()
	announce := func(page *client.List[json.RawMessage]) {
		p := page.Meta.Pagination
		if p.CurrentPage == 1 && p.TotalPages > allProgressPages {
			fmt.Fprintf(cmd.ErrOrStderr(), "Fetching %d %s across %d pages...\n", p.Total, spec.noun, p.TotalPages)
		}
	}

	if format != output.FormatJSON {
		var rows [][]string
		err := client.EachPage(ctx, c, spec.path, q, func(page *client.List[json.RawMessage]) error {
			announce(page)
			var err error
			rows, err = spec.rows(rows, page.Data)
			return err
		})
		if err != nil {
			return err
		}
		return spec.renderTable(cmd, rows)
	}

	// The document is assembled by hand, in the layout output.JSON produces,
	// because encoding it in one call would mean holding every page first. The
	// cost is that a failure part-way leaves truncated JSON on stdout; it is
	// reported through the exit code, and the fragment does not parse, so a
	// pipeline cannot mistake it for a complete result.
	w := bufio.NewWriter(cmd.OutOrStdout())
	count := 0

	if _, err := w.WriteString("{\n  \"data\": ["); err != nil {
		return err
	}
	err := client.EachPage(ctx, c, spec.path, q, func(page *client.List[json.RawMessage]) error {
		announce(page)
		for _, item := range page.Data {
			encoded, err := output.IndentedJSON(item, "    ")
			if err != nil {
				return err
			}
			if count > 0 {
				w.WriteByte(',')
			}
			w.WriteString("\n    ")
			if _, err := w.Write(encoded); err != nil {
				return err
			}
			count++
		}
		return nil
	})
	if err != nil {
		w.Flush()
		return err
	}
	if count > 0 {
		w.WriteString("\n  ")
	}

	// --all merges every page, so the server's per-page meta no longer
	// describes the result. Synthesize one covering the whole set rather than
	// omitting it, so a `jq .meta...` pipeline behaves the same with and
	// without --all.
	meta, err := output.IndentedJSON(aggregateMeta(count), "  ")
	if err != nil {
		return err
	}
	w.WriteString("],\n  \"meta\": ")
	w.Write(meta)
	w.WriteString("\n}\n")
	return w.Flush()
}

// aggregateMeta describes a fully-paged result as a single page, which is what
// --all effectively returns.
func aggregateMeta(count int) map[string]any {
	return map[string]any{
		"pagination": map[string]any{
			"total":        count,
			"count":        count,
			"per_page":     count,
			"current_page": 1,
			"total_pages":  1,
		},
	}
}

// setFilters copies the non-empty entries of filters into q. Empty means "flag
// not given": every filter here is optional, and sending a blank value would
// narrow the result set to nothing rather than leaving it alone.
func setFilters(q url.Values, filters map[string]string) {
	for key, val := range filters {
		if val != "" {
			q.Set(key, val)
		}
	}
}

// mapSort translates a friendly sort name into the API's field name for the
// given endpoint, preserving a leading "-" for descending order.
//
// The mapping is per-endpoint: the APIs and requests collections accept
// different sort fields, and sending one endpoint's field to the other is
// rejected server-side with no indication of which name was wrong.
func mapSort(in string, fields map[string]string) (string, error) {
	desc := strings.HasPrefix(in, "-")
	key := strings.TrimPrefix(in, "-")

	field, ok := fields[strings.ToLower(key)]
	if !ok {
		return "", fmt.Errorf("unknown sort %q\nValid sorts: %s (prefix with - for descending)",
			in, strings.Join(sortNames(fields), ", "))
	}
	if desc {
		return "-" + field, nil
	}
	return field, nil
}

func sortNames(fields map[string]string) []string {
	names := make([]string, 0, len(fields))
	for k := range fields {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// getSpec describes one single-record command.
//
// Single fetches share nothing with listSpec — there is no pagination, no
// --all, and the envelope is Single rather than List — so they get their own
// small helper rather than stretching the list one to fit.
type getSpec struct {
	path  string
	query url.Values

	// render turns the record into the lines of a detail view. Attributes stay
	// raw so --output json reproduces the response exactly, including the
	// fields the detail view deliberately omits.
	render func(res client.Resource[json.RawMessage]) ([]output.Field, error)
}

// runGet fetches one record and renders it in the requested format.
func runGet(cmd *cobra.Command, c *client.Client, format output.Format, spec getSpec) error {
	res, err := client.GetSingle[json.RawMessage](cmd.Context(), c, spec.path, spec.query)
	if err != nil {
		return err
	}

	if format == output.FormatJSON {
		payload := map[string]any{"data": res.Data}
		if len(res.Included) > 0 {
			payload["included"] = res.Included
		}
		return output.JSON(cmd.OutOrStdout(), payload)
	}

	fields, err := spec.render(res.Data)
	if err != nil {
		return err
	}
	return output.Fields(cmd.OutOrStdout(), fields)
}

// deref renders a nullable string, leaving the empty case to output.Dash.
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// measureText renders a Measure for display.
//
// The API reports a load time in milliseconds and a response size in kilobytes
// whatever the magnitude, so large figures are stepped up to the next unit
// here: output.Count's K/M abbreviation is for counts, and would turn 1840
// milliseconds into "1.8Kms".
func measureText(m client.Measure) string {
	switch m.Unit {
	case "milliseconds":
		if m.Value >= 1000 {
			return output.Decimal(m.Value/1000) + "s"
		}
		return output.Decimal(m.Value) + "ms"
	case "kilobytes":
		if m.Value >= 1024 {
			return output.Decimal(m.Value/1024) + " MB"
		}
		return output.Decimal(m.Value) + " KB"
	case "":
		// No unit means the response carried no measurement at all.
		return "-"
	default:
		return output.Decimal(m.Value) + " " + m.Unit
	}
}

// periodUnits are the units the API's time-period filter accepts.
//
// The filter discards a period it cannot parse and returns the query untouched
// - a malformed unit, a missing comma or a non-numeric value all yield the full
// unfiltered list rather than an error - so the value is checked here. It
// mirrors TimePeriodFilter::ALLOWED_UNITS in the platform repository.
var periodUnits = []string{"minute", "hour", "day", "week", "month"}

// normaliseTimePeriod checks a period and returns it in the exact form the
// filter parses: a lower-case unit, a comma, and a plain positive number, with
// no stray spaces. It is shared by every command whose window is a free-form
// TimePeriodFilter; the endpoints routes match a closed set instead and are
// checked separately.
//
// Checking is not enough on its own. "Day, 7" names a valid unit and a valid
// number, but sent as typed it is one of the values the filter discards, so
// what goes on the wire is the normalised form rather than the input.
func normaliseTimePeriod(period string) (string, error) {
	if period == "" {
		return "", nil
	}
	bad := fmt.Errorf("invalid period %q\nUse unit,value - for example hour,24 or day,7 (units: %s)",
		period, strings.Join(periodUnits, ", "))

	unit, value, ok := strings.Cut(period, ",")
	if !ok {
		return "", bad
	}
	unit = strings.ToLower(strings.TrimSpace(unit))
	value = strings.TrimSpace(value)

	if !slices.Contains(periodUnits, unit) {
		return "", bad
	}
	// Plain digits only. strconv would also accept "nan", "inf", exponents,
	// hex and a sign, none of which is a length of time.
	if !plainNumber.MatchString(value) {
		return "", bad
	}
	if n, err := strconv.ParseFloat(value, 64); err != nil || n <= 0 {
		return "", bad
	}
	return unit + "," + value, nil
}

var plainNumber = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
