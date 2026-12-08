package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Treblle/cli/internal/output"
)

// The reference is built from the command tree rather than written by hand, so
// a command or flag cannot be added without appearing in it. Only what the
// tree does not hold - the environment and the exit codes - is listed here.

type docsReference struct {
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Description string            `json:"description"`
	Usage       string            `json:"usage"`
	Notes       []string          `json:"notes"`
	GlobalFlags []docsFlag        `json:"global_flags"`
	Environment []docsEnvironment `json:"environment"`
	ExitCodes   []docsExitCode    `json:"exit_codes"`
	Commands    []docsCommand     `json:"commands"`
}

type docsCommand struct {
	// Command is the full path, as typed: "treblle specs sync".
	Command     string   `json:"command"`
	Usage       string   `json:"usage"`
	Summary     string   `json:"summary"`
	Description string   `json:"description,omitempty"`
	Aliases     []string `json:"aliases,omitempty"`
	// Runnable is false for a group, which only holds subcommands.
	Runnable    bool       `json:"runnable"`
	Subcommands []string   `json:"subcommands,omitempty"`
	Flags       []docsFlag `json:"flags,omitempty"`
	Examples    []string   `json:"examples,omitempty"`
}

type docsFlag struct {
	Name        string `json:"name"`
	Shorthand   string `json:"shorthand,omitempty"`
	Type        string `json:"type"`
	Default     string `json:"default,omitempty"`
	Description string `json:"description"`
}

type docsEnvironment struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type docsExitCode struct {
	Code    int    `json:"code"`
	Meaning string `json:"meaning"`
}

var docsNotes = []string{
	"Every command that reads from the API accepts --output json (-o json), which prints the API response unchanged on stdout. Errors and prompts go to stderr.",
	"Nothing prompts without a terminal. The commands that write (specs upload, specs sync) need --yes there, or --dry-run to only report.",
	"In CI, set TREBLLE_TOKEN and TREBLLE_WORKSPACE instead of running auth login and configure.",
	"Ids for --api come from: treblle apis list",
	"A score is recalculated asynchronously after an upload, so reading it straight away returns the previous version's report.",
}

var docsEnvironmentVars = []docsEnvironment{
	{"TREBLLE_TOKEN", "Personal access token. Replaces: treblle auth login"},
	{"TREBLLE_WORKSPACE", "Workspace id. Replaces: treblle configure"},
	{"TREBLLE_BASE_URL", "API base URL. Must be https://, except for localhost"},
	{"TREBLLE_PROFILE", "Configuration profile to use"},
	{"TREBLLE_CONFIG_DIR", "Configuration directory (default ~/.treblle)"},
}

var docsExitCodes = []docsExitCode{
	{exitOK, "Success"},
	{exitFailure, "The command failed: no credentials, no workspace, a bad flag, a network or API error"},
	{exitVerdict, "A verdict about the API rather than a fault in the run: a score below --fail-under, or specs sync finding a specification that changed without a new info.version (or an unmapped one under --strict)"},
}

func newDocsCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "docs",
		Short: "Print a reference of every command and flag, for people and AI agents",
		Long: "Print everything this CLI can do in one document: every command, its\n" +
			"flags and defaults, examples, the environment variables and the exit codes.\n\n" +
			"It is generated from the commands themselves, so it always matches the\n" +
			"installed version, and it needs no credentials. The default is Markdown;\n" +
			"--output json gives the same content as structured data.",
		Example: "  treblle docs\n" +
			"  treblle docs --output json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// The flag is read directly rather than through the profile, so the
			// reference is available before anything has been configured.
			format, err := output.ParseFormat(app.outputFlag)
			if err != nil {
				return err
			}
			ref := buildDocs(cmd.Root())
			if format == output.FormatJSON {
				return output.JSON(cmd.OutOrStdout(), ref)
			}
			return renderDocs(cmd.OutOrStdout(), ref)
		},
	}
}

func buildDocs(root *cobra.Command) docsReference {
	ref := docsReference{
		Name:        root.Name(),
		Version:     root.Version,
		Description: root.Short,
		Usage:       root.Name() + " <command> [subcommand] [flags]",
		Notes:       docsNotes,
		GlobalFlags: docsFlags(root.PersistentFlags()),
		Environment: docsEnvironmentVars,
		ExitCodes:   docsExitCodes,
	}
	for _, c := range root.Commands() {
		ref.Commands = appendDocsCommands(ref.Commands, c)
	}
	return ref
}

// appendDocsCommands adds c and everything under it, depth first, so a group
// is followed by its subcommands.
func appendDocsCommands(list []docsCommand, c *cobra.Command) []docsCommand {
	if !documented(c) {
		return list
	}

	entry := docsCommand{
		Command:  c.CommandPath(),
		Usage:    c.UseLine(),
		Summary:  c.Short,
		Aliases:  c.Aliases,
		Runnable: c.Runnable(),
		Flags:    docsFlags(c.LocalNonPersistentFlags()),
		Examples: docsExamples(c.Example),
	}
	// Help text opens by restating the summary, which is already its own
	// field, so only what follows is kept.
	long := strings.TrimSpace(c.Long)
	long = strings.TrimPrefix(long, strings.TrimSuffix(c.Short, ".")+".")
	entry.Description = strings.TrimSpace(long)

	var children []*cobra.Command
	for _, sub := range c.Commands() {
		if documented(sub) {
			children = append(children, sub)
			entry.Subcommands = append(entry.Subcommands, sub.CommandPath())
		}
	}

	list = append(list, entry)
	for _, sub := range children {
		list = appendDocsCommands(list, sub)
	}
	return list
}

// documented leaves out hidden commands and the two cobra adds itself, which
// say nothing about Treblle.
func documented(c *cobra.Command) bool {
	return !c.Hidden && c.Name() != "help" && c.Name() != "completion"
}

func docsFlags(set *pflag.FlagSet) []docsFlag {
	var flags []docsFlag
	set.VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" {
			return
		}
		flag := docsFlag{
			Name:        "--" + f.Name,
			Type:        f.Value.Type(),
			Description: f.Usage,
		}
		if f.Shorthand != "" {
			flag.Shorthand = "-" + f.Shorthand
		}
		// A zero default is the absence of one, and saying "false" or "[]"
		// about every flag would bury the defaults that matter.
		if d := f.DefValue; d != "" && d != "false" && d != "0" && d != "[]" {
			flag.Default = d
		}
		flags = append(flags, flag)
	})
	return flags
}

func docsExamples(example string) []string {
	var lines []string
	for line := range strings.SplitSeq(example, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func renderDocs(w io.Writer, ref docsReference) error {
	var b strings.Builder

	fmt.Fprintf(&b, "# %s CLI reference\n\n", ref.Name)
	fmt.Fprintf(&b, "%s. Version %s.\n\n", ref.Description, ref.Version)
	fmt.Fprintf(&b, "Usage: `%s`\n\n", ref.Usage)
	b.WriteString("The same reference as structured data: `treblle docs --output json`\n\n")

	b.WriteString("## Good to know\n\n")
	for _, note := range ref.Notes {
		fmt.Fprintf(&b, "- %s\n", note)
	}

	b.WriteString("\n## Global flags\n\n")
	writeDocsFlags(&b, ref.GlobalFlags)

	b.WriteString("\n## Environment variables\n\n")
	for _, e := range ref.Environment {
		fmt.Fprintf(&b, "- `%s`: %s\n", e.Name, e.Description)
	}

	b.WriteString("\n## Exit codes\n\n")
	for _, e := range ref.ExitCodes {
		fmt.Fprintf(&b, "- `%d`: %s\n", e.Code, e.Meaning)
	}

	b.WriteString("\n## Commands\n")
	for _, c := range ref.Commands {
		fmt.Fprintf(&b, "\n### %s\n\n%s.\n", c.Command, strings.TrimSuffix(c.Summary, "."))
		if c.Runnable {
			fmt.Fprintf(&b, "\nUsage: `%s`\n", c.Usage)
		}
		if len(c.Aliases) > 0 {
			fmt.Fprintf(&b, "\nAliases: `%s`\n", strings.Join(c.Aliases, "`, `"))
		}
		if c.Description != "" {
			fmt.Fprintf(&b, "\n```text\n%s\n```\n", c.Description)
		}
		if len(c.Subcommands) > 0 {
			fmt.Fprintf(&b, "\nSubcommands: `%s`\n", strings.Join(c.Subcommands, "`, `"))
		}
		if len(c.Flags) > 0 {
			b.WriteString("\nFlags:\n\n")
			writeDocsFlags(&b, c.Flags)
		}
		if len(c.Examples) > 0 {
			fmt.Fprintf(&b, "\nExamples:\n\n```bash\n%s\n```\n", strings.Join(c.Examples, "\n"))
		}
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func writeDocsFlags(b *strings.Builder, flags []docsFlag) {
	for _, f := range flags {
		name := f.Name
		if f.Shorthand != "" {
			name = f.Shorthand + ", " + name
		}
		// A flag's help can wrap; the list item has to stay on one line.
		description := strings.Join(strings.Fields(f.Description), " ")
		fmt.Fprintf(b, "- `%s` (%s): %s", name, f.Type, description)
		if f.Default != "" {
			fmt.Fprintf(b, " Default: `%s`.", f.Default)
		}
		b.WriteString("\n")
	}
}
