package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Treblle/cli/internal/client"
	"github.com/Treblle/cli/internal/output"
)

// Scoring is two reports, not one with a mode: design-time scores the
// uploaded specification, run-time scores observed traffic. The API keeps them
// as separate endpoints under an API, so the CLI keeps them as sibling
// subcommands rather than folding either into another group.
func newScoreCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "score",
		Short: "Score an API's specification or its observed traffic",
		Long: "Score an API against Treblle's rules.\n\n" +
			"design-time scores the uploaded OpenAPI specification.\n" +
			"run-time scores the traffic Treblle has observed.",
	}
	cmd.AddCommand(newScoreDesignTimeCommand(app))
	cmd.AddCommand(newScoreRunTimeCommand(app))
	return cmd
}

// newLegacyGovernanceCommand keeps "treblle governance", the name this group
// had up to v1.2.0, working for the pipelines already written against it. It
// is hidden so help and completion only offer "score".
func newLegacyGovernanceCommand(app *App) *cobra.Command {
	cmd := newScoreCommand(app)
	cmd.Use = "governance"
	cmd.Aliases = []string{"gov"}
	cmd.Hidden = true
	return cmd
}

func newScoreDesignTimeCommand(app *App) *cobra.Command {
	var (
		apiID       string
		specVersion string
		showTests   bool
		failUnder   float64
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
			if err := requireAPI(apiID, "score reports"); err != nil {
				return err
			}
			c, workspace, format, err := app.resolve()
			if err != nil {
				return err
			}

			q := url.Values{}
			setFilters(q, map[string]string{"filter[spec_version]": specVersion})

			gate := newScoreGate(cmd, failUnder)
			if err := gate.validate(); err != nil {
				return err
			}

			g, raw, err := fetchScore(cmd, c, client.PathAPIDesignTimeGovernance(workspace, apiID), q)
			if err != nil {
				return err
			}

			// The report is printed first and judged second, so a failing gate
			// still leaves the reader - and the CI log - the numbers behind it.
			if err := reportScore(cmd, g, raw, format, showTests,
				fmt.Sprintf("No specification has been uploaded for API %s, so there is nothing to score.\nRun: treblle specs upload <file> --api %s",
					apiID, apiID),
				[]output.Field{
					{Label: "Spec version", Value: output.Dash(deref(g.SpecVersion))},
					{Label: "Uploaded", Value: output.Since(g.SpecUploadedAt)},
				}); err != nil {
				return err
			}

			return gate.check(cmd, g, format,
				fmt.Sprintf("no specification has been uploaded for API %s, so it cannot meet a score threshold", apiID))
		},
	}

	f := cmd.Flags()
	f.StringVar(&apiID, "api", "", "the API to report on, required (id from: treblle apis list)")
	f.StringVar(&specVersion, "spec-version", "", "report on a specific specification version instead of the default")
	f.BoolVar(&showTests, "tests", false, "list the failing and warning tests in full")
	f.Float64Var(&failUnder, "fail-under", 0,
		"exit 2 if the overall score is below this percentage (0-100);\nan API with no specification fails too, since it cannot meet a threshold")

	return cmd
}

func newScoreRunTimeCommand(app *App) *cobra.Command {
	var (
		apiID     string
		period    string
		showTests bool
		failUnder float64
	)

	cmd := &cobra.Command{
		Use:     "run-time",
		Short:   "Score an API against its observed traffic",
		Aliases: []string{"runtime"},
		Long: "Score an API against the traffic Treblle has observed.\n\n" +
			"--period selects the window of scoring runs to report on, defaulting\n" +
			"to the last 7 days. Use --tests to list the individual findings.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireAPI(apiID, "score reports"); err != nil {
				return err
			}
			period, err := normaliseTimePeriod(period)
			if err != nil {
				return err
			}
			c, workspace, format, err := app.resolve()
			if err != nil {
				return err
			}

			q := url.Values{}
			setFilters(q, map[string]string{"filter[time_period]": period})

			gate := newScoreGate(cmd, failUnder)
			if err := gate.validate(); err != nil {
				return err
			}

			g, raw, err := fetchScore(cmd, c, client.PathAPIRunTimeGovernance(workspace, apiID), q)
			if err != nil {
				return err
			}

			if err := reportScore(cmd, g, raw, format, showTests,
				fmt.Sprintf("No run-time score has been recorded for API %s in this period, so there is nothing to report.", apiID),
				[]output.Field{
					{Label: "Last checked", Value: output.Since(g.LastCheckedAt)},
				}); err != nil {
				return err
			}

			return gate.check(cmd, g, format,
				fmt.Sprintf("no run-time score has been recorded for API %s in this period, so it cannot meet a score threshold", apiID))
		},
	}

	f := cmd.Flags()
	f.StringVar(&apiID, "api", "", "the API to report on, required (id from: treblle apis list)")
	f.StringVar(&period, "period", "", "window to report on, as unit,value (for example: day,7); default day,7")
	f.BoolVar(&showTests, "tests", false, "list the failing and warning tests in full")
	f.Float64Var(&failUnder, "fail-under", 0,
		"exit 2 if the overall score is below this percentage (0-100);\nan API with no traffic scored in --period fails too, since it cannot meet a threshold")

	return cmd
}

// fetchScore reads a report, returning both the decoded form and the raw
// record so --output json can reproduce the response exactly.
func fetchScore(cmd *cobra.Command, c *client.Client, path string, q url.Values) (client.GovernanceReport, client.Resource[json.RawMessage], error) {
	var g client.GovernanceReport

	res, err := client.GetSingle[json.RawMessage](cmd.Context(), c, path, q)
	if err != nil {
		return g, client.Resource[json.RawMessage]{}, err
	}
	if err := json.Unmarshal(res.Data.Attributes, &g); err != nil {
		return g, client.Resource[json.RawMessage]{}, fmt.Errorf("decoding score report: %w", err)
	}
	return g, res.Data, nil
}

// reportScore writes the report in the requested format: the response
// verbatim under --output json, otherwise the rendered summary, or unscored
// when the API answered with no categories at all.
//
// It prints and nothing more. The pass/fail decision is the gate's, and runs
// after this, so a report that fails a threshold is still shown in full rather
// than replaced by the error.
func reportScore(
	cmd *cobra.Command,
	g client.GovernanceReport,
	raw client.Resource[json.RawMessage],
	format output.Format,
	showTests bool,
	unscored string,
	subject []output.Field,
) error {
	if format == output.FormatJSON {
		return output.JSON(cmd.OutOrStdout(), map[string]any{"data": raw})
	}

	// An API that has never been scored is answered with a zero score and an
	// "F" rather than an error, which would otherwise read as a real failing
	// grade.
	if len(g.Categories) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), unscored)
		return nil
	}

	return renderScore(cmd, g, showTests, subject)
}

// scoreGate turns a report into an exit code, so a score can be a
// build step rather than something a human reads. It is off unless --fail-under
// was given: the reports stay readable by hand, and only a pipeline that asks
// for a threshold can fail on one.
type scoreGate struct {
	min float64
	set bool
}

func newScoreGate(cmd *cobra.Command, min float64) scoreGate {
	// Changed, not a zero check: --fail-under 0 is a deliberate (if weak) gate,
	// and it still has to fail an API that was never scored at all.
	return scoreGate{min: min, set: cmd.Flags().Changed("fail-under")}
}

func (gate scoreGate) validate() error {
	if !gate.set {
		return nil
	}
	if gate.min < 0 || gate.min > 100 {
		return fmt.Errorf("--fail-under takes a percentage between 0 and 100, got %s", output.Decimal(gate.min))
	}
	return nil
}

// check reports the verdict. unscored explains why a report with no categories
// cannot meet a threshold - the case that matters most, since an API with no
// specification scores zero and would otherwise pass a gate silently.
func (gate scoreGate) check(cmd *cobra.Command, g client.GovernanceReport, format output.Format, unscored string) error {
	if !gate.set {
		return nil
	}
	if len(g.Categories) == 0 {
		return &verdictError{code: exitVerdict, err: errors.New(unscored)}
	}
	if g.Score < gate.min {
		return &verdictError{code: exitVerdict, err: fmt.Errorf(
			"score %s%% is below the required %s%%",
			output.Decimal(g.Score), output.Decimal(gate.min))}
	}
	// Confirming a met threshold is worth a line in a build log, but only in
	// table output: --output json must stay parseable on stdout.
	if format != output.FormatJSON {
		fmt.Fprintf(cmd.OutOrStdout(), "\nScore %s%% meets the required %s%%.\n",
			output.Decimal(g.Score), output.Decimal(gate.min))
	}
	return nil
}

// renderScore prints the summary, the per-category breakdown, and - behind
// --tests - the findings. subject names what was scored, which differs between
// the two reports.
func renderScore(cmd *cobra.Command, g client.GovernanceReport, showTests bool, subject []output.Field) error {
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
			fmt.Fprintf(out, "\n%s - %s: %s\n",
				output.Sanitize(cat.Title), output.Sanitize(strings.ToUpper(t.Status)), output.Sanitize(t.Title))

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
