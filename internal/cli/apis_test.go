package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// apiListBody mirrors a real list response closely enough to matter: it carries
// api_key, which the live API returns for every API in the workspace.
const apiListBody = `{
  "message": "ok",
  "data": [
    {
      "id": "api-1",
      "type": "Api",
      "attributes": {
        "name": "Billing API",
        "sdk": "Laravel",
        "api_key": "SUPERSECRETAPIKEY",
        "total_requests": 1200000,
        "issues": 3,
        "score": 91,
        "governance": {"grade": "A", "overall_grade": "A"},
        "latest_request_at": null,
        "is_private": false
      }
    }
  ],
  "meta": {"pagination": {"total": 1, "count": 1, "per_page": 20, "current_page": 1, "total_pages": 1}},
  "links": {"first": "f", "last": "l", "prev": null, "next": null}
}`

func runCLI(t *testing.T, serverURL string, args ...string) (stdout, stderr string, err error) {
	t.Helper()

	t.Setenv("TREBLLE_CONFIG_DIR", t.TempDir())
	t.Setenv("TREBLLE_BASE_URL", serverURL)
	t.Setenv("TREBLLE_TOKEN", "test-token")
	t.Setenv("TREBLLE_WORKSPACE", "ws-1")
	t.Setenv("TREBLLE_PROFILE", "")
	os.Unsetenv("TREBLLE_PROFILE")

	var out, errBuf bytes.Buffer
	root := NewRootCommand("test")
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs(args)

	err = root.Execute()
	return out.String(), errBuf.String(), err
}

// The list response contains one live credential per API. Rendering the
// response generically would put every key in the workspace on screen, so the
// table is built from an explicit column list instead.
func TestAPIsListTableOmitsAPIKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, apiListBody)
	}))
	defer srv.Close()

	stdout, stderr, err := runCLI(t, srv.URL, "apis", "list")
	if err != nil {
		t.Fatalf("apis list: %v (stderr: %s)", err, stderr)
	}
	if !strings.Contains(stdout, "Billing API") {
		t.Errorf("table is missing the API name:\n%s", stdout)
	}
	if strings.Contains(stdout, "SUPERSECRETAPIKEY") || strings.Contains(stderr, "SUPERSECRETAPIKEY") {
		t.Fatalf("api_key leaked into rendered output:\n%s\n%s", stdout, stderr)
	}
}

func TestAPIsListTableFormatsColumns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, apiListBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "apis", "list")
	if err != nil {
		t.Fatal(err)
	}
	// 1_200_000 requests should be abbreviated, and a null latest_request_at
	// means the API has never been called - not a zero date. The API id comes
	// from the resource envelope, not the attributes.
	for _, want := range []string{"api-1", "1.2M", "never", "Laravel", "A"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("table missing %q:\n%s", want, stdout)
		}
	}
}

// --output json is the raw response by definition, so the fields the table
// omits stay reachable there.
func TestAPIsListJSONKeepsFullBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, apiListBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "apis", "list", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Data []struct {
			ID         string          `json:"id"`
			Attributes json.RawMessage `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, stdout)
	}
	if len(payload.Data) != 1 || payload.Data[0].ID != "api-1" {
		t.Fatalf("unexpected JSON payload: %s", stdout)
	}
	if !strings.Contains(string(payload.Data[0].Attributes), "SUPERSECRETAPIKEY") {
		t.Error("json output should preserve the response verbatim, including api_key")
	}
}

func TestAPIsListSendsFiltersAndMappedSort(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, apiListBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "apis", "list", "--search", "billing", "--sdk", "laravel", "--sort", "-requests"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"filter%5Bsearch%5D=billing", "filter%5Bsdk%5D=laravel", "sort=-num_requests"} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q missing %q", gotQuery, want)
		}
	}
}

// An unknown sort is rejected before the request, where the message can list
// the valid options, rather than as an opaque server-side error.
func TestAPIsListRejectsUnknownSort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent for an invalid sort")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "apis", "list", "--sort", "bogus")
	if err == nil {
		t.Fatal("expected an error for an unknown sort")
	}
	if !strings.Contains(err.Error(), "requests") {
		t.Errorf("error should list valid sorts, got: %v", err)
	}
}

// The API silently clamps limit to 100. Returning 100 rows for --limit 500
// would look like the complete result set.
func TestAPIsListWarnsWhenLimitExceedsServerCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, apiListBody)
	}))
	defer srv.Close()

	_, stderr, err := runCLI(t, srv.URL, "apis", "list", "--limit", "500")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "100") || !strings.Contains(stderr, "--all") {
		t.Errorf("expected a note about the 100-result cap and --all, got: %q", stderr)
	}
}

func TestAPIsListEmptyWorkspace(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[],"meta":{"pagination":{"total":0,"count":0,"per_page":20,"current_page":1,"total_pages":1}}}`)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "apis", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "No APIs found") {
		t.Errorf("expected an empty-state message, got:\n%s", stdout)
	}
}

func TestMissingWorkspaceNamesTheFix(t *testing.T) {
	t.Setenv("TREBLLE_CONFIG_DIR", t.TempDir())
	t.Setenv("TREBLLE_TOKEN", "test-token")
	t.Setenv("TREBLLE_WORKSPACE", "")
	os.Unsetenv("TREBLLE_WORKSPACE")

	var out, errBuf bytes.Buffer
	root := NewRootCommand("test")
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs([]string{"apis", "list"})

	err := root.Execute()
	if err == nil {
		t.Fatal("expected an error when no workspace is configured")
	}
	if !strings.Contains(err.Error(), "treblle configure") {
		t.Errorf("error should name the fix, got: %v", err)
	}
}

func TestMissingTokenNamesTheFix(t *testing.T) {
	t.Setenv("TREBLLE_CONFIG_DIR", t.TempDir())
	t.Setenv("TREBLLE_TOKEN", "")
	os.Unsetenv("TREBLLE_TOKEN")
	t.Setenv("TREBLLE_WORKSPACE", "ws-1")

	var out, errBuf bytes.Buffer
	root := NewRootCommand("test")
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs([]string{"apis", "list"})

	err := root.Execute()
	if err == nil {
		t.Fatal("expected an error when no token is configured")
	}
	if !strings.Contains(err.Error(), "treblle auth login") {
		t.Errorf("error should name the fix, got: %v", err)
	}
}

// --all merges pages, so the server's per-page meta no longer describes the
// result. It must still be present, or a `jq .meta.pagination.total` pipeline
// silently returns null only when --all is used.
func TestAPIsListAllStillEmitsMeta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, apiListBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "apis", "list", "--all", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Data []json.RawMessage `json:"data"`
		Meta struct {
			Pagination struct {
				Total int `json:"total"`
			} `json:"pagination"`
		} `json:"meta"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, stdout)
	}
	if payload.Meta.Pagination.Total != len(payload.Data) {
		t.Errorf("meta.pagination.total = %d, want %d (the merged count)",
			payload.Meta.Pagination.Total, len(payload.Data))
	}
}

// A single API carries api_key just as the list does, and a detail view is as
// likely to be on a shared screen or in a pasted log.
func TestAPIsGetOmitsAPIKey(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, `{"message":"ok","data":{"id":"api-1","type":"Api","attributes":{
		  "name":"Billing API","sdk":"Laravel","type":"REST","api_url":"https://api.example.com",
		  "api_key":"SUPERSECRETAPIKEY","total_requests":1200000,"issues":3,
		  "governance":{"grade":"A"},"latest_request_at":null,"is_private":false}}}`)
	}))
	defer srv.Close()

	stdout, stderr, err := runCLI(t, srv.URL, "apis", "get", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/workspaces/ws-1/apis/api-1" {
		t.Errorf("path = %q, want the single-API route", gotPath)
	}
	if strings.Contains(stdout, "SUPERSECRETAPIKEY") || strings.Contains(stderr, "SUPERSECRETAPIKEY") {
		t.Fatalf("api_key leaked into the detail view:\n%s\n%s", stdout, stderr)
	}
	for _, want := range []string{"Billing API", "https://api.example.com", "1.2M", "never"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("detail view missing %q:\n%s", want, stdout)
		}
	}
}
