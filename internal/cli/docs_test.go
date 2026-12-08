package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// docsServer fails the test if the reference reaches for the API: it describes
// the binary, so it has to work offline.
func docsServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("docs should make no request, got %s %s", r.Method, r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The reference is only worth trusting if nothing can be left out of it, so it
// is checked against the command tree rather than against a list kept here.
func TestDocsCoversEveryCommandAndFlag(t *testing.T) {
	stdout, _, err := runCLI(t, docsServer(t).URL, "docs", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var ref docsReference
	if err := json.Unmarshal([]byte(stdout), &ref); err != nil {
		t.Fatalf("docs -o json is not valid JSON: %v\n%s", err, stdout)
	}

	flagsOf := map[string]map[string]bool{}
	for _, c := range ref.Commands {
		flagsOf[c.Command] = map[string]bool{}
		for _, f := range c.Flags {
			flagsOf[c.Command][f.Name] = true
		}
	}

	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if !documented(sub) {
				continue
			}
			flags, ok := flagsOf[sub.CommandPath()]
			if !ok {
				t.Errorf("%q is missing from the reference", sub.CommandPath())
				continue
			}
			for _, f := range docsFlags(sub.LocalNonPersistentFlags()) {
				if !flags[f.Name] {
					t.Errorf("%s %s is missing from the reference", sub.CommandPath(), f.Name)
				}
			}
			walk(sub)
		}
	}
	walk(NewRootCommand("test"))

	for _, want := range []string{"treblle specs sync", "treblle score design-time", "treblle docs"} {
		if _, ok := flagsOf[want]; !ok {
			t.Errorf("expected %q in the reference", want)
		}
	}
	if !flagsOf["treblle specs sync"]["--dry-run"] || !flagsOf["treblle score design-time"]["--fail-under"] {
		t.Error("expected the flags of specs sync and score design-time in the reference")
	}
	if len(ref.GlobalFlags) == 0 || len(ref.Environment) == 0 || len(ref.ExitCodes) != 3 {
		t.Errorf("expected global flags, environment and three exit codes, got %d, %d, %d",
			len(ref.GlobalFlags), len(ref.Environment), len(ref.ExitCodes))
	}
}

func TestDocsLeavesOutHiddenCommands(t *testing.T) {
	for _, args := range [][]string{{"docs"}, {"docs", "-o", "json"}} {
		stdout, _, err := runCLI(t, docsServer(t).URL, args...)
		if err != nil {
			t.Fatal(err)
		}
		for _, hidden := range []string{"treblle governance", "treblle completion", "treblle help"} {
			if strings.Contains(stdout, hidden) {
				t.Errorf("%v should not mention %q", args, hidden)
			}
		}
	}
}

func TestDocsMarkdownListsCommandsFlagsAndExamples(t *testing.T) {
	stdout, _, err := runCLI(t, docsServer(t).URL, "docs")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# treblle CLI reference",
		"## Exit codes",
		"`TREBLLE_TOKEN`",
		"### treblle specs sync",
		"`--dry-run` (bool)",
		"treblle specs sync --api <id> --dry-run",
		"### treblle score run-time",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("markdown reference is missing %q", want)
		}
	}
}

// An agent reads the reference before anything is set up, so it must not ask
// for a token or a workspace.
func TestDocsNeedsNoCredentials(t *testing.T) {
	t.Setenv("TREBLLE_CONFIG_DIR", t.TempDir())
	t.Setenv("TREBLLE_TOKEN", "")
	t.Setenv("TREBLLE_WORKSPACE", "")
	t.Setenv("TREBLLE_BASE_URL", "")

	var out strings.Builder
	root := NewRootCommand("test")
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"docs"})
	if err := root.Execute(); err != nil {
		t.Fatalf("docs without credentials: %v", err)
	}
	if !strings.Contains(out.String(), "### treblle apis list") {
		t.Errorf("expected the reference, got:\n%s", out.String())
	}
}

func TestDocsRejectsAnUnknownFormat(t *testing.T) {
	if _, _, err := runCLI(t, docsServer(t).URL, "docs", "-o", "xml"); err == nil {
		t.Fatal("expected an error for an unknown output format")
	}
}
