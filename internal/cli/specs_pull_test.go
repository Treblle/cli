package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// pulledSpec is one specification a fake API holds.
type pulledSpec struct {
	id, version, source, doc string
}

// fakePullStore stands in for the list and download routes. Unlike
// fakeSpecStore it keeps an order, since pull is about which one is newest.
type fakePullStore struct {
	t *testing.T

	mu sync.Mutex
	// specs maps api id to what it holds, newest first.
	specs     map[string][]pulledSpec
	lists     int
	downloads int
	// down makes every request answer 500.
	down bool
}

func (f *fakePullStore) publish(api string, s pulledSpec) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.specs[api] = append([]pulledSpec{s}, f.specs[api]...)
}

func (f *fakePullStore) counts() (lists, downloads int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists, f.downloads
}

func (f *fakePullStore) server() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		if f.down {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"message": "Server Error"}`)
			return
		}

		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if r.Method != http.MethodGet || len(parts) < 6 || parts[5] != "specifications" {
			f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		held, rest := f.specs[parts[3]], parts[6:]

		switch {
		case len(rest) == 0:
			f.lists++
			data := make([]string, len(held))
			for i, s := range held {
				data[i] = fmt.Sprintf(
					`{"id": %q, "type": "OpenApiSpecification", "attributes": {"file_name": "openapi.yaml", "version": %q, "source": %q}}`,
					s.id, s.version, s.source)
			}
			fmt.Fprintf(w, `{"data": [%s], "meta": {"pagination": {"total": %d, "count": %d, "per_page": 100, "current_page": 1, "total_pages": 1}}}`,
				strings.Join(data, ","), len(data), len(data))

		case len(rest) == 2 && rest[1] == "download":
			f.downloads++
			for _, s := range held {
				if s.id == rest[0] {
					fmt.Fprint(w, s.doc)
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)

		default:
			f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func upload(id, version, description string) pulledSpec {
	return pulledSpec{id: id, version: version, source: "UserUpload", doc: specDoc(version, description)}
}

func readFile(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const pullConfig = "specs:\n  - path: src/api/openapi.yaml\n    api: api-1\n"

func TestSpecsPullWritesTheNewestUpload(t *testing.T) {
	store := &fakePullStore{t: t, specs: map[string][]pulledSpec{"api-1": {
		// Newer than anything uploaded, but not what the API's owners published.
		{id: "gen", version: "9.9.9", source: "TreblleGenerated", doc: specDoc("9.9.9", "generated")},
		upload("s2", "1.1.0", "second"),
		upload("s1", "1.0.0", "first"),
	}}}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{".treblle.yml": pullConfig})
	stdout, stderr, err := runCLI(t, srv.URL, "specs", "pull", root)
	if err != nil {
		t.Fatalf("pull: %v (stderr: %s)", err, stderr)
	}

	file := filepath.Join(root, "src", "api", "openapi.yaml")
	if got := readFile(t, file); got != specDoc("1.1.0", "second") {
		t.Errorf("file holds:\n%s\nwant version 1.1.0 exactly as uploaded", got)
	}
	for _, want := range []string{"src/api/openapi.yaml", "1.1.0", "created"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output missing %q:\n%s", want, stdout)
		}
	}

	// A copy pulled earlier is on Treblle as an older version, so it is
	// replaced without ceremony.
	store.publish("api-1", upload("s3", "1.2.0", "third"))
	stdout, stderr, err = runCLI(t, srv.URL, "specs", "pull", root)
	if err != nil {
		t.Fatalf("second pull: %v (stderr: %s)", err, stderr)
	}
	if got := readFile(t, file); got != specDoc("1.2.0", "third") {
		t.Errorf("file holds:\n%s\nwant version 1.2.0", got)
	}
	if !strings.Contains(stdout, "updated") {
		t.Errorf("output should report the file updated:\n%s", stdout)
	}
}

// Rewriting an up-to-date file would retrigger whatever watches it, and would
// throw away how its owner formatted it.
func TestSpecsPullLeavesAnUpToDateFileUntouched(t *testing.T) {
	store := &fakePullStore{t: t, specs: map[string][]pulledSpec{"api-1": {upload("s1", "1.0.0", "first")}}}
	srv := store.server()
	defer srv.Close()

	reformatted := "# mine\ninfo: {description: first, version: 1.0.0, title: Billing}\npaths: {}\nopenapi: \"3.0.3\"\n"
	root := writeRepo(t, map[string]string{"openapi.yaml": reformatted})
	file := filepath.Join(root, "openapi.yaml")

	stdout, stderr, err := runCLI(t, srv.URL, "specs", "pull", file, "--api", "api-1")
	if err != nil {
		t.Fatalf("pull: %v (stderr: %s)", err, stderr)
	}
	if !strings.Contains(stdout, "unchanged") {
		t.Errorf("output should report the file unchanged:\n%s", stdout)
	}
	if got := readFile(t, file); got != reformatted {
		t.Errorf("file was rewritten:\n%s", got)
	}
}

// The case that matters most: pull run in the repository that owns the
// specification, over an edit that has not been uploaded yet.
func TestSpecsPullRefusesToDiscardWhatTreblleDoesNotHold(t *testing.T) {
	store := &fakePullStore{t: t, specs: map[string][]pulledSpec{"api-1": {
		upload("s2", "1.1.0", "second"),
		upload("s1", "1.0.0", "first"),
	}}}
	srv := store.server()
	defer srv.Close()

	for name, local := range map[string]string{
		"a version not uploaded yet":    specDoc("2.0.0", "unreleased"),
		"an edit to an older version":   specDoc("1.0.0", "edited"),
		"an edit to the newest version": specDoc("1.1.0", "edited"),
		"something else entirely":       "services: {}\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := writeRepo(t, map[string]string{"openapi.yaml": local})
			file := filepath.Join(root, "openapi.yaml")

			stdout, stderr, err := runCLI(t, srv.URL, "specs", "pull", file, "--api", "api-1")
			if verdictCode(err) != exitVerdict {
				t.Fatalf("err = %v, want exit code %d", err, exitVerdict)
			}
			if got := readFile(t, file); got != local {
				t.Errorf("file was replaced:\n%s", got)
			}
			if !strings.Contains(stdout, "local-changes") || !strings.Contains(stderr, "--force") {
				t.Errorf("expected local-changes and a pointer to --force\nstdout: %s\nstderr: %s", stdout, stderr)
			}

			if _, stderr, err := runCLI(t, srv.URL, "specs", "pull", file, "--api", "api-1", "--force"); err != nil {
				t.Fatalf("pull --force: %v (stderr: %s)", err, stderr)
			}
			if got := readFile(t, file); got != specDoc("1.1.0", "second") {
				t.Errorf("--force left:\n%s", got)
			}
		})
	}
}

func TestSpecsPullCheckWritesNothing(t *testing.T) {
	store := &fakePullStore{t: t, specs: map[string][]pulledSpec{"api-1": {
		upload("s2", "1.1.0", "second"),
		upload("s1", "1.0.0", "first"),
	}}}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{
		".treblle.yml": "specs:\n  - path: behind.yaml\n    api: api-1\n  - path: missing.yaml\n    api: api-1\n",
		"behind.yaml":  specDoc("1.0.0", "first"),
	})
	stdout, stderr, err := runCLI(t, srv.URL, "specs", "pull", root, "--check")
	if verdictCode(err) != exitVerdict {
		t.Fatalf("err = %v, want exit code %d", err, exitVerdict)
	}
	if strings.Count(stdout, "stale") != 2 {
		t.Errorf("both files should be stale:\n%s", stdout)
	}
	if !strings.Contains(stderr, "behind.yaml is behind version 1.1.0") || !strings.Contains(stderr, "missing.yaml is missing") {
		t.Errorf("stderr should say what is wrong with each:\n%s", stderr)
	}
	if got := readFile(t, filepath.Join(root, "behind.yaml")); got != specDoc("1.0.0", "first") {
		t.Errorf("--check wrote to a file:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(root, "missing.yaml")); !os.IsNotExist(err) {
		t.Errorf("--check created a file (stat: %v)", err)
	}

	if _, stderr, err := runCLI(t, srv.URL, "specs", "pull", root); err != nil {
		t.Fatalf("pull: %v (stderr: %s)", err, stderr)
	}
	if _, stderr, err := runCLI(t, srv.URL, "specs", "pull", root, "--check"); err != nil {
		t.Errorf("--check after a pull: %v (stderr: %s)", err, stderr)
	}
}

func TestSpecsPullHonoursAPinnedVersion(t *testing.T) {
	store := &fakePullStore{t: t, specs: map[string][]pulledSpec{"api-1": {
		upload("s2", "2.0.0", "second"),
		upload("s1", "1.0.0", "first"),
	}}}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{
		".treblle.yml": "specs:\n  - path: openapi.yaml\n    api: api-1\n    version: v1.0.0\n",
	})
	if _, stderr, err := runCLI(t, srv.URL, "specs", "pull", root); err != nil {
		t.Fatalf("pull: %v (stderr: %s)", err, stderr)
	}
	if got := readFile(t, filepath.Join(root, "openapi.yaml")); got != specDoc("1.0.0", "first") {
		t.Errorf("file holds:\n%s\nwant the pinned 1.0.0", got)
	}

	file := filepath.Join(root, "other.yaml")
	_, stderr, err := runCLI(t, srv.URL, "specs", "pull", file, "--api", "api-1", "--spec-version", "3.0.0")
	if err == nil || !strings.Contains(stderr, "no uploaded specification with version 3.0.0") {
		t.Errorf("err = %v, want the missing version named in:\n%s", err, stderr)
	}
}

// The API's owners may keep YAML while a consumer's tooling wants JSON.
func TestSpecsPullWritesTheFormatTheFileNameAsksFor(t *testing.T) {
	yamlDoc := "openapi: 3.0.3\ninfo:\n  title: Billing <v2> & more\n  version: 1.0.0\npaths:\n  /invoices:\n    get:\n      responses:\n        200:\n          description: \"yes\"\n"
	store := &fakePullStore{t: t, specs: map[string][]pulledSpec{
		"api-yaml": {{id: "s1", version: "1.0.0", source: "UserUpload", doc: yamlDoc}},
		"api-json": {{id: "s1", version: "1.0.0", source: "UserUpload", doc: `{"openapi":"3.1.0","info":{"title":"Billing","version":"1.0.0","description":"yes"},"paths":{}}`}},
	}}
	srv := store.server()
	defer srv.Close()

	root := t.TempDir()
	asJSON := filepath.Join(root, "openapi.json")
	if _, stderr, err := runCLI(t, srv.URL, "specs", "pull", asJSON, "--api", "api-yaml"); err != nil {
		t.Fatalf("pull: %v (stderr: %s)", err, stderr)
	}
	var doc struct {
		Info  struct{ Title string }
		Paths map[string]map[string]struct {
			Responses map[string]struct{ Description string }
		}
	}
	written := readFile(t, asJSON)
	if err := json.Unmarshal([]byte(written), &doc); err != nil {
		t.Fatalf("openapi.json is not JSON: %v\n%s", err, written)
	}
	if doc.Info.Title != "Billing <v2> & more" || doc.Paths["/invoices"]["get"].Responses["200"].Description != "yes" {
		t.Errorf("conversion lost something:\n%s", written)
	}
	if !strings.Contains(written, "<v2> &") {
		t.Errorf("HTML characters were escaped:\n%s", written)
	}

	asYAML := filepath.Join(root, "openapi.yml")
	if _, stderr, err := runCLI(t, srv.URL, "specs", "pull", asYAML, "--api", "api-json"); err != nil {
		t.Fatalf("pull: %v (stderr: %s)", err, stderr)
	}
	written = readFile(t, asYAML)
	if strings.HasPrefix(strings.TrimSpace(written), "{") || !strings.Contains(written, `description: "yes"`) {
		t.Errorf("want YAML, with the string yes still a string:\n%s", written)
	}

	// Converted files are recognised as up to date, not rewritten each time.
	for _, args := range [][]string{{asJSON, "--api", "api-yaml"}, {asYAML, "--api", "api-json"}} {
		stdout, stderr, err := runCLI(t, srv.URL, append([]string{"specs", "pull"}, args...)...)
		if err != nil || !strings.Contains(stdout, "unchanged") {
			t.Errorf("second pull of %s: err %v\nstdout: %s\nstderr: %s", args[0], err, stdout, stderr)
		}
	}
}

func TestSpecsPullDoesNotSaveWhatIsNotASpecification(t *testing.T) {
	store := &fakePullStore{t: t, specs: map[string][]pulledSpec{"api-1": {
		{id: "s1", version: "1.0.0", source: "UserUpload", doc: "<html>Bad Gateway</html>"},
	}}}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{"openapi.yaml": specDoc("0.9.0", "working")})
	file := filepath.Join(root, "openapi.yaml")
	_, stderr, err := runCLI(t, srv.URL, "specs", "pull", file, "--api", "api-1", "--force")
	if err == nil || verdictCode(err) != 0 {
		t.Fatalf("err = %v, want a plain failure", err)
	}
	if !strings.Contains(stderr, "not an OpenAPI 3.x document") {
		t.Errorf("stderr should say why:\n%s", stderr)
	}
	if got := readFile(t, file); got != specDoc("0.9.0", "working") {
		t.Errorf("file was replaced:\n%s", got)
	}
}

func TestSpecsPullRejectsArgumentsThatDoNotFit(t *testing.T) {
	root := writeRepo(t, map[string]string{"openapi.yaml": specDoc("1.0.0", "first")})
	file := filepath.Join(root, "openapi.yaml")

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{root}, "nothing to pull"},
		{[]string{file}, "pass --api"},
		{[]string{root, "--api", "api-1"}, "is a directory"},
		{[]string{"--api", "api-1"}, "needs the file to write"},
		{[]string{root, "--spec-version", "1.0.0"}, "goes with --api"},
		{[]string{file, "--api", "api-1", "--watch", "--check"}, "cannot be combined"},
		{[]string{file, "--api", "api-1", "--watch", "--interval", "1s"}, "too short"},
	} {
		_, _, err := runCLI(t, "http://127.0.0.1:1", append([]string{"specs", "pull"}, tc.args...)...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("pull %v: err = %v, want it to mention %q", tc.args, err, tc.want)
		}
	}
}

// lockedBuffer lets a test read output while the command is still writing it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSpecsPullWatchFollowsNewVersions(t *testing.T) {
	old := minPullInterval
	minPullInterval = time.Millisecond
	defer func() { minPullInterval = old }()

	store := &fakePullStore{t: t, specs: map[string][]pulledSpec{"api-1": {upload("s1", "1.0.0", "first")}}}
	srv := store.server()
	defer srv.Close()

	root := writeRepo(t, map[string]string{".treblle.yml": pullConfig})
	file := filepath.Join(root, "src", "api", "openapi.yaml")

	t.Setenv("TREBLLE_CONFIG_DIR", t.TempDir())
	t.Setenv("TREBLLE_BASE_URL", srv.URL)
	t.Setenv("TREBLLE_TOKEN", "test-token")
	t.Setenv("TREBLLE_WORKSPACE", "ws-1")
	os.Unsetenv("TREBLLE_PROFILE")

	var out, errOut lockedBuffer
	cmd := NewRootCommand("test")
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"specs", "pull", root, "--watch", "--interval", "20ms"})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(ctx) }()
	stopped := false
	stop := func() error {
		stopped = true
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(10 * time.Second):
			t.Fatal("watch did not stop when its context was cancelled")
			return nil
		}
	}
	defer func() {
		if !stopped {
			stop()
		}
	}()

	waitFor(t, "the first pull", func() bool { return strings.Contains(out.String(), "created") })
	if got := readFile(t, file); got != specDoc("1.0.0", "first") {
		t.Fatalf("file holds:\n%s", got)
	}

	// Quiet rounds: one list request each, and no download once the file is
	// known to be in step.
	lists, downloads := store.counts()
	waitFor(t, "a few quiet rounds", func() bool { l, _ := store.counts(); return l >= lists+3 })
	if _, d := store.counts(); d != downloads {
		t.Errorf("quiet rounds downloaded %d more documents, want none", d-downloads)
	}
	if n := strings.Count(out.String(), "\n"); n != 1 {
		t.Errorf("quiet rounds wrote lines:\n%s", out.String())
	}

	store.publish("api-1", upload("s2", "1.1.0", "second"))
	waitFor(t, "the new version", func() bool { return strings.Contains(out.String(), "1.0.0 -> 1.1.0") })
	if got := readFile(t, file); got != specDoc("1.1.0", "second") {
		t.Errorf("file holds:\n%s\nwant 1.1.0", got)
	}

	// An outage is reported once, the file is left alone, and the watch
	// carries on when the API is back.
	store.mu.Lock()
	store.down = true
	store.mu.Unlock()
	waitFor(t, "the outage to be reported", func() bool { return strings.Contains(out.String(), "failed") })
	time.Sleep(100 * time.Millisecond)
	if n := strings.Count(out.String(), "failed"); n != 1 {
		t.Errorf("the outage was reported %d times, want once:\n%s", n, out.String())
	}
	if got := readFile(t, file); got != specDoc("1.1.0", "second") {
		t.Errorf("file changed during the outage:\n%s", got)
	}

	store.mu.Lock()
	store.down = false
	store.mu.Unlock()
	store.publish("api-1", upload("s3", "1.2.0", "third"))
	waitFor(t, "recovery", func() bool { return strings.Contains(out.String(), "1.1.0 -> 1.2.0") })

	// A file edited by hand while the watch runs is noticed and protected.
	if err := os.WriteFile(file, []byte(specDoc("1.2.0", "edited here")), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the local edit to be noticed", func() bool { return strings.Contains(out.String(), "local-changes") })
	if got := readFile(t, file); got != specDoc("1.2.0", "edited here") {
		t.Errorf("the local edit was overwritten:\n%s", got)
	}

	if err := stop(); err != nil {
		t.Errorf("stopping the watch returned %v, want nil", err)
	}
}
