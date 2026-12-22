package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Treblle/cli/internal/client"
	"github.com/Treblle/cli/internal/output"
)

// The upload limits the API enforces. They mirror
// UploadSpecificationRequest::MAX_FILE_SIZE and Api::SUPPORTED_FILE_MIME_TYPES
// in the platform repository; they are copies rather than derivations, so they
// need updating if those change.
//
// They are checked here only to fail before sending up to 15MB over the wire.
// Everything about the document itself - the OpenAPI version, info.title,
// info.version and its format - is left to the server, whose errors already
// arrive with a usable message and detail.
const maxSpecBytes = 15 * 1024 * 1024

var specExtensions = []string{"json", "yaml", "yml"}

func newSpecsCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "specs",
		Short:   "Work with an API's OpenAPI specifications",
		Aliases: []string{"spec", "specifications"},
		Long: "Work with the OpenAPI specifications uploaded to an API.\n\n" +
			"Scoring a specification is a report rather than a property of the\n" +
			"document, so it lives with the other score report:\n" +
			"  treblle score design-time --api <id>",
	}
	cmd.AddCommand(newSpecsListCommand(app))
	cmd.AddCommand(newSpecsGetCommand(app))
	cmd.AddCommand(newSpecsUploadCommand(app))
	cmd.AddCommand(newSpecsSyncCommand(app))
	cmd.AddCommand(newSpecsPullCommand(app))
	return cmd
}

func newSpecsUploadCommand(app *App) *cobra.Command {
	var (
		apiID string
		yes   bool
	)

	cmd := &cobra.Command{
		Use:   "upload <file>",
		Short: "Upload an OpenAPI specification to an API",
		Long: "Upload an OpenAPI specification to an API.\n\n" +
			"The upload adds a new version rather than replacing anything: the API\n" +
			"rejects a version it already holds. The version comes from info.version\n" +
			"in the document, which must read as 1.0.0 or v1.\n\n" +
			"Uploading queues a scoring run, so the new score is not immediately\n" +
			"available from: treblle score design-time",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireAPI(apiID, "specifications"); err != nil {
				return err
			}

			path := args[0]
			content, name, err := readSpecFile(path)
			if err != nil {
				return err
			}

			c, workspace, format, err := app.resolve()
			if err != nil {
				return err
			}

			ok, err := confirmUpload(cmd, name, apiID, workspace, len(content), yes)
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(cmd.ErrOrStderr(), "Upload cancelled.")
				return nil
			}

			res, err := client.PostFile[json.RawMessage](cmd.Context(), c,
				client.PathAPISpecUpload(workspace, apiID), "openapi_spec", name, content)
			if err != nil {
				return err
			}

			if format == output.FormatJSON {
				return output.JSON(cmd.OutOrStdout(), map[string]any{"data": res.Data})
			}

			var s client.Specification
			if err := json.Unmarshal(res.Data.Attributes, &s); err != nil {
				return fmt.Errorf("decoding specification %s: %w", res.Data.ID, err)
			}

			fields := []output.Field{
				{Label: "ID", Value: output.Dash(res.Data.ID)},
				{Label: "File", Value: output.Dash(s.FileName)},
				{Label: "Version", Value: output.Dash(s.Version)},
				{Label: "Source", Value: output.Dash(s.Source)},
			}
			if s.UploadedBy != nil {
				fields = append(fields, output.Field{Label: "Uploaded by", Value: output.Dash(s.UploadedBy.Name)})
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Uploaded %s as version %s.\n\n",
				output.Sanitize(s.FileName), output.Sanitize(s.Version))
			if err := output.Fields(cmd.OutOrStdout(), fields); err != nil {
				return err
			}
			// The score is computed by a queued job, so reading it back straight
			// away returns the previous version's report.
			fmt.Fprintf(cmd.ErrOrStderr(),
				"\nThe score is being recalculated. Check it with:\n  treblle score design-time --api %s\n", apiID)
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&apiID, "api", "", "the API to upload the specification to, required (id from: treblle apis list)")
	f.BoolVar(&yes, "yes", false, "skip the confirmation prompt")

	return cmd
}

// readSpecFile loads the document and checks what can be checked locally.
func readSpecFile(path string) (content []byte, name string, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", fmt.Errorf("reading %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, "", fmt.Errorf("%s is a directory, not a specification file", path)
	}

	name = filepath.Base(path)
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	if !slices.Contains(specExtensions, ext) {
		return nil, "", fmt.Errorf("%s is not a supported specification file\nThe API accepts: %s",
			name, strings.Join(specExtensions, ", "))
	}
	if info.Size() > maxSpecBytes {
		return nil, "", fmt.Errorf("%s is %s, over the API's %d MB limit",
			name, byteSize(info.Size()), maxSpecBytes/1024/1024)
	}

	content, err = os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("reading %s: %w", path, err)
	}
	return content, name, nil
}

// confirmUpload asks before a single-file upload.
func confirmUpload(cmd *cobra.Command, name, apiID, workspace string, size int, yes bool) (bool, error) {
	return confirmWrite(cmd, yes,
		fmt.Sprintf("Re-run with --yes to upload %s to API %s", name, apiID),
		fmt.Sprintf("Uploading %s (%s) to API %s in workspace %s.", name, byteSize(int64(size)), apiID, workspace),
		"Upload this specification?")
}

// confirmWrite asks before a command writes to the API.
//
// Without a terminal it refuses rather than proceeding, matching how configure
// handles a missing workspace: a pipeline passes --yes once and is explicit
// about it, instead of a write happening silently in CI. remedy is the line
// that tells such a caller what to run instead.
func confirmWrite(cmd *cobra.Command, yes bool, remedy, summary, question string) (bool, error) {
	if yes {
		return true, nil
	}

	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return false, fmt.Errorf("cannot confirm the upload without a terminal\n%s", remedy)
	}

	fmt.Fprintln(cmd.ErrOrStderr(), summary)

	var ok bool
	form := huh.NewForm(huh.NewGroup(
		huh.NewConfirm().Title(question).Value(&ok),
	))
	if err := form.Run(); err != nil {
		return false, err
	}
	return ok, nil
}

func byteSize(n int64) string {
	switch {
	case n >= 1024*1024:
		return output.Decimal(float64(n)/(1024*1024)) + " MB"
	case n >= 1024:
		return output.Decimal(float64(n)/1024) + " KB"
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// specSortFields maps the names accepted on the command line to the sorts the
// specifications endpoint allows. The endpoint defaults to newest first.
var specSortFields = map[string]string{
	"file":     "file_name",
	"version":  "version",
	"created":  "created_at",
	"source":   "source",
	"score":    "governance_score",
	"uploader": "uploaded_by",
}

func newSpecsListCommand(app *App) *cobra.Command {
	var (
		apiID  string
		search string
		sortBy string
		limit  int
		all    bool
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the specifications uploaded to an API",
		Long: "List the specifications uploaded to an API, newest first.\n\n" +
			"A specification still being generated is not listed until it completes.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireAPI(apiID, "specifications"); err != nil {
				return err
			}
			c, workspace, format, err := app.resolve()
			if err != nil {
				return err
			}

			q := url.Values{}
			setFilters(q, map[string]string{"filter[search]": search})

			if sortBy != "" {
				mapped, err := mapSort(sortBy, specSortFields)
				if err != nil {
					return err
				}
				q.Set("sort", mapped)
			}

			return runList(cmd, c, format, listSpec{
				path:         client.PathAPISpecs(workspace, apiID),
				query:        q,
				limit:        limit,
				all:          all,
				emptyMessage: fmt.Sprintf("No specifications have been uploaded to API %s.", apiID),
				noun:         "specifications",
				headers:      specRowHeaders,
				row:          specRow,
			})
		},
	}

	f := cmd.Flags()
	f.StringVar(&apiID, "api", "", "the API to list specifications for, required (id from: treblle apis list)")
	f.StringVar(&search, "search", "", "filter by file name or version")
	f.StringVar(&sortBy, "sort", "", "sort by "+strings.Join(sortNames(specSortFields), ", ")+" (prefix with - for descending)")
	f.IntVar(&limit, "limit", 0, "results per page (maximum 100)")
	f.BoolVar(&all, "all", false, "fetch every page instead of the first")

	return cmd
}

func newSpecsGetCommand(app *App) *cobra.Command {
	var apiID string

	cmd := &cobra.Command{
		Use:     "get <specification-id>",
		Short:   "Show one specification",
		Aliases: []string{"show"},
		Long: "Show one uploaded specification.\n\n" +
			"This is the record, not the document. To read the document itself, use\n" +
			"the API's download route.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireAPI(apiID, "specifications"); err != nil {
				return err
			}
			c, workspace, format, err := app.resolve()
			if err != nil {
				return err
			}

			return runGet(cmd, c, format, getSpec{
				path:   client.PathAPISpec(workspace, apiID, args[0]),
				render: renderSpecDetail,
			})
		},
	}

	cmd.Flags().StringVar(&apiID, "api", "", "the API the specification belongs to, required (id from: treblle apis list)")
	return cmd
}

var specRowHeaders = []string{"ID", "VERSION", "FILE", "SOURCE", "GRADE", "UPLOADED"}

func specRow(item client.Resource[json.RawMessage]) ([]string, error) {
	var s client.Specification
	if err := json.Unmarshal(item.Attributes, &s); err != nil {
		return nil, fmt.Errorf("decoding specification %s: %w", item.ID, err)
	}
	return []string{
		output.Dash(item.ID),
		output.Dash(s.Version),
		output.Dash(s.FileName),
		output.Dash(s.Source),
		output.Dash(s.GovernanceScore.Grade),
		output.Since(s.CreatedAt),
	}, nil
}

func renderSpecDetail(res client.Resource[json.RawMessage]) ([]output.Field, error) {
	var s client.Specification
	if err := json.Unmarshal(res.Attributes, &s); err != nil {
		return nil, fmt.Errorf("decoding specification %s: %w", res.ID, err)
	}

	fields := []output.Field{
		{Label: "ID", Value: output.Dash(res.ID)},
		{Label: "Version", Value: output.Dash(s.Version)},
		{Label: "File", Value: output.Dash(s.FileName)},
		{Label: "Source", Value: output.Dash(s.Source)},
		{Label: "Grade", Value: output.Dash(s.GovernanceScore.Grade)},
		{Label: "Score", Value: output.Decimal(s.GovernanceScore.Score) + "%"},
		{Label: "Uploaded", Value: output.Since(s.CreatedAt)},
	}
	// A generated specification has no uploader.
	if s.UploadedBy != nil {
		fields = append(fields,
			output.Field{Label: "Uploaded by", Value: output.Dash(s.UploadedBy.Name)},
			output.Field{Label: "Email", Value: output.Dash(s.UploadedBy.Email)},
		)
	}
	return fields, nil
}
