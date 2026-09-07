package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Treblle/cli/internal/client"
	"github.com/Treblle/cli/internal/output"
)

// Governance is two reports, not one with a mode: design-time scores the
// uploaded specification, run-time scores observed traffic. The API keeps them
// as separate endpoints under an API, so the CLI keeps them as sibling
// subcommands rather than folding either into another group.
func newGovernanceCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "governance",
		Short:   "Score an API against Treblle's governance rules",
		Aliases: []string{"gov"},
		Long: "Score an API against Treblle's governance rules.\n\n" +
			"design-time scores the uploaded OpenAPI specification.\n" +
			"run-time scores the traffic Treblle has observed.",
	}
	cmd.AddCommand(newGovernanceDesignTimeCommand(app))
	cmd.AddCommand(newGovernanceRunTimeCommand(app))
	return cmd
}

func newGovernanceDesignTimeCommand(app *App) *cobra.Command {
	var (
		apiID       string
		specVersion string
		showTests   bool
	)

	cmd := &cobra.Command{
		Use:     "design-time",
		Short:   "Score an API's uploaded specification",
		Aliases: []string{"design", "spec"},
		Long: "Score an API's uploaded OpenAPI specification.\n\n" +
			"Without --spec-version this reports on the API's default specification.\n" +
			"Use --tests to list the individual findings.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireAPI(apiID, "governance reports"); err != nil {
				return err
			}
			c, workspace, format, err := app.resolve()
			if err != nil {
				return err
			}

			q := url.Values{}
			setFilters(q, map[string]string{"filter[spec_version]": specVersion})

			g, raw, err := fetchGovernance(cmd, c, client.PathAPIDesignTimeGovernance(workspace, apiID), q)
			if err != nil {
				return err
			}
			if format == output.FormatJSON {
				return output.JSON(cmd.OutOrStdout(), map[string]any{"data": raw})
			}

			// An API with no specification is answered with a zero score and an
			// "F" rather than an error, which would otherwise read as a real
			// failing grade.
			if len(g.Categories) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(),
					"No specification has been uploaded for API %s, so there is nothing to score.\nRun: treblle specs upload <file> --api %s\n",
					apiID, apiID)
				return nil
			}

			return renderGovernance(cmd, g, showTests, []output.Field{
				{Label: "Spec version", Value: output.Dash(deref(g.SpecVersion))},
				{Label: "Uploaded", Value: output.Since(g.SpecUploadedAt)},
			})
		},
	}

	f := cmd.Flags()
	f.StringVar(&apiID, "api", "", "the API to report on, required (id from: treblle apis list)")
	f.StringVar(&specVersion, "spec-version", "", "report on a specific specification version instead of the default")
	f.BoolVar(&showTests, "tests", false, "list the failing and warning tests in full")

	return cmd
}

func newGovernanceRunTimeCommand(app *App) *cobra.Command {
	var (
		apiID     string
		period    string
		showTests bool
	)

	cmd := &cobra.Command{
		Use:     "run-time",
		Short:   "Score an API against its observed traffic",
		Aliases: []string{"runtime"},
		Long: "Score an API against the traffic Treblle has observed.\n\n" +
			"--period selects the window of governance runs to report on, defaulting\n" +
			"to the last 7 days. Use --tests to list the individual findings.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireAPI(apiID, "governance reports"); err != nil {
				return err
			}
			if err := checkTimePeriod(period); err != nil {
				return err
			}
			c, workspace, format, err := app.resolve()
			if err != nil {
				return err
			}

			q := url.Values{}
			setFilters(q, map[string]string{"filter[time_period]": period})

			g, raw, err := fetchGovernance(cmd, c, client.PathAPIRunTimeGovernance(workspace, apiID), q)
			if err != nil {
				return err
			}
			if format == output.FormatJSON {
				return output.JSON(cmd.OutOrStdout(), map[string]any{"data": raw})
			}

			// As with design-time, an API that has never been scored comes back
			// as a zero rather than as an error.
			if len(g.Categories) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(),
					"No run-time governance has been recorded for API %s in this period, so there is nothing to score.\n",
					apiID)
				return nil
			}

			return renderGovernance(cmd, g, showTests, []output.Field{
				{Label: "Last checked", Value: output.Since(g.LastCheckedAt)},
			})
		},
	}

	f := cmd.Flags()
	f.StringVar(&apiID, "api", "", "the API to report on, required (id from: treblle apis list)")
	f.StringVar(&period, "period", "", "window to report on, as unit,value (for example: day,7); default day,7")
	f.BoolVar(&showTests, "tests", false, "list the failing and warning tests in full")

	return cmd
}

// fetchGovernance reads a report, returning both the decoded form and the raw
// record so --output json can reproduce the response exactly.
func fetchGovernance(cmd *cobra.Command, c *client.Client, path string, q url.Values) (client.GovernanceReport, client.Resource[json.RawMessage], error) {
	var g client.GovernanceReport

	res, err := client.GetSingle[json.RawMessage](cmd.Context(), c, path, q)
	if err != nil {
		return g, client.Resource[json.RawMessage]{}, err
	}
	if err := json.Unmarshal(res.Data.Attributes, &g); err != nil {
		return g, client.Resource[json.RawMessage]{}, fmt.Errorf("decoding governance report: %w", err)
	}
	return g, res.Data, nil
}

// renderGovernance prints the summary, the per-category breakdown, and - behind
// --tests - the findings. subject names what was scored, which differs between
// the two reports.
func renderGovernance(cmd *cobra.Command, g client.GovernanceReport, showTests bool, subject []output.Field) error {
	out := cmd.OutOrStdout()

	summary := append([]output.Field{
		{Label: "Grade", Value: output.Dash(g.Grade)},
		{Label: "Score", Value: output.Decimal(g.Score) + "%"},
	}, subject...)
	if err := output.Fields(out, summary); err != nil {
		return err
	}
	fmt.Fprintln(out)

	headers := []string{"CATEGORY", "GRADE", "SCORE", "TESTS", "FAILING"}
	rows := make([][]string, 0, len(g.Categories))
	totalFailing := 0

	for _, cat := range g.Categories {
		failing := countFailing(cat.Tests)
		totalFailing += failing
		rows = append(rows, []string{
			output.Dash(cat.Title),
			output.Dash(cat.Grade),
			output.Decimal(cat.Score) + "%",
			output.Count(len(cat.Tests)),
			output.Count(failing),
		})
	}
	if err := output.Table(out, headers, rows); err != nil {
		return err
	}

	// Both paths say where things stand: a table of grades with no verdict
	// leaves a piped log ambiguous about whether anything failed.
	if totalFailing == 0 {
		fmt.Fprintln(out, "\nEvery test passed.")
		return nil
	}

	if !showTests {
		fmt.Fprintf(cmd.ErrOrStderr(),
			"\n%d test(s) did not pass. See them with --tests.\n", totalFailing)
		return nil
	}

	for _, cat := range g.Categories {
		for _, t := range cat.Tests {
			if !isFailing(t.Status) {
				continue
			}
			fmt.Fprintf(out, "\n%s - %s: %s\n", cat.Title, strings.ToUpper(t.Status), t.Title)

			// Collected and rendered in one call so the labels align with each
			// other; a field the report did not supply is dropped rather than
			// shown as an empty row.
			var lines []output.Field
			for _, line := range []output.Field{
				{Label: "  Description", Value: t.Description},
				{Label: "  Reason", Value: t.Reason},
				{Label: "  Remediation", Value: t.Remediation},
			} {
				if strings.TrimSpace(line.Value) != "" {
					lines = append(lines, line)
				}
			}
			if t.LocationsCount > 0 {
				lines = append(lines, output.Field{Label: "  Locations", Value: output.Count(t.LocationsCount)})
			}
			if err := output.Fields(out, lines); err != nil {
				return err
			}
		}
	}
	return nil
}

// isFailing reports whether a test result is one the report attaches findings
// to. The API marks these "Fail" and "Warn".
func isFailing(status string) bool {
	switch strings.ToLower(status) {
	case "fail", "warn":
		return true
	}
	return false
}

func countFailing(tests []client.GovernanceTest) int {
	n := 0
	for _, t := range tests {
		if isFailing(t.Status) {
			n++
		}
	}
	return n
}
