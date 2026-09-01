package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

const workspacesBody = `{
  "message":"ok",
  "data":[
    {"id":"wsp_1","type":"Workspace","attributes":{"name":"Acme","treblle_api_token":"WORKSPACESECRET"}},
    {"id":"wsp_2","type":"Workspace","attributes":{"name":"Globex","treblle_api_token":"OTHERSECRET"}}
  ],
  "meta":{"pagination":{"total":2,"count":2,"per_page":20,"current_page":1,"total_pages":1}}
}`

func runConfigure(t *testing.T, serverURL string, args ...string) (string, string, error) {
	t.Helper()
	t.Setenv("TREBLLE_CONFIG_DIR", t.TempDir())
	t.Setenv("TREBLLE_BASE_URL", serverURL)
	t.Setenv("TREBLLE_TOKEN", "test-token")
	t.Setenv("TREBLLE_PROFILE", "")
	os.Unsetenv("TREBLLE_PROFILE")
	os.Unsetenv("TREBLLE_WORKSPACE")

	var out, errBuf bytes.Buffer
	root := NewRootCommand("test")
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errBuf.String(), err
}

// An explicitly named workspace is the answer, so no picker is needed and the
// command works without a terminal.
func TestConfigureAcceptsExplicitWorkspace(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("workspaces should not be listed when one is named: %s", r.URL.Path)
	}))
	defer srv.Close()

	stdout, _, err := runConfigure(t, srv.URL, "configure", "--workspace", "wsp_9")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "wsp_9") {
		t.Errorf("expected the named workspace to be saved:\n%s", stdout)
	}
}

// With several workspaces and no terminal there is nothing to prompt with, so
// the command must fail with the ids rather than hang.
func TestConfigureWithoutTerminalListsWorkspaces(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, workspacesBody)
	}))
	defer srv.Close()

	_, _, err := runConfigure(t, srv.URL, "configure")
	if err == nil {
		t.Fatal("expected an error when a picker cannot be shown")
	}
	for _, want := range []string{"wsp_1", "wsp_2", "--workspace"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q, got: %v", want, err)
		}
	}
	// The listing must not carry the workspace's own API token.
	if strings.Contains(err.Error(), "WORKSPACESECRET") {
		t.Error("workspace listing leaked treblle_api_token")
	}
}

// One workspace needs no question, so this path works headlessly too.
func TestConfigureAutoSelectsSoleWorkspace(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"message":"ok","data":[{"id":"wsp_only","type":"Workspace","attributes":{"name":"Solo"}}],
		 "meta":{"pagination":{"total":1,"count":1,"per_page":20,"current_page":1,"total_pages":1}}}`)
	}))
	defer srv.Close()

	stdout, _, err := runConfigure(t, srv.URL, "configure")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "wsp_only") {
		t.Errorf("expected the sole workspace to be chosen:\n%s", stdout)
	}
}
