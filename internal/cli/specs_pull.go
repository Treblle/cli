package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Treblle/cli/internal/client"
	"github.com/Treblle/cli/internal/output"
	"github.com/Treblle/cli/internal/specsync"
)

// What pull did, or would do, with one file. As with sync, the same words are
// used in the table, in --watch lines and in --output json.
const (
	pullCreated      = "created"
	pullUpdated      = "updated"
	pullUnchanged    = "unchanged"
	pullStale        = "stale"
	pullLocalChanges = "local-changes"
	pullFailed       = "failed"
)

// sourceGenerated marks a specification Treblle wrote from observed traffic
// rather than one somebody uploaded.
const sourceGenerated = "TreblleGenerated"

const defaultPullInterval = time.Minute

// minPullInterval keeps --watch from leaning on the API. A variable so tests
// do not have to wait.
var minPullInterval = 10 * time.Second

type pullOptions struct {
	target      string
	apiID       string
	config      string
	specVersion string
	check       bool
	force       bool
	watch       bool
	interval    time.Duration
}

// pullItem is one local file kept in step with an API, and what became of it.
type pullItem struct {
	// file is where the specification is written; path is how it is shown.
	file string
	path string
	api  string
	// pin is the version asked for, or empty for the newest upload.
	pin string

	result string
	detail string
	// version is the one on Treblle the file was compared with; previous is
	// the info.version of the file it replaced.
	version  string
	previous string
	specID   string

	// What a --watch round remembers of the last one: the stored
	// specification the file was last brought in step with and what the file
	// looked like afterwards, so a round in which neither moved costs one
	// request, and the state last reported, so a standing problem is
	// described once rather than every round.
	seenID    string
	seenStamp fileStamp
	reported  string
}

// fileStamp is enough of a file's metadata to notice it was touched.
type fileStamp struct {
	size    int64
	modTime time.Time
}

func stampOf(file string) (fileStamp, bool) {
	info, err := os.Stat(file)
	if err != nil {
		return fileStamp{}, false
	}
	return fileStamp{size: info.Size(), modTime: info.ModTime()}, true
}

// remoteSpec is one stored specification, as the list describes it.
type remoteSpec struct {
	id      string
	version string
	source  string
}

func newSpecsPullCommand(app *App) *cobra.Command {
	o := pullOptions{interval: defaultPullInterval}

	cmd := &cobra.Command{
		Use:   "pull [path]",
		Short: "Write the current version of an API's specification into this repository",
		Long: "Bring local copies of OpenAPI specifications up to date with Treblle.\n\n" +
			"This is the other direction from sync, for the repositories that consume an\n" +
			"API rather than define it. List the files to keep in a " + specsync.ConfigName + ":\n\n" +
			specsync.ConfigExample + "\n\n" +
			"Each file receives the specification most recently uploaded to its API, or\n" +
			"the one version named by an optional \"version:\" beside \"api:\". A path ending\n" +
			"in .json is written as JSON and one ending in .yaml or .yml as YAML, whichever\n" +
			"was uploaded.\n\n" +
			"  created        the file did not exist and was written\n" +
			"  updated        the file was replaced with a different version\n" +
			"  unchanged      the file already says what Treblle holds\n" +
			"  stale          --check found the file missing or out of date\n" +
			"  local-changes  the file holds something Treblle does not, so it was left alone\n\n" +
			"A file is only replaced when its content is already on Treblle as some\n" +
			"version, so pull never discards an edit that was not uploaded. --force\n" +
			"replaces it regardless.\n\n" +
			"--watch keeps running and checks again every --interval, which suits being\n" +
			"started beside a development server.",
		Example: "  treblle specs pull                       # uses " + specsync.ConfigName + "\n" +
			"  treblle specs pull --watch\n" +
			"  treblle specs pull --check               # exit code 2 if anything is stale\n" +
			"  treblle specs pull src/api/openapi.json --api <id>",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				o.target = args[0]
			}
			return runSpecsPull(cmd, app, o)
		},
	}

	f := cmd.Flags()
	f.StringVar(&o.apiID, "api", "", "the API to pull from, when the path names the one file to write (id from: treblle apis list)")
	f.StringVar(&o.config, "config", "", "mapping file to use instead of "+specsync.ConfigName+" in the path")
	f.StringVar(&o.specVersion, "spec-version", "", "with --api, pull this version instead of the newest")
	f.BoolVar(&o.check, "check", false, "write nothing; fail if a file is missing or out of date")
	f.BoolVar(&o.force, "force", false, "replace a file even when it holds changes that are not on Treblle")
	f.BoolVar(&o.watch, "watch", false, "keep running and pull again whenever a new version appears")
	f.DurationVar(&o.interval, "interval", defaultPullInterval, "how often --watch checks, for example 30s or 5m")

	return cmd
}

func runSpecsPull(cmd *cobra.Command, app *App, o pullOptions) error {
	if o.watch && o.check {
		return errors.New("--watch and --check cannot be combined: one writes for as long as it runs, the other never writes")
	}
	if o.check && o.force {
		return errors.New("--check writes nothing, so --force has nothing to apply to")
	}
	if o.watch && o.interval < minPullInterval {
		return fmt.Errorf("--interval %s is too short; the minimum is %s", o.interval, minPullInterval)
	}

	items, err := collectPulls(o)
	if err != nil {
		return err
	}

	c, workspace, format, err := app.resolve()
	if err != nil {
		return err
	}

	if o.watch {
		return watchPull(cmd, c, workspace, format, items, o)
	}

	for _, item := range items {
		pullOne(cmd.Context(), c, workspace, item, o)
	}
	if err := renderPull(cmd, format, items); err != nil {
		return err
	}
	return pullVerdict(cmd, items)
}

// collectPulls names the files to write and the API each comes from. It
// touches only the disk.
func collectPulls(o pullOptions) ([]*pullItem, error) {
	if o.apiID != "" {
		if o.target == "" {
			return nil, errors.New("--api needs the file to write\nFor example: treblle specs pull openapi.json --api <id>")
		}
		if o.config != "" {
			return nil, errors.New("--api and --config cannot be combined: one names a single file, the other a list of them")
		}
		if info, err := os.Stat(o.target); err == nil && info.IsDir() {
			return nil, fmt.Errorf("%s is a directory; with --api the path is the file to write", o.target)
		}
		return []*pullItem{{
			file: o.target,
			path: filepath.ToSlash(filepath.Clean(o.target)),
			api:  o.apiID,
			pin:  o.specVersion,
		}}, nil
	}

	if o.specVersion != "" {
		return nil, fmt.Errorf("--spec-version goes with --api\nIn %s, pin a file with a \"version:\" beside its \"api:\"", specsync.ConfigName)
	}

	dir := o.target
	if dir == "" {
		dir = "."
	}
	if info, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("reading %s: %w", dir, err)
	} else if !info.IsDir() {
		return nil, fmt.Errorf("%s is a file; pass --api <id> to pull one specification into it", dir)
	}

	configFile := o.config
	if configFile == "" {
		configFile = specsync.FindConfig(dir)
	}
	if configFile == "" {
		return nil, fmt.Errorf(
			"nothing to pull\nList the files to keep up to date in %s:\n\n%s\n\n"+
				"Or name one: treblle specs pull <file> --api <id>\nFind ids with: treblle apis list",
			filepath.Join(dir, specsync.ConfigName), specsync.ConfigExample)
	}
	cfg, err := specsync.LoadConfig(configFile)
	if err != nil {
		return nil, err
	}

	items := make([]*pullItem, len(cfg.Specs))
	for i, m := range cfg.Specs {
		file := cfg.Resolve(m)
		shown := m.Path
		if rel, err := filepath.Rel(dir, file); err == nil {
			shown = filepath.ToSlash(rel)
		}
		items[i] = &pullItem{file: file, path: shown, api: m.API, pin: m.Version}
	}
	return items, nil
}

// pullOne brings one file in step with its API and records the outcome on the
// item. A failure is recorded rather than returned: each file is its own
// document, and --watch has to outlive a dropped connection.
func pullOne(ctx context.Context, c *client.Client, workspace string, item *pullItem, o pullOptions) {
	result, detail, err := reconcile(ctx, c, workspace, item, o)
	if err != nil {
		result, detail = pullFailed, err.Error()
	}
	item.result, item.detail = result, detail
}

func reconcile(ctx context.Context, c *client.Client, workspace string, item *pullItem, o pullOptions) (result, detail string, err error) {
	specs, err := listStoredSpecs(ctx, c, workspace, item.api)
	if err != nil {
		return "", "", fmt.Errorf("listing the specifications of API %s: %w", item.api, err)
	}
	target, err := pickSpec(specs, item)
	if err != nil {
		return "", "", err
	}
	item.version, item.specID = target.version, target.id

	// Nothing moved since the last round: the same stored specification, and
	// a file nobody has touched since it was brought in step with it.
	if item.seenID == target.id {
		if stamp, ok := stampOf(item.file); ok && stamp == item.seenStamp {
			return pullUnchanged, "", nil
		}
	}

	wanted, err := downloadSpec(ctx, c, workspace, item.api, target)
	if err != nil {
		return "", "", err
	}
	// Checked before anything is replaced: an error page saved over a working
	// specification would break a build for no reason its owner could see.
	if _, _, err := specsync.Inspect(wanted); err != nil {
		return "", "", fmt.Errorf("version %s of API %s as Treblle serves it is %w", target.version, item.api, err)
	}

	local, err := os.ReadFile(item.file)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return "", "", fmt.Errorf("reading %s: %w", item.path, err)
	}

	if !missing {
		item.previous = localVersion(local)
		// A file that does not parse is simply not the same document.
		if same, err := specsync.Equal(local, wanted); err == nil && same {
			item.remember(target.id)
			return pullUnchanged, "", nil
		}
	}

	if o.check {
		if missing {
			return pullStale, "the file does not exist", nil
		}
		return pullStale, "", nil
	}

	if !missing && !o.force {
		held, err := heldOnTreblle(ctx, c, workspace, item.api, specs, target, local)
		if err != nil {
			return "", "", err
		}
		if !held {
			return pullLocalChanges, "", nil
		}
	}

	if err := writeSpec(item.file, wanted); err != nil {
		return "", "", err
	}
	item.remember(target.id)
	if missing {
		return pullCreated, "", nil
	}
	return pullUpdated, "", nil
}

func (item *pullItem) remember(specID string) {
	if stamp, ok := stampOf(item.file); ok {
		item.seenID, item.seenStamp = specID, stamp
	}
}

// listStoredSpecs returns what an API holds, newest first.
func listStoredSpecs(ctx context.Context, c *client.Client, workspace, apiID string) ([]remoteSpec, error) {
	q := url.Values{
		"limit": {strconv.Itoa(client.MaxPerPage)},
		// The endpoint's default, asked for by name because "the current
		// version" depends on it.
		"sort": {"-created_at"},
	}
	all, err := client.GetAllPages[client.Specification](ctx, c, client.PathAPISpecs(workspace, apiID), q)
	if err != nil {
		return nil, err
	}
	specs := make([]remoteSpec, len(all))
	for i, s := range all {
		specs[i] = remoteSpec{
			id:      s.ID,
			version: specsync.NormalizeVersion(s.Attributes.Version),
			source:  s.Attributes.Source,
		}
	}
	return specs, nil
}

// pickSpec chooses the specification a file should hold: the newest upload, or
// the newest upload of the pinned version.
//
// Specifications Treblle generated from traffic are passed over. They share
// the list with the uploaded ones, and the newest of them is not what the
// team that owns the API last published.
func pickSpec(specs []remoteSpec, item *pullItem) (remoteSpec, error) {
	pin := specsync.NormalizeVersion(item.pin)
	for _, s := range specs {
		if s.source == sourceGenerated {
			continue
		}
		if pin == "" || s.version == pin {
			return s, nil
		}
	}
	if pin != "" {
		return remoteSpec{}, fmt.Errorf("API %s has no uploaded specification with version %s\nSee what it holds with: treblle specs list --api %s",
			item.api, item.pin, item.api)
	}
	return remoteSpec{}, fmt.Errorf("API %s has no uploaded specification yet\nUpload one from the API's repository with: treblle specs sync", item.api)
}

func downloadSpec(ctx context.Context, c *client.Client, workspace, apiID string, s remoteSpec) ([]byte, error) {
	body, err := c.GetRaw(ctx, client.PathAPISpecDownload(workspace, apiID, s.id))
	if err != nil {
		return nil, fmt.Errorf("downloading version %s of API %s: %w", s.version, apiID, err)
	}
	return storedDocument(body), nil
}

// localVersion is the info.version of a file on disk, in the form the API
// lists versions in, or empty if the file is not a specification.
func localVersion(content []byte) string {
	_, version, err := specsync.Inspect(content)
	if err != nil {
		return ""
	}
	return specsync.NormalizeVersion(version)
}

// heldOnTreblle reports whether a local file says the same as some version its
// API already holds, which is what makes it safe to replace: a copy pulled
// earlier always does, and a specification edited here and not yet uploaded
// never does.
//
// target has already been compared and found different, so it is skipped.
func heldOnTreblle(ctx context.Context, c *client.Client, workspace, apiID string, specs []remoteSpec, target remoteSpec, local []byte) (bool, error) {
	version := localVersion(local)
	if version == "" {
		return false, nil
	}
	for _, s := range specs {
		if s.id == target.id || s.version != version {
			continue
		}
		stored, err := downloadSpec(ctx, c, workspace, apiID, s)
		if err != nil {
			return false, err
		}
		if same, err := specsync.Equal(local, stored); err == nil && same {
			return true, nil
		}
	}
	return false, nil
}

// writeSpec saves a specification in the format its file name promises, and
// replaces the file in one step so nothing reading it - a code generator, a
// build - ever sees half of one.
func writeSpec(file string, content []byte) error {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".json":
		converted, err := specsync.Reformat(content, true)
		if err != nil {
			return fmt.Errorf("writing %s: %w", file, err)
		}
		content = converted
	case ".yaml", ".yml":
		converted, err := specsync.Reformat(content, false)
		if err != nil {
			return fmt.Errorf("writing %s: %w", file, err)
		}
		content = converted
	}

	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("writing %s: %w", file, err)
	}

	// Kept for a file that exists; a new one gets what an editor would give it.
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(file); err == nil {
		if info.IsDir() {
			return fmt.Errorf("%s is a directory, not a file to write a specification to", file)
		}
		mode = info.Mode().Perm()
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(file)+".*.tmp")
	if err != nil {
		return fmt.Errorf("writing %s: %w", file, err)
	}
	defer os.Remove(tmp.Name()) // a no-op once the rename has happened

	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return fmt.Errorf("writing %s: %w", file, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", file, err)
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return fmt.Errorf("writing %s: %w", file, err)
	}
	if err := os.Rename(tmp.Name(), file); err != nil {
		return fmt.Errorf("writing %s: %w", file, err)
	}
	return nil
}

// pullRecord is one row of --output json, and one line of it under --watch.
type pullRecord struct {
	Time            string `json:"time,omitempty"`
	Path            string `json:"path"`
	API             string `json:"api"`
	Version         string `json:"version,omitempty"`
	PreviousVersion string `json:"previous_version,omitempty"`
	Result          string `json:"result"`
	Detail          string `json:"detail,omitempty"`
	SpecificationID string `json:"specification_id,omitempty"`
}

func (item *pullItem) record() pullRecord {
	r := pullRecord{
		Path:            item.path,
		API:             item.api,
		Version:         item.version,
		Result:          item.result,
		Detail:          item.detail,
		SpecificationID: item.specID,
	}
	if item.result == pullUpdated || item.result == pullStale {
		r.PreviousVersion = item.previous
	}
	return r
}

func renderPull(cmd *cobra.Command, format output.Format, items []*pullItem) error {
	if format == output.FormatJSON {
		records := make([]pullRecord, len(items))
		for i, item := range items {
			records[i] = item.record()
		}
		return output.JSON(cmd.OutOrStdout(), map[string]any{"data": records})
	}

	rows := make([][]string, len(items))
	for i, item := range items {
		rows[i] = []string{item.path, item.api, output.Dash(item.version), item.result}
	}
	return output.Table(cmd.OutOrStdout(), []string{"PATH", "API", "VERSION", "RESULT"}, rows)
}

// explain says what to do about a result that needs acting on, or returns ""
// for one that does not.
func (item *pullItem) explain() string {
	path := output.Sanitize(item.path)
	switch item.result {
	case pullStale:
		if item.detail != "" {
			return fmt.Sprintf("%s is missing; version %s of API %s belongs there.\nWrite it with: treblle specs pull",
				path, output.Sanitize(item.version), output.Sanitize(item.api))
		}
		return fmt.Sprintf("%s is behind version %s of API %s.\nUpdate it with: treblle specs pull",
			path, output.Sanitize(item.version), output.Sanitize(item.api))
	case pullLocalChanges:
		return fmt.Sprintf("%s holds changes that are not on Treblle, so it was left alone.\n"+
			"Upload them with treblle specs sync, or discard them with: treblle specs pull --force", path)
	case pullFailed:
		return fmt.Sprintf("%s was not pulled: %s", path, output.SanitizeMultiline(item.detail))
	}
	return ""
}

// pullVerdict explains anything that needs acting on and picks the exit code.
func pullVerdict(cmd *cobra.Command, items []*pullItem) error {
	var stale, changed, failed int
	for _, item := range items {
		switch item.result {
		case pullStale:
			stale++
		case pullLocalChanges:
			changed++
		case pullFailed:
			failed++
		}
		if text := item.explain(); text != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "\n%s\n", text)
		}
	}

	// As in sync, a fault outranks a verdict.
	if failed > 0 {
		return fmt.Errorf("%s could not be pulled", countNoun(failed, "specification"))
	}
	if changed > 0 {
		return &verdictError{code: exitVerdict, err: fmt.Errorf(
			"%s left alone because of local changes", countNoun(changed, "specification"))}
	}
	if stale > 0 {
		return &verdictError{code: exitVerdict, err: fmt.Errorf(
			"%s out of date", countNoun(stale, "specification"))}
	}
	return nil
}

// watchPull pulls, then pulls again every interval until interrupted.
//
// The first round reports every file, so it is plain what is being watched.
// After that a line is written only when something happens: a file is written,
// or a file's state changes - a problem appears, changes or clears.
func watchPull(cmd *cobra.Command, c *client.Client, workspace string, format output.Format, items []*pullItem, o pullOptions) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Fprintf(cmd.ErrOrStderr(), "Watching %s, checking every %s. Press Ctrl-C to stop.\n",
		countNoun(len(items), "specification"), o.interval)

	ticker := time.NewTicker(o.interval)
	defer ticker.Stop()

	for first := true; ; first = false {
		for _, item := range items {
			pullOne(ctx, c, workspace, item, o)
			// Interrupted mid-request: that is the user stopping the watch,
			// not a failure worth a line on the way out.
			if ctx.Err() != nil {
				return nil
			}

			state := item.result + "\x00" + item.detail
			wrote := item.result == pullCreated || item.result == pullUpdated
			if wrote {
				// What a written file settles into, so the quiet round that
				// follows is not reported as a change.
				state = pullUnchanged + "\x00"
			}
			if first || wrote || state != item.reported {
				if err := reportPull(cmd, format, item); err != nil {
					return err
				}
			}
			item.reported = state
		}

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// reportPull writes one --watch line.
func reportPull(cmd *cobra.Command, format output.Format, item *pullItem) error {
	now := time.Now()

	if format == output.FormatJSON {
		record := item.record()
		record.Time = now.UTC().Format(time.RFC3339)
		// One object per line: a stream is read as it grows, which an
		// indented document cannot be.
		line, err := json.Marshal(record)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", line)
		return err
	}

	version := output.Sanitize(item.version)
	if item.result == pullUpdated && item.previous != "" && item.previous != item.version {
		version = output.Sanitize(item.previous) + " -> " + version
	}
	line := fmt.Sprintf("%s  %-13s  %s", now.Format("15:04:05"), item.result, output.Sanitize(item.path))
	if version != "" {
		line += "  " + version
	}
	if _, err := fmt.Fprintln(cmd.OutOrStdout(), line); err != nil {
		return err
	}
	if text := item.explain(); text != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), text)
	}
	return nil
}
