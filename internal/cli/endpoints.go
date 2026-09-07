package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Treblle/cli/internal/client"
	"github.com/Treblle/cli/internal/output"
)

// endpointSortFields maps the names accepted on the command line to the sorts
// the endpoints endpoint allows.
//
// The values are the sort's public name, not the column behind it: the API
// registers "number_of_requests" and "average_load_time" as aliases over
// computed metric columns, so those are the strings it expects on the wire.
var endpointSortFields = map[string]string{
	"path":     "path",
	"rpm":      "request_per_minute",
	"requests": "number_of_requests",
	"latency":  "average_load_time",
	"created":  "created_at",
	"updated":  "updated_at",
}

// endpointPeriods are the values the endpoints routes recognise for the metrics
// window.
//
// This one is not a filter the query builder validates: the controller reads
// filter[time_period] directly and matches it against this exact set, falling
// back to ninety days for anything else. An unrecognised period would therefore
// report ninety-day figures while appearing to honour the flag, so the value is
// checked here instead.
var endpointPeriods = []string{
	"minute,1", "minute,5",
	"hour,1", "hour,24", "hour,48", "hour,72",
	"day,1", "day,2", "day,3", "day,7", "day,14", "day,30", "day,60", "day,90", "day,180",
	"week,1", "week,2",
	"month,1", "month,2", "month,3",
}

func newEndpointsCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "endpoints",
		Short:   "Work with the endpoints discovered for an API",
		Aliases: []string{"endpoint"},
	}
	cmd.AddCommand(newEndpointsListCommand(app))
	cmd.AddCommand(newEndpointsGetCommand(app))
	return cmd
}

// requireAPI reports the missing --api in the form the other commands use.
func requireAPI(apiID, noun string) error {
	if apiID != "" {
		return nil
	}
	return fmt.Errorf("--api is required: %s are scoped per API\nRun: treblle apis list", noun)
}

// checkPeriod rejects a metrics window the API would silently widen to its
// ninety-day default.
func checkPeriod(period string) error {
	if period == "" || slices.Contains(endpointPeriods, period) {
		return nil
	}
	return fmt.Errorf("unknown period %q\nValid periods: %s",
		period, strings.Join(endpointPeriods, ", "))
}

func newEndpointsListCommand(app *App) *cobra.Command {
	var (
		apiID       string
		search      string
		method      string
		period      string
		inDocs      bool
		hasProblems bool
		zombie      bool
		sortBy      string
		limit       int
		all         bool
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the endpoints discovered for an API",
		Long: "List the endpoints discovered for an API.\n\n" +
			"Endpoints are scoped per API, so --api is required. Get an id from:\n" +
			"treblle apis list\n\n" +
			"Request counts and load times cover the --period window, which defaults\n" +
			"to the last 90 days.\n\n" +
			"Table output shows a summary; --output json returns the full API response,\n" +
			"which includes fields the table omits.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireAPI(apiID, "endpoints"); err != nil {
				return err
			}
			if err := checkPeriod(period); err != nil {
				return err
			}

			c, _, err := app.Client()
			if err != nil {
				return err
			}
			workspace, err := app.Workspace()
			if err != nil {
				return err
			}
			format, err := app.Format()
			if err != nil {
				return err
			}

			if method != "" {
				if method, err = normaliseMethods(method); err != nil {
					return err
				}
			}

			q := url.Values{}
			setFilters(q, map[string]string{
				"filter[search]":      search,
				"filter[method]":      method,
				"filter[time_period]": period,
			})

			// These three are only sent when the flag was given: their absence
			// means "no filter", which a default false would silently turn into
			// "only endpoints that are not in the docs".
			f := cmd.Flags()
			if f.Changed("in-docs") {
				q.Set("filter[included_in_docs]", strconv.FormatBool(inDocs))
			}
			if f.Changed("has-problems") {
				q.Set("filter[has_problems]", strconv.FormatBool(hasProblems))
			}
			if f.Changed("zombie") {
				// The API treats is_zombie=false as no filter at all rather than
				// as "exclude zombies", so a negated flag would quietly return
				// every endpoint.
				if !zombie {
					return fmt.Errorf("--zombie=false is not a filter the API supports\n" +
						"Omit --zombie to list every endpoint")
				}
				q.Set("filter[is_zombie]", "true")
			}

			if sortBy != "" {
				mapped, err := mapSort(sortBy, endpointSortFields)
				if err != nil {
					return err
				}
				q.Set("sort", mapped)
			}

			return runList(cmd, c, format, listSpec{
				path:         client.PathAPIEndpoints(workspace, apiID),
				query:        q,
				limit:        limit,
				all:          all,
				emptyMessage: fmt.Sprintf("No endpoints found for API %s.", apiID),
				noun:         "endpoints",
				render:       renderEndpointTable,
			})
		},
	}

	f := cmd.Flags()
	f.StringVar(&apiID, "api", "", "the API to list endpoints for, required (id from: treblle apis list)")
	f.StringVar(&search, "search", "", "filter by path")
	f.StringVar(&method, "method", "", "filter by HTTP method, comma-separated")
	f.StringVar(&period, "period", "", "metrics window, as unit,value (for example: day,7); default day,90")
	f.BoolVar(&inDocs, "in-docs", false, "only endpoints included in the docs (--in-docs=false for those excluded)")
	f.BoolVar(&hasProblems, "has-problems", false, "only endpoints with problems (--has-problems=false for those without)")
	f.BoolVar(&zombie, "zombie", false, "only zombie endpoints (no traffic in 30 days)")
	f.StringVar(&sortBy, "sort", "", "sort by "+strings.Join(sortNames(endpointSortFields), ", ")+" (prefix with - for descending)")
	f.IntVar(&limit, "limit", 0, "results per page (maximum 100)")
	f.BoolVar(&all, "all", false, "fetch every page instead of the first")

	return cmd
}

func newEndpointsGetCommand(app *App) *cobra.Command {
	var (
		apiID  string
		period string
	)

	cmd := &cobra.Command{
		Use:     "get <endpoint-id>",
		Short:   "Show one endpoint",
		Aliases: []string{"show"},
		Long: "Show one endpoint.\n\n" +
			"Endpoints are scoped per API, so --api is required. Get ids from:\n" +
			"treblle endpoints list --api <id>\n\n" +
			"The detail view shows a summary; the request and response schemas and the\n" +
			"traffic sparkline are available through --output json.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireAPI(apiID, "endpoints"); err != nil {
				return err
			}
			if err := checkPeriod(period); err != nil {
				return err
			}

			c, _, err := app.Client()
			if err != nil {
				return err
			}
			workspace, err := app.Workspace()
			if err != nil {
				return err
			}
			format, err := app.Format()
			if err != nil {
				return err
			}

			q := url.Values{}
			setFilters(q, map[string]string{"filter[time_period]": period})

			return runGet(cmd, c, format, getSpec{
				path:   client.PathAPIEndpoint(workspace, apiID, args[0]),
				query:  q,
				render: renderEndpointDetail,
			})
		},
	}

	f := cmd.Flags()
	f.StringVar(&apiID, "api", "", "the API the endpoint belongs to, required (id from: treblle apis list)")
	f.StringVar(&period, "period", "", "metrics window, as unit,value (for example: day,7); default day,90")

	return cmd
}

// renderEndpointTable prints the summary table.
//
// As elsewhere the columns are an explicit list: the response also carries
// graph_data and the request and response schemas, which run to kilobytes each
// and belong in --output json rather than in a terminal column.
func renderEndpointTable(cmd *cobra.Command, items []client.Resource[json.RawMessage]) error {
	headers := []string{"METHOD", "PATH", "REQUESTS", "AVG LOAD TIME", "IN DOCS", "UPDATED"}
	rows := make([][]string, 0, len(items))

	for _, item := range items {
		var e client.Endpoint
		if err := json.Unmarshal(item.Attributes, &e); err != nil {
			return fmt.Errorf("decoding endpoint %s: %w", item.ID, err)
		}
		rows = append(rows, []string{
			output.Dash(strings.ToUpper(e.Method)),
			output.Dash(e.Path),
			output.Number(e.NumberOfRequests),
			measureText(e.AverageLoadTime),
			output.Bool(e.IncludeInDocs),
			output.Since(e.UpdatedAt),
		})
	}

	return output.Table(cmd.OutOrStdout(), headers, rows)
}

func renderEndpointDetail(res client.Resource[json.RawMessage]) ([]output.Field, error) {
	var e client.Endpoint
	if err := json.Unmarshal(res.Attributes, &e); err != nil {
		return nil, fmt.Errorf("decoding endpoint %s: %w", res.ID, err)
	}

	return []output.Field{
		{Label: "ID", Value: output.Dash(res.ID)},
		{Label: "Method", Value: output.Dash(strings.ToUpper(e.Method))},
		{Label: "Path", Value: output.Dash(e.Path)},
		{Label: "Alias", Value: output.Dash(e.Alias)},
		{Label: "API", Value: output.Dash(e.APIName)},
		{Label: "Description", Value: output.Dash(e.Description)},
		{Label: "Requests", Value: output.Number(e.NumberOfRequests) + changeText(e.NumberOfRequestsChange)},
		{Label: "Avg load time", Value: measureText(e.AverageLoadTime) + changeText(e.AverageLoadTimeChange)},
		{Label: "In docs", Value: output.Bool(e.IncludeInDocs)},
		{Label: "Muted", Value: output.Bool(e.IsMuted)},
		{Label: "Zombie", Value: output.Bool(e.IsZombie)},
		{Label: "Updated", Value: output.Since(e.UpdatedAt)},
	}, nil
}

// changeText renders a period-over-period change as a suffix, and renders
// nothing when the figure did not move.
func changeText(pct float64) string {
	if pct == 0 {
		return ""
	}
	sign := "+"
	if pct < 0 {
		sign = ""
	}
	return fmt.Sprintf(" (%s%s%%)", sign, output.Decimal(pct))
}
