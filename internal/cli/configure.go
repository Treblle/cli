package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Treblle/cli/internal/client"
	"github.com/Treblle/cli/internal/config"
	"github.com/Treblle/cli/internal/output"
)

func newConfigureCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "configure",
		Short: "Set up a profile: authenticate and choose a workspace",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			out := cmd.OutOrStdout()

			cfg, err := app.Config()
			if err != nil {
				return err
			}

			// Authenticate first if needed; a workspace cannot be listed
			// without a token.
			if cfg.Token == "" {
				strategy := PasteStrategyFor(cmd)
				creds, err := strategy.Login(ctx, cfg)
				if err != nil {
					return err
				}
				if err := config.SaveCredentials(cfg.Name, creds); err != nil {
					return err
				}
				cfg.Credentials = creds
			}

			// An explicitly supplied workspace is taken as the answer. A value
			// merely loaded from the profile is not, or re-running configure
			// could never change the workspace it already saved.
			chosen := cfg.Workspace
			if !workspaceGiven(cmd) {
				chosen, err = selectWorkspace(ctx, cfg)
				if err != nil {
					return err
				}
			}
			cfg.SetWorkspace(chosen)

			// ToSave writes what came from the file plus this choice, so an
			// environment override used for a single command is not made
			// permanent.
			if err := config.SaveProfile(cfg.Name, cfg.ToSave()); err != nil {
				return err
			}

			dir, _ := config.Dir()
			fmt.Fprintf(out, "Profile %q configured in %s\n", cfg.Name, dir)
			fmt.Fprintf(out, "Workspace: %s\n", cfg.Workspace)
			fmt.Fprintln(out, "\nNext: treblle apis list")
			return nil
		},
	}

	return cmd
}

// workspaceGiven reports whether the caller named a workspace explicitly,
// through the global --workspace flag or TREBLLE_WORKSPACE, as opposed to one
// already stored in the profile.
func workspaceGiven(cmd *cobra.Command) bool {
	if f := cmd.Root().PersistentFlags().Lookup("workspace"); f != nil && f.Changed {
		return true
	}
	return config.EnvWorkspaceSet()
}

// selectWorkspace lists the caller's workspaces and asks which to use.
func selectWorkspace(ctx context.Context, cfg *config.Resolved) (string, error) {
	c := client.New(cfg.BaseURL, cfg.Token)

	// Attributes are kept raw so a workspace's treblle_api_token is never
	// bound to a struct that could later be rendered.
	items, err := client.GetAllPages[json.RawMessage](ctx, c, client.RouteWorkspaces, nil)
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "", fmt.Errorf("no workspaces found for this account")
	}

	type ws struct{ id, name string }
	list := make([]ws, 0, len(items))
	for _, item := range items {
		var w client.Workspace
		if err := json.Unmarshal(item.Attributes, &w); err != nil {
			return "", fmt.Errorf("decoding workspace %s: %w", item.ID, err)
		}
		list = append(list, ws{id: output.Sanitize(item.ID), name: output.Sanitize(w.Name)})
	}

	// A single workspace needs no question.
	if len(list) == 1 {
		return list[0].id, nil
	}

	// Never prompt without a terminal: in CI this would hang until timeout
	// rather than failing with something actionable.
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		var b []string
		for _, w := range list {
			b = append(b, fmt.Sprintf("  %s  %s", w.id, w.name))
		}
		return "", fmt.Errorf(
			"cannot prompt for a workspace without a terminal\nRe-run with --workspace <id>. Available workspaces:\n%s",
			joinLines(b))
	}

	opts := make([]huh.Option[string], 0, len(list))
	for _, w := range list {
		opts = append(opts, huh.NewOption(fmt.Sprintf("%s (%s)", w.name, w.id), w.id))
	}

	var selected string
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title("Select a workspace").
			Options(opts...).
			Value(&selected),
	))
	if err := form.Run(); err != nil {
		return "", err
	}
	return selected, nil
}

func joinLines(lines []string) string {
	out := ""
	for i, l := range lines {
		if i > 0 {
			out += "\n"
		}
		out += l
	}
	return out
}
