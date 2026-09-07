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

// requestSortFields maps the names accepted on the command line to the fields
// the requests endpoint allows. They differ from the APIs endpoint's fields,
// and sending one endpoint's field to the other is rejected server-side without
// saying which name was wrong, so the mapping is per-endpoint.
var requestSortFields = map[string]string{
	"created":  "created_at",
	"path":     "path",
	"method":   "method",
	"endpoint": "endpoint_id",
	"latency":  "load_time",
	"threat":   "threat_level",
	"device":   "device",
	"location": "location",
}

// httpMethods is the set the requests endpoint accepts. An unknown method
// raises a server-side error rather than being ignored, but the message does not
// list the alternatives, so it is caught here where it can - the same reason
// mapSort validates sort names.
var httpMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}

// normaliseMethods upper-cases each comma-separated method and rejects unknown
// ones. Comma-separated values are split into a list by the API's query parser,
// so a filter may name several methods.
func normaliseMethods(in string) (string, error) {
	parts := strings.Split(in, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		m := strings.ToUpper(strings.TrimSpace(p))
		if m == "" {
			continue
		}
		if !slices.Contains(httpMethods, m) {
			return "", fmt.Errorf("unknown HTTP method %q\nValid methods: %s",
				strings.TrimSpace(p), strings.Join(httpMethods, ", "))
		}
		out = append(out, m)
	}
	return strings.Join(out, ","), nil
}

// periodUnits are the units the requests endpoint's time filter accepts.
//
// The filter discards a period it cannot parse and returns the query untouched
// - a malformed unit, a missing comma or a non-numeric value all yield the full
// unfiltered list rather than an error - so the value is checked here. It
// mirrors TimePeriodFilter::ALLOWED_UNITS in the platform repository.
var periodUnits = []string{"minute", "hour", "day", "week", "month"}

// checkRequestPeriod rejects a period the filter would silently discard.
func checkRequestPeriod(period string) error {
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

// searchMinLength mirrors the endpoint's minimum search term length.
//
// A shorter term is discarded server-side rather than rejected, so the response
// would be an unfiltered list that looks filtered. This catches it here instead.
// It mirrors RequestController::SEARCH_MIN_LENGTH in the platform repository;
// it is a copy rather than a derivation, so it needs updating if that changes.
const searchMinLength = 3

func newRequestsCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "requests",
		Short:   "Work with the requests logged for an API",
		Aliases: []string{"request"},
	}
	cmd.AddCommand(newRequestsListCommand(app))
	cmd.AddCommand(newRequestsGetCommand(app))
	return cmd
}

func newRequestsListCommand(app *App) *cobra.Command {
	var (
		apiID    string
		search   string
		status   string
		method   string
		endpoint string
		period   string
		user     string
		sortBy   string
		limit    int
		all      bool
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the requests logged for an API",
		Long: "List the requests logged for one API, newest first.\n\n" +
			"Requests are scoped per API, so --api is required. Get an id from:\n" +
			"treblle apis list\n\n" +
			"The endpoint defines no default order, so --sort defaults to -created.\n\n" +
			"Table output shows a summary; --output json returns the full API response,\n" +
			"which includes fields the table omits.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if apiID == "" {
				return fmt.Errorf("--api is required: requests are scoped per API\n" +
					"Run: treblle apis list")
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

			if err := checkRequestPeriod(period); err != nil {
				return err
			}

			if n := len(strings.TrimSpace(search)); n > 0 && n < searchMinLength {
				return fmt.Errorf("--search needs at least %d characters\n"+
					"Shorter terms are ignored by the API, which would return every request as if it matched",
					searchMinLength)
			}

			if method != "" {
				if method, err = normaliseMethods(method); err != nil {
					return err
				}
			}

			q := url.Values{}
			// The filter names here are the ones the endpoints actually accept,
			// taken from the controllers rather than from api/openapi.json, which
			// documents "http_code" and "endpoint_id" for filters the server
			// registers as "http_codes" and "endpoints". The distinction matters:
			// the API is configured to ignore an unrecognised filter rather than
			// reject it, so a wrong name returns an unfiltered list silently.
			setFilters(q, map[string]string{
				"filter[search]":           search,
				"filter[http_codes]":       status,
				"filter[method]":           method,
				"filter[endpoints]":        endpoint,
				"filter[time_period]":      period,
				"filter[external_user_id]": user,
			})

			// Unlike the APIs endpoint, neither requests endpoint declares a
			// default sort, so the order is whatever the paginator's keyset
			// happens to produce. A request log in arbitrary order is not much
			// use, so ask for newest-first unless the user chose otherwise.
			mappedSort := "-created_at"
			if sortBy != "" {
				mappedSort, err = mapSort(sortBy, requestSortFields)
				if err != nil {
					return err
				}
			}
			q.Set("sort", mappedSort)

			return runList(cmd, c, format, listSpec{
				path:         client.PathAPIRequests(workspace, apiID),
				query:        q,
				limit:        limit,
				all:          all,
				emptyMessage: fmt.Sprintf("No requests found for API %s.", apiID),
				noun:         "requests",
				render:       renderRequestTable,
			})
		},
	}

	f := cmd.Flags()
	f.StringVar(&apiID, "api", "", "the API to list requests for, required (id from: treblle apis list)")
	f.StringVar(&search, "search", "", "filter by path (at least 3 characters)")
	f.StringVar(&status, "status", "", "filter by status code; comma-separated, and 4xx-style classes are accepted")
	f.StringVar(&method, "method", "", "filter by HTTP method (for example: GET, POST)")
	f.StringVar(&endpoint, "endpoint", "", "filter by endpoint id (comma-separated)")
	f.StringVar(&period, "period", "", "filter by time period, as unit,value (for example: hour,24 or day,7)")
	f.StringVar(&user, "user", "", "filter by external user id")
	f.StringVar(&sortBy, "sort", "", "sort by "+strings.Join(sortNames(requestSortFields), ", ")+" (prefix with - for descending) (default \"-created\")")
	f.IntVar(&limit, "limit", 0, "results per page (maximum 100)")
	f.BoolVar(&all, "all", false, "fetch every page instead of the first")

	return cmd
}

// renderRequestTable prints the summary table.
//
// As with the APIs table the columns are an explicit list rather than every
// attribute: the response carries ip_address and external_user_id, and a
// request log is the one place the CLI could print end-user PII onto a shared
// screen. Both stay reachable through --output json.
func renderRequestTable(cmd *cobra.Command, items []client.Resource[json.RawMessage]) error {
	headers := []string{"METHOD", "PATH", "STATUS", "LOAD TIME", "SIZE", "WHEN"}
	rows := make([][]string, 0, len(items))

	for _, item := range items {
		var r client.Request
		if err := json.Unmarshal(item.Attributes, &r); err != nil {
			return fmt.Errorf("decoding request %s: %w", item.ID, err)
		}
		rows = append(rows, []string{
			// The API returns the enum name ("Post"); HTTP methods read as
			// upper case everywhere else.
			output.Dash(strings.ToUpper(r.Method)),
			output.Dash(r.Path),
			statusText(r.HTTPCode),
			measureText(r.LoadTime),
			measureText(r.ResponseSize),
			output.Since(r.CreatedAt),
		})
	}

	return output.Table(cmd.OutOrStdout(), headers, rows)
}

// statusText renders a status code, treating a zero as absent rather than
// printing "0", which is not a status any request can have.
func statusText(code int) string {
	if code == 0 {
		return "-"
	}
	return strconv.Itoa(code)
}

func newRequestsGetCommand(app *App) *cobra.Command {
	var apiID string

	cmd := &cobra.Command{
		Use:     "get <request-id>",
		Short:   "Show one logged request",
		Aliases: []string{"show"},
		Long: "Show one logged request.\n\n" +
			"Requests are scoped per API, so --api is required. Get ids from:\n" +
			"treblle requests list --api <id>\n\n" +
			"The detail view shows the request's identity and timing. The captured\n" +
			"headers and bodies are available through --output json.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if apiID == "" {
				return fmt.Errorf("--api is required: requests are scoped per API\n" +
					"Run: treblle apis list")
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

			return runGet(cmd, c, format, getSpec{
				path:   client.PathAPIRequest(workspace, apiID, args[0]),
				render: renderRequestDetail,
			})
		},
	}

	cmd.Flags().StringVar(&apiID, "api", "", "the API the request belongs to, required (id from: treblle apis list)")
	return cmd
}

// renderRequestDetail lists one request's fields.
//
// Unlike the list table this does show ip_address and external_user_id: the
// user named this one record, so its origin is the point of the view rather
// than incidental PII across a screenful of rows. What stays out is the
// captured traffic itself - request_data, request, response, server, queries,
// security_data and log_file - which routinely carries Authorization headers
// and cookies. Those remain available through --output json.
func renderRequestDetail(res client.Resource[json.RawMessage]) ([]output.Field, error) {
	var r client.Request
	if err := json.Unmarshal(res.Attributes, &r); err != nil {
		return nil, fmt.Errorf("decoding request %s: %w", res.ID, err)
	}

	return []output.Field{
		{Label: "ID", Value: output.Dash(res.ID)},
		{Label: "Method", Value: output.Dash(strings.ToUpper(r.Method))},
		{Label: "Path", Value: output.Dash(r.Path)},
		{Label: "Endpoint", Value: output.Dash(r.EndpointPath)},
		{Label: "URL", Value: output.Dash(r.RequestURL)},
		{Label: "Status", Value: statusText(r.HTTPCode)},
		{Label: "Load time", Value: measureText(r.LoadTime)},
		{Label: "Response size", Value: measureText(r.ResponseSize)},
		{Label: "When", Value: output.Since(r.CreatedAt)},
		{Label: "Source", Value: output.Dash(r.Source)},
		{Label: "Device", Value: output.Dash(r.Device)},
		{Label: "App", Value: output.Dash(r.AppName)},
		{Label: "Authenticated", Value: output.Bool(r.HasAuth)},
		{Label: "Threat level", Value: output.Dash(deref(r.ThreatLevel))},
		{Label: "Location", Value: output.Dash(deref(r.Location))},
		{Label: "IP address", Value: output.Dash(deref(r.IPAddress))},
		{Label: "External user", Value: output.Dash(deref(r.ExternalUserID))},
		{Label: "Trace id", Value: output.Dash(deref(r.ExternalTagID))},
	}, nil
}
