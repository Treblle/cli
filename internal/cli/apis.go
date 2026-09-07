package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Treblle/cli/internal/client"
	"github.com/Treblle/cli/internal/output"
)

// apiSortFields maps the names accepted on the command line to the fields the
// APIs endpoint allows. Sorting on anything else is rejected by the server, so
// unknown values are caught here where the error can list the valid ones.
var apiSortFields = map[string]string{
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
			setFilters(q, map[string]string{
				"filter[search]":      search,
				"filter[sdk]":         sdk,
				"filter[type]":        apiType,
				"filter[category]":    category,
				"filter[environment]": environment,
			})

			if sortBy != "" {
				mapped, err := mapSort(sortBy, apiSortFields)
				if err != nil {
					return err
				}
				q.Set("sort", mapped)
			}

			return runList(cmd, c, format, listSpec{
				path:         client.PathWorkspaceAPIs(workspace),
				query:        q,
				limit:        limit,
				all:          all,
				emptyMessage: fmt.Sprintf("No APIs found in workspace %s.", workspace),
				noun:         "APIs",
				render:       renderAPITable,
			})
		},
	}

	f := cmd.Flags()
	f.StringVar(&search, "search", "", "filter by name or URL")
	f.StringVar(&sdk, "sdk", "", "filter by SDK (for example: laravel, express, django)")
	f.StringVar(&apiType, "type", "", "filter by API type")
	f.StringVar(&category, "category", "", "filter by category id")
	f.StringVar(&environment, "environment", "", "filter by environment id")
	f.StringVar(&sortBy, "sort", "", "sort by "+strings.Join(sortNames(apiSortFields), ", ")+" (prefix with - for descending)")
	f.IntVar(&limit, "limit", 0, "results per page (maximum 100)")
	f.BoolVar(&all, "all", false, "fetch every page instead of the first")

	return cmd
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
