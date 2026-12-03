package auth

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/Treblle/cli/internal/config"
	"github.com/Treblle/cli/internal/output"
)

// PasteStrategy takes a personal access token the user creates in their Treblle
// developer settings and pastes in.
type PasteStrategy struct {
	// In and Out default to stdin/stderr; tests override them.
	In  *os.File
	Out io.Writer
}

func (s *PasteStrategy) Name() string { return "paste" }

func (s *PasteStrategy) in() *os.File {
	if s.In != nil {
		return s.In
	}
	return os.Stdin
}

// Prompts and progress go to stderr so that stdout stays clean for piping.
func (s *PasteStrategy) out() io.Writer {
	if s.Out != nil {
		return s.Out
	}
	return os.Stderr
}

func (s *PasteStrategy) Login(ctx context.Context, profile *config.Resolved) (config.Credentials, error) {
	token, err := s.readToken(profile)
	if err != nil {
		return config.Credentials{}, err
	}
	if token == "" {
		return config.Credentials{}, fmt.Errorf("no token provided")
	}

	fmt.Fprintln(s.out(), "Validating token...")

	// Validate before persisting: an invalid or wrongly scoped token must never
	// reach disk, or the next command fails somewhere far from the cause.
	me, err := Validate(ctx, profile.BaseURL, token)
	if err != nil {
		return config.Credentials{}, err
	}

	fmt.Fprintf(s.out(), "Authenticated as %s <%s>\n",
		output.Sanitize(strings.TrimSpace(me.FirstName+" "+me.LastName)), output.Sanitize(me.Email))

	return config.Credentials{
		Token:     token,
		ExpiresAt: me.TokenExpiresAt,
		App:       me.AppName,
	}, nil
}

func (s *PasteStrategy) readToken(profile *config.Resolved) (string, error) {
	in := s.in()
	fd := int(in.Fd())

	// Without a terminal (CI, a pipe, a container) read a plain line instead of
	// prompting, so `echo $TOKEN | treblle auth login --with-token` works and
	// nothing blocks waiting for input that will never come.
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && err != io.EOF {
			return "", fmt.Errorf("reading token from stdin: %w", err)
		}
		return strings.TrimSpace(line), nil
	}

	s.printInstructions(profile)

	fmt.Fprint(s.out(), "Paste token: ")
	// ReadPassword keeps the token off the screen. It is read here rather than
	// accepted as a flag because arguments are visible to any process via ps
	// and are recorded in shell history.
	raw, err := term.ReadPassword(fd)
	fmt.Fprintln(s.out())
	if err != nil {
		return "", fmt.Errorf("reading token: %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
}

func (s *PasteStrategy) printInstructions(profile *config.Resolved) {
	out := s.out()
	fmt.Fprintln(out, "Create a personal access token in your Treblle developer settings:")
	fmt.Fprintf(out, "  %s/developer-settings\n", strings.TrimRight(profile.IdentityURL, "/"))
	fmt.Fprintln(out)
	// Both of these are invisible in the UI at the moment they matter: the app
	// selector defaults elsewhere, and token creation silently refuses without
	// multi-factor authentication enabled.
	fmt.Fprintf(out, "  - Set the app to %q, or the token will have no permissions here.\n", config.RequiredApp)
	fmt.Fprintln(out, "  - Multi-factor authentication must be enabled, or the token cannot be created.")
	fmt.Fprintln(out, "  - Choose \"Never\" for the expiry if you do not want to repeat this.")
	fmt.Fprintln(out)
}
