package cli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Treblle/cli/internal/auth"
	"github.com/Treblle/cli/internal/client"
	"github.com/Treblle/cli/internal/config"
	"github.com/Treblle/cli/internal/output"
)

func newAuthCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage authentication",
	}
	cmd.AddCommand(newAuthLoginCommand(app), newAuthStatusCommand(app))
	return cmd
}

func newAuthLoginCommand(app *App) *cobra.Command {
	var withToken bool

	cmd := &cobra.Command{
		Use:   "login",
		Short: "Authenticate with a personal access token",
		Long: "Authenticate by pasting a personal access token created in your Treblle\n" +
			"developer settings. The token is validated before it is saved.\n\n" +
			"With no terminal attached the token is read from stdin, so this works in CI:\n" +
			"  echo \"$TREBLLE_PAT\" | treblle auth login",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := app.Config()
			if err != nil {
				return err
			}

			// Paste is currently the only strategy, so --with-token selects what
			// would happen anyway. The flag exists so scripts can state the
			// intent explicitly and keep working unchanged if a browser-based
			// flow later becomes the default.
			_ = withToken
			var strategy auth.Strategy = PasteStrategyFor(cmd)

			creds, err := strategy.Login(cmd.Context(), cfg)
			if err != nil {
				return err
			}

			if err := config.SaveCredentials(cfg.Name, creds); err != nil {
				return err
			}

			// Persist the profile too, so base_url and identity_url are written
			// on first login and can be edited afterwards. ToSave deliberately
			// excludes environment overrides: a one-off TREBLLE_BASE_URL must
			// not become the profile's permanent setting.
			if err := config.SaveProfile(cfg.Name, cfg.ToSave()); err != nil {
				return err
			}

			dir, _ := config.Dir()
			fmt.Fprintf(cmd.OutOrStdout(), "Saved credentials for profile %q in %s\n", cfg.Name, dir)
			fmt.Fprintf(cmd.OutOrStdout(), "Token %s\n", describeExpiry(creds.ExpiresAt))

			if cfg.Workspace == "" {
				fmt.Fprintln(cmd.OutOrStdout(), "\nNext: treblle configure   (choose a workspace)")
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&withToken, "with-token", false,
		"read the token from stdin instead of prompting (currently the default and only method)")

	return cmd
}

func newAuthStatusCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the active profile and token status",
		Long: "Show the active profile and check its token against the API.\n\n" +
			"Exits non-zero unless the token is present and usable, so it can gate a\n" +
			"script or a CI step:\n" +
			"  treblle auth status || exit 1",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := app.Config()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()

			fmt.Fprintf(out, "Profile:   %s\n", cfg.Name)
			fmt.Fprintf(out, "API:       %s\n", cfg.BaseURL)
			fmt.Fprintf(out, "Workspace: %s\n", output.Dash(cfg.Workspace))

			// Each unhealthy outcome below is returned as an error, so the exit
			// code answers "can this profile make calls?" for a script, and the
			// message is printed once, by Execute, like any other failure.
			if cfg.Token == "" {
				return fmt.Errorf("not authenticated\nRun: treblle auth login")
			}

			me, err := auth.Validate(cmd.Context(), cfg.BaseURL, cfg.Token)
			if err != nil {
				// Only an answer from the API says anything about the token. A
				// failure to get one - no network, a timeout, DNS - is reported
				// as that, or it would send the user to replace a working token.
				var apiErr *client.APIError
				var wrongApp *auth.WrongAppError
				if errors.As(err, &apiErr) || errors.As(err, &wrongApp) {
					return fmt.Errorf("token is not usable:\n%w", err)
				}
				return fmt.Errorf("could not check the token, so this says nothing about whether it is valid:\n%w", err)
			}

			fmt.Fprintf(out, "\nUser:      %s <%s>\n",
				output.Sanitize(strings.TrimSpace(me.FirstName+" "+me.LastName)), output.Sanitize(me.Email))
			fmt.Fprintf(out, "App scope: %s\n", output.Sanitize(me.AppName))
			fmt.Fprintf(out, "Token:     %s\n", describeExpiry(me.TokenExpiresAt))
			return nil
		},
	}
}

// PasteStrategyFor builds the paste strategy bound to the command's streams.
func PasteStrategyFor(cmd *cobra.Command) *auth.PasteStrategy {
	return &auth.PasteStrategy{Out: cmd.ErrOrStderr()}
}

// describeExpiry renders a token expiry.
//
// A nil expiry means the token was created with the "Never" option and is
// genuinely permanent. Rendering that as anything resembling "expired" or
// "unknown" would send users to recreate a working token, so it is stated
// plainly.
func describeExpiry(iso *string) string {
	if iso == nil || *iso == "" {
		return "never expires"
	}
	t, ok := parseTimestamp(*iso)
	if !ok {
		return "expires at " + *iso
	}
	if d := time.Until(t); d > 0 {
		return fmt.Sprintf("expires in %s (%s)", humanDuration(d), t.Format(time.DateOnly))
	}
	return fmt.Sprintf("EXPIRED %s (%s)\nRun: treblle auth login",
		output.Ago(time.Since(t)), t.Format(time.DateOnly))
}

// parseTimestamp accepts the formats the API uses for timestamps.
func parseTimestamp(s string) (time.Time, bool) {
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.000000Z",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func humanDuration(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}
