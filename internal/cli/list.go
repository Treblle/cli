package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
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
// Every list the CLI offers has to do the same four things around the actual
// request: warn that the server clamps --limit, merge pages for --all, emit the
// response verbatim for --output json, and say so when a page was truncated.
// Keeping that here means a new list command supplies only its path, its query
// and its table.
type listSpec struct {
	path  string
	query url.Values
	limit int
	all   bool

	// emptyMessage is printed instead of a table when the result set is empty.
	emptyMessage string
	// noun names the records in the "showing page 1 of 3" note, e.g. "APIs".
	noun string
	// render draws the table. Attributes stay raw so --output json can
	// reproduce the response exactly, including the fields the table omits.
	render func(cmd *cobra.Command, items []client.Resource[json.RawMessage]) error
}

// runList performs the request and renders it in the requested format.
func runList(cmd *cobra.Command, c *client.Client, format output.Format, spec listSpec) error {
	ctx := cmd.Context()
	errOut := cmd.ErrOrStderr()

	q := spec.query
	if q == nil {
		q = url.Values{}
	}

	if spec.limit > 0 {
		// The API clamps limit to 100 without saying so. Returning 100 rows for
		// --limit 500 would look like the whole result set.
		if spec.limit > client.MaxPerPage && !spec.all {
			fmt.Fprintf(errOut,
				"Note: the API caps a page at %d results, so --limit %d returns %d.\nUse --all to fetch every page.\n\n",
				client.MaxPerPage, spec.limit, client.MaxPerPage)
		}
		q.Set("limit", fmt.Sprintf("%d", spec.limit))
	}

	var (
		items []client.Resource[json.RawMessage]
		page  *client.List[json.RawMessage]
		err   error
	)

	if spec.all {
		items, err = client.GetAllPages[json.RawMessage](ctx, c, spec.path, q)
		if err != nil {
			return err
		}
	} else {
		page, err = client.GetList[json.RawMessage](ctx, c, spec.path, q)
		if err != nil {
			return err
		}
		items = page.Data
	}

	if format == output.FormatJSON {
		payload := map[string]any{"data": items}
		if page != nil {
			payload["meta"] = page.Meta
			payload["links"] = page.Links
		} else {
			// --all merges every page, so the server's per-page meta no longer
			// describes the result. Synthesize one covering the whole set rather
			// than omitting it, so a `jq .meta...` pipeline behaves the same with
			// and without --all.
			payload["meta"] = aggregateMeta(len(items))
		}
		return output.JSON(cmd.OutOrStdout(), payload)
	}

	if len(items) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), spec.emptyMessage)
		return nil
	}

	if err := spec.render(cmd, items); err != nil {
		return err
	}

	// When a page was truncated, say so rather than letting the user assume
	// they have seen everything.
	if page != nil {
		p := page.Meta.Pagination
		if p.TotalPages > 1 {
			fmt.Fprintf(errOut, "\nShowing page %d of %d (%d %s total). Use --all to fetch every page.\n",
				p.CurrentPage, p.TotalPages, p.Total, spec.noun)
		}
	}
	return nil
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
		return output.JSON(cmd.OutOrStdout(), map[string]any{"data": res.Data})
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

// checkTimePeriod rejects a period the filter would silently discard. It is
// shared by every command whose window is a free-form TimePeriodFilter; the
// endpoints routes match a closed set instead and are checked separately.
func checkTimePeriod(period string) error {
	if period == "" {
		return nil
	}
	bad := fmt.Errorf("invalid period %q\nUse unit,value - for example hour,24 or day,7 (units: %s)",
		period, strings.Join(periodUnits, ", "))

	parts := strings.Split(period, ",")
	if len(parts) != 2 {
		return bad
	}
	if !slices.Contains(periodUnits, strings.ToLower(strings.TrimSpace(parts[0]))) {
		return bad
	}
	if _, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64); err != nil {
		return bad
	}
	return nil
}
