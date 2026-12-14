package cli

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeSpecStore stands in for the specification routes: it lists the versions
// each API holds, serves their content, and records uploads.
type fakeSpecStore struct {
	t *testing.T
	// stored maps api id to version to the document held under it.
	stored map[string]map[string]string

	mu        sync.Mutex
	uploads   []string // "api-id/file-name"
	downloads int
	// rejectUploads makes every upload answer 422.
	rejectUploads bool
	// wrapDownloads serves a download the way the live API does: as JSON
	// carrying the file base64-encoded, rather than the file itself.
	wrapDownloads bool
}

func (f *fakeSpecStore) server() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		// /workspaces/ws-1/apis/{api}/documentation/specifications[/...]
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) < 6 || parts[0] != "workspaces" || parts[4] != "documentation" || parts[5] != "specifications" {
			f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		api, rest := parts[3], parts[6:]
		versions, known := f.stored[api]

		switch {
		case r.Method == http.MethodGet && len(rest) == 0:
			if !known {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"message": "API not found"}`)
				return
			}
			var data []string
			for version := range versions {
				data = append(data, fmt.Sprintf(
					`{"id": "spec-%s", "type": "OpenApiSpecification", "attributes": {"file_name": "openapi.yaml", "version": %q}}`,
					version, version))
			}
			fmt.Fprintf(w, `{"data": [%s], "meta": {"pagination": {"total": %d, "count": %d, "per_page": 100, "current_page": 1, "total_pages": 1}}}`,
				strings.Join(data, ","), len(data), len(data))

		case r.Method == http.MethodGet && len(rest) == 2 && rest[1] == "download":
			f.downloads++
			doc := versions[strings.TrimPrefix(rest[0], "spec-")]
			if f.wrapDownloads {
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]string{
					"content":   base64.StdEncoding.EncodeToString([]byte(doc)),
					"filename":  "openapi.yaml",
					"mime_type": "application/yaml",
				})
				return
			}
			fmt.Fprint(w, doc)

		case r.Method == http.MethodPost && len(rest) == 2 && rest[0] == "upload":
			if f.rejectUploads {
				w.WriteHeader(http.StatusUnprocessableEntity)
				fmt.Fprint(w, `{"message": "The specification is invalid"}`)
				return
			}
			file, header, err := r.FormFile("openapi_spec")
			if err != nil {
				f.t.Errorf("upload carried no openapi_spec file: %v", err)
				return
			}
			io.Copy(io.Discard, file)
			f.uploads = append(f.uploads, api+"/"+header.Filename)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"data": {"id": "spec-new", "type": "OpenApiSpecification", "attributes": {}}}`)

		default:
			f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

// writeRepo lays out files under a fresh directory, keyed by slash path.
func writeRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func specDoc(version, description string) string {
	return fmt.Sprintf("openapi: 3.0.3\ninfo:\n  title: Billing\n  version: %s\n  description: %s\npaths: {}\n", version, description)
}

func verdictCode(err error) int {
	var v *verdictError
	if errors.As(err, &v) {
		return v.code
	}
	return 0
}

func TestSpecsSyncUploadsAVersionTheAPIDoesNotHold(t *testing.T) {
	store := &fakeSpecStore{t: t, stored: map[string]map[string]string{"api-1": {"1.0.0": specDoc("1.0.0", "first")}}}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{
		"api/openapi.yaml": specDoc("1.1.0", "second"),
		"swagger.yaml":     "swagger: \"2.0\"\n",
		"compose.yaml":     "services: {}\n",
	})
	stdout, stderr, err := runCLI(t, srv.URL, "specs", "sync", root, "--api", "api-1", "--yes")
	if err != nil {
		t.Fatalf("sync: %v (stderr: %s)", err, stderr)
	}

	if len(store.uploads) != 1 || store.uploads[0] != "api-1/openapi.yaml" {
		t.Errorf("uploads = %v, want the one new version", store.uploads)
	}
	if store.downloads != 0 {
		t.Errorf("downloaded %d documents; a new version has nothing to be compared with", store.downloads)
	}
	for _, want := range []string{"api/openapi.yaml", "1.1.0", "uploaded"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output missing %q:\n%s", want, stdout)
		}
	}
	if !strings.Contains(stderr, "score design-time") {
		t.Errorf("expected a pointer to the score command, got: %q", stderr)
	}
}

// Reformatting is not a change, and the server strips a leading "v", so "v1.0.0"
// on disk is the "1.0.0" it already holds.
func TestSpecsSyncLeavesAnUnchangedVersionAlone(t *testing.T) {
	store := &fakeSpecStore{t: t, stored: map[string]map[string]string{"api-1": {"1.0.0": specDoc("v1.0.0", "first")}}}
	srv := store.server()
	defer srv.Close()

	reformatted := "# reformatted\ninfo: {description: first, version: v1.0.0, title: Billing}\npaths: {}\nopenapi: \"3.0.3\"\n"
	root := writeRepo(t, map[string]string{"openapi.yaml": reformatted})

	stdout, stderr, err := runCLI(t, srv.URL, "specs", "sync", root, "--api", "api-1", "--yes")
	if err != nil {
		t.Fatalf("sync: %v (stderr: %s)", err, stderr)
	}
	if len(store.uploads) != 0 {
		t.Errorf("uploads = %v, want none", store.uploads)
	}
	if !strings.Contains(stdout, "unchanged") {
		t.Errorf("output should report the file unchanged:\n%s", stdout)
	}
}

// The live API serves a download as JSON with the file base64-encoded inside.
// Compared as it arrives, every version already uploaded would be a conflict.
func TestSpecsSyncReadsADownloadWrappedInJSON(t *testing.T) {
	store := &fakeSpecStore{t: t, wrapDownloads: true,
		stored: map[string]map[string]string{"api-1": {"1.0.0": specDoc("1.0.0", "first")}}}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{"openapi.yaml": specDoc("1.0.0", "first")})
	stdout, stderr, err := runCLI(t, srv.URL, "specs", "sync", root, "--api", "api-1", "--dry-run")
	if err != nil {
		t.Fatalf("sync: %v (stderr: %s)", err, stderr)
	}
	if !strings.Contains(stdout, "unchanged") {
		t.Errorf("output should report the file unchanged:\n%s", stdout)
	}

	// A real edit is still caught through the wrapper.
	root = writeRepo(t, map[string]string{"openapi.yaml": specDoc("1.0.0", "edited")})
	stdout, _, err = runCLI(t, srv.URL, "specs", "sync", root, "--api", "api-1", "--dry-run")
	if code := verdictCode(err); code != exitVerdict {
		t.Fatalf("err = %v, want exit code %d", err, exitVerdict)
	}
	if !strings.Contains(stdout, "version-conflict") {
		t.Errorf("output should report the conflict:\n%s", stdout)
	}
}

// The API refuses a version it already holds, so an edit under the same
// version cannot be published. It must fail loudly instead of passing quietly.
func TestSpecsSyncFailsOnAChangeWithoutAVersionBump(t *testing.T) {
	store := &fakeSpecStore{t: t, stored: map[string]map[string]string{"api-1": {"1.0.0": specDoc("1.0.0", "first")}}}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{"openapi.yaml": specDoc("1.0.0", "edited")})

	for _, mode := range []string{"--yes", "--dry-run"} {
		stdout, stderr, err := runCLI(t, srv.URL, "specs", "sync", root, "--api", "api-1", mode)
		if code := verdictCode(err); code != exitVerdict {
			t.Fatalf("%s: err = %v, want exit code %d", mode, err, exitVerdict)
		}
		if !strings.Contains(stdout, "version-conflict") {
			t.Errorf("%s: output should report the conflict:\n%s", mode, stdout)
		}
		if !strings.Contains(stderr, "Bump info.version") {
			t.Errorf("%s: stderr should name the fix, got: %q", mode, stderr)
		}
	}
	if len(store.uploads) != 0 {
		t.Errorf("uploads = %v, want none", store.uploads)
	}
}

func TestSpecsSyncDryRunNeverUploads(t *testing.T) {
	store := &fakeSpecStore{t: t, stored: map[string]map[string]string{"api-1": {}}}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{"openapi.json": `{"openapi": "3.1.0", "info": {"version": "1.0.0"}}`})
	stdout, stderr, err := runCLI(t, srv.URL, "specs", "sync", root, "--api", "api-1", "--dry-run")
	if err != nil {
		t.Fatalf("sync: %v (stderr: %s)", err, stderr)
	}
	if len(store.uploads) != 0 {
		t.Errorf("uploads = %v, want none in a dry run", store.uploads)
	}
	if !strings.Contains(stdout, "would-upload") {
		t.Errorf("output should say what would happen:\n%s", stdout)
	}
}

// Without a terminal the write must not happen unasked, and the refusal comes
// before any work so it does not wait for the first changed specification.
func TestSpecsSyncRefusesToWriteUnconfirmed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("no request should be made without confirmation, got %s %s", r.Method, r.URL.Path)
	}))
	defer srv.Close()

	root := writeRepo(t, map[string]string{"openapi.yaml": specDoc("1.0.0", "first")})
	_, _, err := runCLI(t, srv.URL, "specs", "sync", root, "--api", "api-1")
	if err == nil {
		t.Fatal("expected an error when the upload cannot be confirmed")
	}
	if !strings.Contains(err.Error(), "--yes") || !strings.Contains(err.Error(), "--dry-run") {
		t.Errorf("error should name both ways forward, got: %v", err)
	}
}

func TestSpecsSyncWithAPIRejectsSeveralSpecifications(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("no request should be made, got %s %s", r.Method, r.URL.Path)
	}))
	defer srv.Close()

	root := writeRepo(t, map[string]string{
		"billing/openapi.yaml": specDoc("1.0.0", "billing"),
		"users/openapi.yaml":   specDoc("1.0.0", "users"),
	})
	_, _, err := runCLI(t, srv.URL, "specs", "sync", root, "--api", "api-1", "--yes")
	if err == nil {
		t.Fatal("expected an error: one API cannot take two specifications")
	}
	for _, want := range []string{"billing/openapi.yaml", "users/openapi.yaml", ".treblle.yml"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}

	// Pointing at one of them is the other way out.
	store := &fakeSpecStore{t: t, stored: map[string]map[string]string{"api-1": {}}}
	storeSrv := store.server()
	defer storeSrv.Close()
	if _, stderr, err := runCLI(t, storeSrv.URL, "specs", "sync", filepath.Join(root, "users", "openapi.yaml"), "--api", "api-1", "--yes"); err != nil {
		t.Fatalf("sync of a single file: %v (stderr: %s)", err, stderr)
	}
	if len(store.uploads) != 1 {
		t.Errorf("uploads = %v, want the named file", store.uploads)
	}
}

func TestSpecsSyncWithoutAnAPIOrConfigNamesBothOptions(t *testing.T) {
	root := writeRepo(t, map[string]string{"openapi.yaml": specDoc("1.0.0", "first")})
	_, _, err := runCLI(t, "http://127.0.0.1:1", "specs", "sync", root, "--yes")
	if err == nil {
		t.Fatal("expected an error with nothing naming an API")
	}
	for _, want := range []string{"--api", ".treblle.yml"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}
}

func TestSpecsSyncMapsSpecificationsThroughTheConfigFile(t *testing.T) {
	store := &fakeSpecStore{t: t, stored: map[string]map[string]string{
		"api-billing": {"2.0.0": specDoc("2.0.0", "billing")},
		"api-users":   {},
	}}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{
		".treblle.yml": "specs:\n" +
			"  - path: billing/openapi.yaml\n    api: api-billing\n" +
			"  - path: users/openapi.json\n    api: api-users\n" +
			// In a directory the walk skips, but listed, so still synced.
			"  - path: vendor/partner/openapi.yaml\n    api: api-users\n",
		"billing/openapi.yaml":        specDoc("2.0.0", "billing"),
		"users/openapi.json":          `{"openapi": "3.1.0", "info": {"version": "1.0.0"}}`,
		"vendor/partner/openapi.yaml": specDoc("3.0.0", "partner"),
		"internal/admin.yaml":         specDoc("1.0.0", "admin"),
	})

	stdout, stderr, err := runCLI(t, srv.URL, "specs", "sync", root, "--yes", "--output", "json")
	if err != nil {
		t.Fatalf("sync: %v (stderr: %s)", err, stderr)
	}

	var out struct {
		Data []struct {
			Path, API, Version, Result string
			SpecificationID            string `json:"specification_id"`
		}
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("--output json did not produce JSON: %v\n%s", err, stdout)
	}
	got := map[string]string{}
	for _, d := range out.Data {
		got[d.Path] = d.API + " " + d.Result
	}
	want := map[string]string{
		"billing/openapi.yaml":        "api-billing unchanged",
		"users/openapi.json":          "api-users uploaded",
		"vendor/partner/openapi.yaml": "api-users uploaded",
		"internal/admin.yaml":         " unmapped",
	}
	for path, result := range want {
		if got[path] != result {
			t.Errorf("%s: got %q, want %q", path, got[path], result)
		}
	}
	if len(out.Data) != len(want) {
		t.Errorf("got %d records, want %d: %+v", len(out.Data), len(want), out.Data)
	}
	if len(store.uploads) != 2 {
		t.Errorf("uploads = %v, want two", store.uploads)
	}
	// Found but not mapped: said out loud, not failed.
	if !strings.Contains(stderr, "internal/admin.yaml") || !strings.Contains(stderr, "no API mapped") {
		t.Errorf("expected a warning about the unmapped specification, got: %q", stderr)
	}

	// --strict turns that warning into a verdict.
	_, _, err = runCLI(t, srv.URL, "specs", "sync", root, "--dry-run", "--strict")
	if code := verdictCode(err); code != exitVerdict {
		t.Errorf("--strict: err = %v, want exit code %d", err, exitVerdict)
	}
}

func TestSpecsSyncRejectsAConfigEntryThatIsNotASpecification(t *testing.T) {
	root := writeRepo(t, map[string]string{
		".treblle.yml": "specs:\n  - path: missing.yaml\n    api: api-1\n",
	})
	_, _, err := runCLI(t, "http://127.0.0.1:1", "specs", "sync", root, "--yes")
	if err == nil || !strings.Contains(err.Error(), "missing.yaml") {
		t.Fatalf("expected an error naming the missing file, got: %v", err)
	}
}

// A refused upload is a fault, not a verdict, and does not stop the others.
func TestSpecsSyncReportsARejectedUploadAndCarriesOn(t *testing.T) {
	store := &fakeSpecStore{t: t, stored: map[string]map[string]string{"api-1": {}, "api-2": {}}, rejectUploads: true}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{
		".treblle.yml": "specs:\n  - path: a.yaml\n    api: api-1\n  - path: b.yaml\n    api: api-2\n",
		"a.yaml":       specDoc("1.0.0", "a"),
		"b.yaml":       specDoc("1.0.0", "b"),
	})
	stdout, stderr, err := runCLI(t, srv.URL, "specs", "sync", root, "--yes")
	if err == nil {
		t.Fatal("expected an error when uploads are rejected")
	}
	if code := exitCode(err); code != exitFailure {
		t.Errorf("exit code = %d, want %d", code, exitFailure)
	}
	if strings.Count(stdout, "failed") != 2 {
		t.Errorf("both files should be reported as failed:\n%s", stdout)
	}
	if !strings.Contains(stderr, "a.yaml was not uploaded") || !strings.Contains(stderr, "b.yaml was not uploaded") {
		t.Errorf("stderr should explain each failure, got: %q", stderr)
	}
}

// An unknown API id is caught while listing, before anything is written.
func TestSpecsSyncStopsBeforeWritingWhenAnAPICannotBeRead(t *testing.T) {
	store := &fakeSpecStore{t: t, stored: map[string]map[string]string{"api-1": {}}}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{
		".treblle.yml": "specs:\n  - path: a.yaml\n    api: api-1\n  - path: b.yaml\n    api: api-typo\n",
		"a.yaml":       specDoc("1.0.0", "a"),
		"b.yaml":       specDoc("1.0.0", "b"),
	})
	_, _, err := runCLI(t, srv.URL, "specs", "sync", root, "--yes")
	if err == nil || !strings.Contains(err.Error(), "api-typo") {
		t.Fatalf("expected an error naming the API, got: %v", err)
	}
	if len(store.uploads) != 0 {
		t.Errorf("uploads = %v, want none once a read has failed", store.uploads)
	}
}

func TestSpecsSyncReportsAMissingVersion(t *testing.T) {
	store := &fakeSpecStore{t: t, stored: map[string]map[string]string{"api-1": {}}}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{"openapi.yaml": "openapi: 3.0.0\ninfo:\n  title: Untitled\n"})
	_, stderr, err := runCLI(t, srv.URL, "specs", "sync", root, "--api", "api-1", "--dry-run")
	if err == nil {
		t.Fatal("expected an error for a specification with no version")
	}
	if !strings.Contains(stderr, "info.version is missing") {
		t.Errorf("stderr should say what is wrong, got: %q", stderr)
	}
}
