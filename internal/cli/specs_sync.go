package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Treblle/cli/internal/client"
	"github.com/Treblle/cli/internal/output"
	"github.com/Treblle/cli/internal/specsync"
)

// What sync did, or would do, with one specification. The same words are used
// in the table and in --output json, so a pipeline can match on what it reads
// in a log.
const (
	syncUploaded    = "uploaded"
	syncWouldUpload = "would-upload"
	syncUnchanged   = "unchanged"
	syncConflict    = "version-conflict"
	syncUnmapped    = "unmapped"
	syncFailed      = "failed"
)

type syncOptions struct {
	root     string
	apiID    string
	config   string
	excludes []string
	dryRun   bool
	yes      bool
	strict   bool
}

// syncItem is one discovered specification and what became of it.
type syncItem struct {
	doc *specsync.Document
	// api is empty for a specification nothing maps to an API.
	api    string
	result string
	// detail explains a failure.
	detail string
	// specID is the record created by an upload.
	specID string
}

// storedSpec is a version an API already holds. Its content is fetched only
// when a local file claims the same version, and then only once.
type storedSpec struct {
	id      string
	content []byte
	loaded  bool
}

func newSpecsSyncCommand(app *App) *cobra.Command {
	var o syncOptions

	cmd := &cobra.Command{
		Use:   "sync [path]",
		Short: "Find the OpenAPI 3.x specifications in a directory and upload the new versions",
		Long: "Find every OpenAPI 3.x specification under a path and bring Treblle up to date.\n\n" +
			"Each .json, .yaml and .yml file is read, and those whose \"openapi\" field is\n" +
			"3.x.x are compared with what their API already holds:\n\n" +
			"  uploaded          info.version is new to the API, so the file was uploaded\n" +
			"  unchanged         that version is already there with the same content\n" +
			"  version-conflict  that version is already there with different content\n" +
			"  unmapped          no API is named for the file, so it was skipped\n\n" +
			"The API keeps one document per version and rejects a version it already\n" +
			"holds, so an edited specification reaches Treblle only once info.version is\n" +
			"bumped. A version-conflict fails the command (exit code 2) rather than\n" +
			"letting the edit go unpublished unnoticed. Formatting, key order and\n" +
			"comments are not differences.\n\n" +
			"Name the API with --api when there is one specification. With several, map\n" +
			"each to its API in a " + specsync.ConfigName + " beside them:\n\n" +
			specsync.ConfigExample + "\n\n" +
			".git, node_modules and vendor are never searched.",
		Example: "  treblle specs sync --api <id> --dry-run\n" +
			"  treblle specs sync --api <id> --yes\n" +
			"  treblle specs sync --yes                 # uses " + specsync.ConfigName + "\n" +
			"  treblle specs sync ./services --exclude 'testdata' --yes",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.root = "."
			if len(args) == 1 {
				o.root = args[0]
			}
			return runSpecsSync(cmd, app, o)
		},
	}

	f := cmd.Flags()
	f.StringVar(&o.apiID, "api", "", "the API to upload to, for a path holding one specification (id from: treblle apis list)")
	f.StringVar(&o.config, "config", "", "mapping file to use instead of "+specsync.ConfigName+" in the path")
	f.StringArrayVar(&o.excludes, "exclude", nil, "glob of files or directories to leave out, matched against the relative path or the name (repeatable)")
	f.BoolVar(&o.dryRun, "dry-run", false, "report what would be uploaded without uploading")
	f.BoolVar(&o.yes, "yes", false, "skip the confirmation prompt")
	f.BoolVar(&o.strict, "strict", false, "fail when a specification has no API mapped to it")

	return cmd
}

func runSpecsSync(cmd *cobra.Command, app *App, o syncOptions) error {
	// Refused before anything is read, not at the first change: a pipeline
	// missing --yes should fail on the day it is written rather than on the
	// day a specification next changes.
	interactive := term.IsTerminal(int(os.Stdin.Fd()))
	if !o.dryRun && !o.yes && !interactive {
		return errors.New("cannot confirm the upload without a terminal\n" +
			"Re-run with --yes to upload, or --dry-run to only report")
	}

	items, err := collectSpecs(o)
	if err != nil {
		return err
	}

	c, workspace, format, err := app.resolve()
	if err != nil {
		return err
	}

	// Every read happens before any write, so a wrong API id or an expired
	// token stops the run while nothing has been uploaded yet.
	if err := planSync(cmd.Context(), c, workspace, items); err != nil {
		return err
	}

	if !o.dryRun {
		ok, err := confirmSync(cmd, items, workspace, o.yes)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Fprintln(cmd.ErrOrStderr(), "Sync cancelled.")
			return nil
		}
		uploadPlanned(cmd.Context(), c, workspace, items)
	}

	if err := renderSync(cmd, format, items); err != nil {
		return err
	}
	return syncVerdict(cmd, items, o)
}

// collectSpecs finds the specifications and names the API for each. It touches
// only the disk.
func collectSpecs(o syncOptions) ([]*syncItem, error) {
	docs, err := specsync.Discover(o.root, specsync.Options{Excludes: o.excludes, MaxBytes: maxSpecBytes})
	if err != nil {
		return nil, err
	}

	if o.apiID != "" {
		switch len(docs) {
		case 0:
			return nil, fmt.Errorf("no OpenAPI 3.x specification found under %s", o.root)
		case 1:
			return []*syncItem{{doc: docs[0], api: o.apiID}}, nil
		}
		paths := make([]string, len(docs))
		for i, d := range docs {
			paths[i] = "  " + d.Path
		}
		return nil, fmt.Errorf(
			"--api names one API, but %d specifications were found under %s:\n%s\n"+
				"Point at one of them, or map each to its API in %s:\n\n%s",
			len(docs), o.root, strings.Join(paths, "\n"), specsync.ConfigName, specsync.ConfigExample)
	}

	// Discover has already read the root, so it exists.
	rootIsDir := false
	if info, err := os.Stat(o.root); err == nil {
		rootIsDir = info.IsDir()
	}
	baseDir := o.root
	if !rootIsDir {
		baseDir = filepath.Dir(o.root)
	}

	configFile := o.config
	if configFile == "" {
		configFile = specsync.FindConfig(baseDir)
	}
	if configFile == "" {
		return nil, fmt.Errorf(
			"no API to sync to\nPass --api <id> for a single specification, or map each one in %s:\n\n%s\n\n"+
				"Find ids with: treblle apis list",
			filepath.Join(baseDir, specsync.ConfigName), specsync.ConfigExample)
	}
	cfg, err := specsync.LoadConfig(configFile)
	if err != nil {
		return nil, err
	}

	items := make([]*syncItem, 0, len(docs))
	byFile := make(map[string]*syncItem, len(docs))
	for _, d := range docs {
		item := &syncItem{doc: d}
		items = append(items, item)
		byFile[absPath(d.File)] = item
	}

	for _, m := range cfg.Specs {
		file := cfg.Resolve(m)
		if item, ok := byFile[absPath(file)]; ok {
			item.api = m.API
			continue
		}
		// A single file was asked for; the rest of the config is not its
		// business.
		if !rootIsDir {
			continue
		}
		// Listed but not found by the walk: excluded, in a skipped directory,
		// outside the path, or not a specification. Naming a file is a request
		// to sync it, so it is read directly and a problem with it is an error.
		doc, err := specsync.Read(file, maxSpecBytes)
		if err != nil {
			return nil, fmt.Errorf("%s lists %s, but %w", configFile, m.Path, err)
		}
		if rel, err := filepath.Rel(o.root, file); err == nil {
			doc.Path = filepath.ToSlash(rel)
		}
		items = append(items, &syncItem{doc: doc, api: m.API})
	}

	sort.SliceStable(items, func(i, j int) bool { return items[i].doc.Path < items[j].doc.Path })
	return items, nil
}

func absPath(file string) string {
	if abs, err := filepath.Abs(file); err == nil {
		return abs
	}
	return filepath.Clean(file)
}

// planSync decides what to do with each specification by reading what its API
// already holds. Uploads it decides on are marked would-upload.
func planSync(ctx context.Context, c *client.Client, workspace string, items []*syncItem) error {
	stored := map[string]map[string]*storedSpec{}

	for _, item := range items {
		if item.api == "" {
			item.result = syncUnmapped
			continue
		}
		version := specsync.NormalizeVersion(item.doc.Version)
		if version == "" {
			// The API files a document under its version, so there is nothing
			// to compare and nothing it would accept.
			item.result = syncFailed
			item.detail = "info.version is missing"
			continue
		}

		versions, ok := stored[item.api]
		if !ok {
			var err error
			versions, err = storedVersions(ctx, c, workspace, item.api)
			if err != nil {
				return fmt.Errorf("listing the specifications of API %s: %w", item.api, err)
			}
			stored[item.api] = versions
		}

		existing, ok := versions[version]
		if !ok {
			item.result = syncWouldUpload
			// Recorded so a second file claiming the same API and version is
			// compared with this one instead of being sent to be rejected.
			versions[version] = &storedSpec{content: item.doc.Content, loaded: true}
			continue
		}

		if !existing.loaded {
			content, err := c.GetRaw(ctx, client.PathAPISpecDownload(workspace, item.api, existing.id))
			if err != nil {
				return fmt.Errorf("downloading version %s of API %s: %w", version, item.api, err)
			}
			existing.content, existing.loaded = storedDocument(content), true
		}

		same, err := specsync.Equal(item.doc.Content, existing.content)
		if err != nil {
			return fmt.Errorf("comparing %s with version %s of API %s: %w", item.doc.Path, version, item.api, err)
		}
		if same {
			item.result = syncUnchanged
		} else {
			item.result = syncConflict
		}
	}
	return nil
}

// storedDocument returns the specification inside a download response.
//
// The route answers with the file wrapped in JSON, its bytes base64-encoded
// under "content", though it is documented as serving the file itself. Both
// are taken, since comparing a local file with the wrapper would report every
// version already on Treblle as a conflict.
func storedDocument(body []byte) []byte {
	var envelope struct {
		Content *string         `json:"content"`
		OpenAPI json.RawMessage `json:"openapi"`
	}
	// A specification has a top-level "openapi" field and the wrapper does
	// not, which tells the two apart even if a document grew a "content" key.
	if json.Unmarshal(body, &envelope) != nil || envelope.Content == nil || envelope.OpenAPI != nil {
		return body
	}
	doc, err := base64.StdEncoding.DecodeString(*envelope.Content)
	if err != nil {
		return body
	}
	return doc
}

// storedVersions indexes an API's specifications by version.
func storedVersions(ctx context.Context, c *client.Client, workspace, apiID string) (map[string]*storedSpec, error) {
	versions := map[string]*storedSpec{}
	q := url.Values{"limit": {strconv.Itoa(client.MaxPerPage)}}

	err := client.EachPage(ctx, c, client.PathAPISpecs(workspace, apiID), q,
		func(page *client.List[client.Specification]) error {
			for _, s := range page.Data {
				version := specsync.NormalizeVersion(s.Attributes.Version)
				// The list is newest first; the newest holder of a version is
				// the one a fresh upload would collide with.
				if _, dup := versions[version]; !dup {
					versions[version] = &storedSpec{id: s.ID}
				}
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	return versions, nil
}

func confirmSync(cmd *cobra.Command, items []*syncItem, workspace string, yes bool) (bool, error) {
	var lines []string
	for _, item := range items {
		if item.result == syncWouldUpload {
			lines = append(lines, fmt.Sprintf("  %s (version %s) to API %s",
				output.Sanitize(item.doc.Path), output.Sanitize(item.doc.Version), output.Sanitize(item.api)))
		}
	}
	// Nothing to write, so nothing to ask.
	if len(lines) == 0 {
		return true, nil
	}

	return confirmWrite(cmd, yes,
		"Re-run with --yes to upload, or --dry-run to only report",
		fmt.Sprintf("Uploading to workspace %s:\n%s", workspace, strings.Join(lines, "\n")),
		fmt.Sprintf("Upload %s?", countNoun(len(lines), "specification")))
}

// uploadPlanned sends every specification marked for upload. One that the API
// refuses is recorded and the rest still go: each is its own document, and a
// rejected one says nothing about the others.
func uploadPlanned(ctx context.Context, c *client.Client, workspace string, items []*syncItem) {
	for _, item := range items {
		if item.result != syncWouldUpload {
			continue
		}
		res, err := client.PostFile[json.RawMessage](ctx, c,
			client.PathAPISpecUpload(workspace, item.api), "openapi_spec", item.doc.Name, item.doc.Content)
		if err != nil {
			item.result = syncFailed
			item.detail = err.Error()
			continue
		}
		item.result = syncUploaded
		item.specID = res.Data.ID
	}
}

// syncRecord is one row of --output json.
type syncRecord struct {
	Path            string `json:"path"`
	API             string `json:"api,omitempty"`
	OpenAPI         string `json:"openapi"`
	Version         string `json:"version"`
	Result          string `json:"result"`
	Detail          string `json:"detail,omitempty"`
	SpecificationID string `json:"specification_id,omitempty"`
}

func renderSync(cmd *cobra.Command, format output.Format, items []*syncItem) error {
	if format == output.FormatJSON {
		records := make([]syncRecord, len(items))
		for i, item := range items {
			records[i] = syncRecord{
				Path:            item.doc.Path,
				API:             item.api,
				OpenAPI:         item.doc.OpenAPI,
				Version:         item.doc.Version,
				Result:          item.result,
				Detail:          item.detail,
				SpecificationID: item.specID,
			}
		}
		return output.JSON(cmd.OutOrStdout(), map[string]any{"data": records})
	}

	rows := make([][]string, len(items))
	for i, item := range items {
		rows[i] = []string{item.doc.Path, output.Dash(item.api), output.Dash(item.doc.Version), item.result}
	}
	return output.Table(cmd.OutOrStdout(), []string{"PATH", "API", "VERSION", "RESULT"}, rows)
}

// syncVerdict explains anything that needs acting on and picks the exit code.
func syncVerdict(cmd *cobra.Command, items []*syncItem, o syncOptions) error {
	errOut := cmd.ErrOrStderr()
	var uploaded, conflicts, unmapped, failed int

	for _, item := range items {
		path := output.Sanitize(item.doc.Path)
		switch item.result {
		case syncUploaded:
			uploaded++
		case syncConflict:
			conflicts++
			fmt.Fprintf(errOut, "\n%s differs from version %s already on API %s.\nBump info.version in the file to publish the change.\n",
				path, output.Sanitize(item.doc.Version), output.Sanitize(item.api))
		case syncUnmapped:
			unmapped++
			fmt.Fprintf(errOut, "\n%s is an OpenAPI %s specification with no API mapped to it; skipped.\nAdd it to %s to sync it.\n",
				path, output.Sanitize(item.doc.OpenAPI), specsync.ConfigName)
		case syncFailed:
			failed++
			fmt.Fprintf(errOut, "\n%s was not uploaded: %s\n", path, output.SanitizeMultiline(item.detail))
		}
	}

	if uploaded > 0 {
		// The score is computed by a queued job, so reading it back straight
		// away returns the previous version's report.
		fmt.Fprintln(errOut, "\nScores are being recalculated for the uploaded versions. Check them with:\n  treblle score design-time --api <id>")
	}

	// A fault outranks a verdict: with an upload missing, the run did not get
	// far enough for its verdict to be the whole story.
	if failed > 0 {
		return fmt.Errorf("%s could not be uploaded", countNoun(failed, "specification"))
	}
	if conflicts > 0 {
		return &verdictError{code: exitVerdict, err: fmt.Errorf(
			"%s changed without a new info.version", countNoun(conflicts, "specification"))}
	}
	if o.strict && unmapped > 0 {
		return &verdictError{code: exitVerdict, err: fmt.Errorf(
			"%s with no API mapped (--strict)", countNoun(unmapped, "specification"))}
	}
	return nil
}

func countNoun(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
