// Package cli wires the cobra commands together.
package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Treblle/cli/internal/client"
	"github.com/Treblle/cli/internal/config"
	"github.com/Treblle/cli/internal/output"
)

// App carries the global flags and lazily resolves configuration, so a command
// that does not need credentials never fails for lack of them.
type App struct {
	profileFlag   string
	workspaceFlag string
	outputFlag    string

	resolved *config.Resolved
}

// Config resolves the active profile once, layering the global flags over the
// files and environment.
func (a *App) Config() (*config.Resolved, error) {
	if a.resolved != nil {
		return a.resolved, nil
	}
	r, err := config.Load(a.profileFlag)
	if err != nil {
		return nil, err
	}
	if a.workspaceFlag != "" {
		r.Workspace = a.workspaceFlag
	}
	if a.outputFlag != "" {
		r.Output = a.outputFlag
	}
	a.resolved = r
	return r, nil
}

// Client returns an authenticated client, or an error naming the command that
// fixes a missing token.
func (a *App) Client() (*client.Client, *config.Resolved, error) {
	cfg, err := a.Config()
	if err != nil {
		return nil, nil, err
	}
	if cfg.Token == "" {
		return nil, nil, fmt.Errorf(
			"no credentials for profile %q\nRun: treblle auth login", cfg.Name)
	}
	return client.New(cfg.BaseURL, cfg.Token), cfg, nil
}

// Workspace returns the active workspace id, or an error naming the fix.
func (a *App) Workspace() (string, error) {
	cfg, err := a.Config()
	if err != nil {
		return "", err
	}
	if cfg.Workspace == "" {
		return "", fmt.Errorf(
			"no workspace selected for profile %q\nRun: treblle configure", cfg.Name)
	}
	return cfg.Workspace, nil
}

// Format returns the resolved output format.
func (a *App) Format() (output.Format, error) {
	cfg, err := a.Config()
	if err != nil {
		return "", err
	}
	return output.ParseFormat(cfg.Output)
}

// resolve gathers the three things every API-backed command needs, in the order
// whose error is most useful first: no credentials, then no workspace, then an
// unusable --output.
func (a *App) resolve() (*client.Client, string, output.Format, error) {
	c, _, err := a.Client()
	if err != nil {
		return nil, "", "", err
	}
	workspace, err := a.Workspace()
	if err != nil {
		return nil, "", "", err
	}
	format, err := a.Format()
	if err != nil {
		return nil, "", "", err
	}
	return c, workspace, format, nil
}

// NewRootCommand builds the command tree.
func NewRootCommand(version string) *cobra.Command {
	app := &App{}

	root := &cobra.Command{
		Use:     "treblle",
		Short:   "Interact with the Treblle Platform API",
		Version: version,
		// Errors are printed once, by main, in a consistent format. Usage is
		// suppressed so a runtime failure does not bury the message under a
		// wall of flags.
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	pf := root.PersistentFlags()
	pf.StringVar(&app.profileFlag, "profile", "", "configuration profile to use (env: TREBLLE_PROFILE)")
	pf.StringVar(&app.workspaceFlag, "workspace", "", "workspace id to operate on (env: TREBLLE_WORKSPACE)")
	pf.StringVarP(&app.outputFlag, "output", "o", "", "output format: table, json")

	root.AddCommand(
		newAuthCommand(app),
		newConfigureCommand(app),
		newAPIsCommand(app),
		newRequestsCommand(app),
		newEndpointsCommand(app),
		newSpecsCommand(app),
		newScoreCommand(app),
		newLegacyGovernanceCommand(app),
		newDocsCommand(app),
	)

	return root
}

// Execute runs the CLI and returns the process exit code.
func Execute(version string) int {
	client.Version = version

	err := NewRootCommand(version).Execute()
	if err != nil {
		// An API error quotes the server's message, which can in turn quote
		// request data, so it gets the same treatment as a table cell.
		fmt.Fprintf(os.Stderr, "Error: %s\n", output.SanitizeMultiline(err.Error()))
	}
	return exitCode(err)
}

// Exit codes. A score gate that is not met is a verdict about the API,
// not a fault in the run, so it is kept distinct: a pipeline needs to tell
// "the score is too low" from "the token expired" without parsing stderr.
const (
	exitOK      = 0
	exitFailure = 1
	exitVerdict = 2
)

// verdictError is a failure the CLI reports with its own exit code. It wraps
// the underlying error so errors.Is and errors.As still reach it.
type verdictError struct {
	code int
	err  error
}

func (e *verdictError) Error() string { return e.err.Error() }
func (e *verdictError) Unwrap() error { return e.err }

// exitCode maps an error from the command tree to a process exit code. It is
// separate from Execute so the mapping is testable without running the whole
// binary.
func exitCode(err error) int {
	if err == nil {
		return exitOK
	}
	var v *verdictError
	if errors.As(err, &v) {
		return v.code
	}
	return exitFailure
}
