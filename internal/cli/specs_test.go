package cli

import (
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const specUploadBody = `{
  "message": "Specification created",
  "data": {
    "id": "spec-1",
    "type": "OpenApiSpecification",
    "attributes": {
      "file_name": "openapi.yaml",
      "version": "2",
      "source": "user_upload",
      "created_at": "2026-09-07T08:00:00Z",
      "uploaded_by": {"id": "u-1", "name": "Ada Lovelace", "email": "ada@example.com"},
      "governance_score": {"grade": "F", "score": 0}
    }
  }
}`

func writeSpecFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The server takes the file's extension from the name in the multipart part, so
// the basename has to survive the upload intact.
func TestSpecsUploadSendsTheFileAsMultipart(t *testing.T) {
	var gotPath, gotField, gotName, gotContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path

		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil {
			t.Errorf("upload is not multipart: %v", err)
			return
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		part, err := mr.NextPart()
		if err != nil {
			t.Errorf("reading the multipart body: %v", err)
			return
		}
		gotField, gotName = part.FormName(), part.FileName()
		body, _ := io.ReadAll(part)
		gotContent = string(body)

		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, specUploadBody)
	}))
	defer srv.Close()

	path := writeSpecFile(t, "openapi.yaml", "openapi: 3.0.0\n")
	if _, _, err := runCLI(t, srv.URL, "specs", "upload", path, "--api", "api-1", "--yes"); err != nil {
		t.Fatal(err)
	}

	if gotPath != "/workspaces/ws-1/apis/api-1/documentation/specifications/upload/user" {
		t.Errorf("path = %q, want the upload route", gotPath)
	}
	if gotField != "openapi_spec" {
		t.Errorf("form field = %q, want openapi_spec", gotField)
	}
	if gotName != "openapi.yaml" {
		t.Errorf("file name = %q, want the basename to reach the server intact", gotName)
	}
	if gotContent != "openapi: 3.0.0\n" {
		t.Errorf("uploaded content = %q", gotContent)
	}
}

// A create answers 201, which the transport has to treat as success.
func TestSpecsUploadAcceptsCreated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, specUploadBody)
	}))
	defer srv.Close()

	path := writeSpecFile(t, "openapi.yaml", "openapi: 3.0.0\n")
	stdout, stderr, err := runCLI(t, srv.URL, "specs", "upload", path, "--api", "api-1", "--yes")
	if err != nil {
		t.Fatalf("upload: %v (stderr: %s)", err, stderr)
	}
	for _, want := range []string{"openapi.yaml", "version 2", "Ada Lovelace"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output missing %q:\n%s", want, stdout)
		}
	}
	// The score is recomputed by a queued job, so the user is told where to
	// read it rather than being shown a stale one.
	if !strings.Contains(stderr, "governance design-time") {
		t.Errorf("expected a pointer to the governance command, got: %q", stderr)
	}
}

// Without a terminal the write must not happen unasked. This mirrors how
// configure refuses to pick a workspace it was not given.
func TestSpecsUploadRefusesToWriteUnconfirmed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("nothing should have been uploaded without confirmation")
	}))
	defer srv.Close()

	path := writeSpecFile(t, "openapi.yaml", "openapi: 3.0.0\n")
	_, _, err := runCLI(t, srv.URL, "specs", "upload", path, "--api", "api-1")
	if err == nil {
		t.Fatal("expected an error when the upload cannot be confirmed")
	}
	if !strings.Contains(err.Error(), "--yes") {
		t.Errorf("error should name the fix, got: %v", err)
	}
}

// The extension and size are checked locally only to avoid sending a file the
// API will certainly reject. Everything about the document is left to the API.
func TestSpecsUploadRejectsUnsupportedExtension(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("nothing should have been uploaded for an unsupported file type")
	}))
	defer srv.Close()

	path := writeSpecFile(t, "openapi.txt", "openapi: 3.0.0\n")
	_, _, err := runCLI(t, srv.URL, "specs", "upload", path, "--api", "api-1", "--yes")
	if err == nil {
		t.Fatal("expected an error for an unsupported extension")
	}
	if !strings.Contains(err.Error(), "yaml") {
		t.Errorf("error should list the accepted types, got: %v", err)
	}
}

func TestSpecsUploadReportsAMissingFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("nothing should have been uploaded for a missing file")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "specs", "upload", "/nope/openapi.yaml", "--api", "api-1", "--yes")
	if err == nil {
		t.Fatal("expected an error for a missing file")
	}
}

// The API's own rejections carry a message and a detail, which are worth more
// than anything the CLI could say about the document.
func TestSpecsUploadSurfacesTheAPIsRejection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"message":"Duplicate version.","error":{"title":"Bad Request","detail":"A specification with version '2' already exists for this API."}}`)
	}))
	defer srv.Close()

	path := writeSpecFile(t, "openapi.yaml", "openapi: 3.0.0\n")
	_, _, err := runCLI(t, srv.URL, "specs", "upload", path, "--api", "api-1", "--yes")
	if err == nil {
		t.Fatal("expected the API's rejection to surface")
	}
	if !strings.Contains(err.Error(), "Duplicate version") || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("error should carry the API's message and detail, got: %v", err)
	}
}

func TestSpecsUploadRequiresAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("nothing should have been uploaded without --api")
	}))
	defer srv.Close()

	path := writeSpecFile(t, "openapi.yaml", "openapi: 3.0.0\n")
	_, _, err := runCLI(t, srv.URL, "specs", "upload", path, "--yes")
	if err == nil {
		t.Fatal("expected an error when --api is omitted")
	}
	if !strings.Contains(err.Error(), "treblle apis list") {
		t.Errorf("error should name the fix, got: %v", err)
	}
}

const specListBody = `{
  "message": "ok",
  "data": [
    {
      "id": "spec-2",
      "type": "OpenApiSpecification",
      "attributes": {
        "file_name": "openapi.yaml", "version": "2", "source": "user_upload",
        "created_at": null,
        "uploaded_by": {"id": "u-1", "name": "Ada Lovelace", "email": "ada@example.com"},
        "governance_score": {"grade": "B", "score": 84.5}
      }
    },
    {
      "id": "spec-1",
      "type": "OpenApiSpecification",
      "attributes": {
        "file_name": "generated.json", "version": "1", "source": "generated",
        "created_at": null, "uploaded_by": null,
        "governance_score": {"grade": "D", "score": 41}
      }
    }
  ],
  "meta": {"pagination": {"total": 2, "count": 2, "per_page": 20, "current_page": 1, "total_pages": 1}},
  "links": {}
}`

func TestSpecsListRendersTable(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, specListBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "specs", "list", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/workspaces/ws-1/apis/api-1/documentation/specifications" {
		t.Errorf("path = %q, want the specifications route", gotPath)
	}
	for _, want := range []string{"openapi.yaml", "generated.json", "user_upload", "B", "D"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("table missing %q:\n%s", want, stdout)
		}
	}
}

// The specifications endpoint accepts a different sort set again.
func TestSpecsListSendsMappedSort(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, specListBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "specs", "list", "--api", "api-1", "--sort", "-score"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "sort=-governance_score") {
		t.Errorf("query %q should carry the specifications sort", gotQuery)
	}
}

func TestSpecsGetRendersDetail(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, specUploadBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "specs", "get", "spec-1", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/workspaces/ws-1/apis/api-1/documentation/specifications/spec-1" {
		t.Errorf("path = %q, want the single-specification route", gotPath)
	}
	for _, want := range []string{"openapi.yaml", "Ada Lovelace", "ada@example.com"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("detail view missing %q:\n%s", want, stdout)
		}
	}
}

// A generated specification has no uploader, so those rows are dropped rather
// than rendered empty.
func TestSpecsGetOmitsAnAbsentUploader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"message":"ok","data":{"id":"spec-1","type":"OpenApiSpecification","attributes":{
		  "file_name":"generated.json","version":"1","source":"generated","created_at":null,
		  "uploaded_by":null,"governance_score":{"grade":"D","score":41}}}}`)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "specs", "get", "spec-1", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout, "Uploaded by") || strings.Contains(stdout, "Email") {
		t.Errorf("a generated spec has no uploader to show:\n%s", stdout)
	}
	if !strings.Contains(stdout, "generated.json") {
		t.Errorf("detail view missing the file name:\n%s", stdout)
	}
}
