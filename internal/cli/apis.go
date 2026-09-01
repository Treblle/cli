package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Treblle/cli/internal/client"
	"github.com/Treblle/cli/internal/output"
)

// sortFields maps the names accepted on the command line to the fields the API
// allows. Sorting on anything else is rejected by the server, so unknown values
// are caught here where the error can list the valid ones.
var sortFields = map[string]string{
	"name":         "name",
	"score":        "api_score",
	"issues":       "num_problems",
	"requests":     "num_requests",
	"latency":      "average_load_time",
	"created":      "created_at",
	"updated":      "updated_at",
	"last-request": "latest_request_at",
}

func newAPIsCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "apis",
		Short:   "Work with the APIs in a workspace",
		Aliases: []string{"api"},
	}
	cmd.AddCommand(newAPIsListCommand(app))
	return cmd
}

func newAPIsListCommand(app *App) *cobra.Command {
	var (
		search      string
		sdk         string
		apiType     string
		category    string
		environment string
		sortBy      string
		limit       int
		all         bool
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the APIs in the active workspace",
		Long: "List the APIs in the active workspace.\n\n" +
			"Table output shows a summary; --output json returns the full API response,\n" +
			"which includes fields the table omits.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			errOut := cmd.ErrOrStderr()

			c, cfg, err := app.Client()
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
			for key, val := range map[string]string{
				"filter[search]":      search,
				"filter[sdk]":         sdk,
				"filter[type]":        apiType,
				"filter[category]":    category,
				"filter[environment]": environment,
			} {
				if val != "" {
					q.Set(key, val)
				}
			}

			if sortBy != "" {
				mapped, err := mapSort(sortBy)
				if err != nil {
					return err
				}
				q.Set("sort", mapped)
			}

			if limit > 0 {
				// The API clamps limit to 100 without saying so. Returning 100
				// rows for --limit 500 would look like the whole result set.
				if limit > client.MaxPerPage && !all {
					fmt.Fprintf(errOut,
						"Note: the API caps a page at %d results, so --limit %d returns %d.\nUse --all to fetch every API.\n\n",
						client.MaxPerPage, limit, client.MaxPerPage)
				}
				q.Set("limit", strconv.Itoa(limit))
			}

			path := client.PathWorkspaceAPIs(workspace)

			// Attributes stay raw so --output json reproduces the response
			// exactly, including fields the table deliberately omits.
			var items []client.Resource[json.RawMessage]
			var page *client.List[json.RawMessage]

			if all {
				items, err = client.GetAllPages[json.RawMessage](ctx, c, path, q)
				if err != nil {
					return err
				}
			} else {
				page, err = client.GetList[json.RawMessage](ctx, c, path, q)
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
					// --all merges every page, so the server's per-page meta no
					// longer describes the result. Synthesize one covering the
					// whole set rather than omitting it, so a `jq .meta...`
					// pipeline behaves the same with and without --all.
					payload["meta"] = aggregateMeta(len(items))
				}
				return output.JSON(cmd.OutOrStdout(), payload)
			}

			if len(items) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "No APIs found in workspace %s.\n", workspace)
				return nil
			}

			if err := renderAPITable(cmd, items); err != nil {
				return err
			}

			// When a page was truncated, say so rather than letting the user
			// assume they have seen everything.
			if page != nil {
				p := page.Meta.Pagination
				if p.TotalPages > 1 {
					fmt.Fprintf(errOut, "\nShowing page %d of %d (%d APIs total). Use --all to fetch every API.\n",
						p.CurrentPage, p.TotalPages, p.Total)
				}
			}
			_ = cfg
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&search, "search", "", "filter by name or URL")
	f.StringVar(&sdk, "sdk", "", "filter by SDK (for example: laravel, express, django)")
	f.StringVar(&apiType, "type", "", "filter by API type")
	f.StringVar(&category, "category", "", "filter by category id")
	f.StringVar(&environment, "environment", "", "filter by environment id")
	f.StringVar(&sortBy, "sort", "", "sort by "+strings.Join(sortNames(), ", ")+" (prefix with - for descending)")
	f.IntVar(&limit, "limit", 0, "results per page (maximum 100)")
	f.BoolVar(&all, "all", false, "fetch every page instead of the first")

	return cmd
}

// mapSort translates a friendly sort name into the API's field name,
// preserving a leading "-" for descending order.
func mapSort(in string) (string, error) {
	desc := strings.HasPrefix(in, "-")
	key := strings.TrimPrefix(in, "-")

	field, ok := sortFields[strings.ToLower(key)]
	if !ok {
		return "", fmt.Errorf("unknown sort %q\nValid sorts: %s (prefix with - for descending)",
			in, strings.Join(sortNames(), ", "))
	}
	if desc {
		return "-" + field, nil
	}
	return field, nil
}

func sortNames() []string {
	names := make([]string, 0, len(sortFields))
	for k := range sortFields {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// renderAPITable prints the summary table.
//
// The columns are chosen deliberately. The list response carries roughly fifty
// attributes per API including api_key, one live credential per row; rendering
// the response generically would put every key in the workspace on screen. The
// full body remains available through --output json.
func renderAPITable(cmd *cobra.Command, items []client.Resource[json.RawMessage]) error {
	headers := []string{"NAME", "SDK", "REQUESTS", "SCORE", "ISSUES", "LAST REQUEST"}
	rows := make([][]string, 0, len(items))

	for _, item := range items {
		var a client.API
		if err := json.Unmarshal(item.Attributes, &a); err != nil {
			return fmt.Errorf("decoding API %s: %w", item.ID, err)
		}
		rows = append(rows, []string{
			output.Dash(a.Name),
			output.Dash(a.SDK),
			output.Count(a.TotalRequests),
			output.Dash(a.Governance.Grade),
			strconv.Itoa(a.Issues),
			output.Since(a.LatestRequestAt),
		})
	}

	return output.Table(cmd.OutOrStdout(), headers, rows)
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
