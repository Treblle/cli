package specsync

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTree creates files under a fresh directory, keyed by slash path.
func writeTree(t *testing.T, files map[string]string) string {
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

func paths(docs []*Document) []string {
	out := make([]string, len(docs))
	for i, d := range docs {
		out[i] = d.Path
	}
	return out
}

// Detection is by content: the file name says nothing, and most YAML and JSON
// in a repository is not a specification at all.
func TestDiscoverKeepsOnlyOpenAPI3Documents(t *testing.T) {
	root := writeTree(t, map[string]string{
		"openapi.yaml":             "openapi: 3.1.0\ninfo:\n  version: 1.2.0\n",
		"services/billing/api.yml": "openapi: \"3.0.3\"\ninfo: {version: v2}\n",
		"docs/public.json":         `{"openapi": "3.0.0", "info": {"version": "0.9.0"}}`,
		"legacy/swagger.yaml":      "swagger: \"2.0\"\ninfo:\n  version: 1.0.0\n",
		"legacy/swagger.json":      `{"swagger": "2.0", "info": {"version": "1.0.0"}}`,
		"future.yaml":              "openapi: 4.0.0\ninfo:\n  version: 1.0.0\n",
		".github/workflows/ci.yml": "name: CI\non: push\n",
		"package.json":             `{"name": "openapi-tools"}`,
		"broken.yaml":              "openapi: 3.0.0\n  bad: [indent\n",
		"chart/template.yaml":      "openapi: {{ .Values.version }}\n",
		"notes.txt":                "openapi: 3.0.0\n",
		"node_modules/pkg/api.yml": "openapi: 3.0.0\n",
		"vendor/lib/openapi.json":  `{"openapi": "3.0.0"}`,
		".git/openapi.yaml":        "openapi: 3.0.0\n",
	})

	docs, err := Discover(root, Options{})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"docs/public.json", "openapi.yaml", "services/billing/api.yml"}
	if got := paths(docs); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("discovered %v, want %v", got, want)
	}
	if docs[0].Version != "0.9.0" || docs[0].OpenAPI != "3.0.0" || docs[0].Name != "public.json" {
		t.Errorf("JSON document read as %+v", docs[0])
	}
	if docs[2].Version != "v2" {
		t.Errorf("version = %q, want it as written", docs[2].Version)
	}
}

// An unquoted YAML version is a number to the parser; reading it as one would
// file 1.0 under "1".
func TestVersionIsReadAsWritten(t *testing.T) {
	root := writeTree(t, map[string]string{
		"a.yaml": "openapi: 3.0.0\ninfo:\n  version: 1.0\n",
		"b.json": `{"openapi": "3.0.0", "info": {"version": 2}}`,
		"c.yaml": "openapi: 3.0.0\ninfo:\n  title: No version\n",
	})
	docs, err := Discover(root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"1.0", "2", ""} {
		if docs[i].Version != want {
			t.Errorf("%s: version = %q, want %q", docs[i].Path, docs[i].Version, want)
		}
	}
}

func TestDiscoverHonoursExcludesAndTheSizeLimit(t *testing.T) {
	spec := "openapi: 3.0.0\ninfo:\n  version: 1.0.0\n"
	root := writeTree(t, map[string]string{
		"openapi.yaml":            spec,
		"testdata/fixture.yaml":   spec,
		"examples/demo/spec.yaml": spec,
		"api/draft.yaml":          spec,
		"huge.yaml":               spec + strings.Repeat("# padding\n", 200),
	})

	docs, err := Discover(root, Options{
		Excludes: []string{"testdata", "examples/*", "draft.*"},
		MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(docs); len(got) != 1 || got[0] != "openapi.yaml" {
		t.Errorf("discovered %v, want only openapi.yaml", got)
	}

	if _, err := Discover(root, Options{Excludes: []string{"[bad"}}); err == nil {
		t.Error("expected a malformed --exclude pattern to be rejected")
	}
}

// Naming a file is asking about that file, so the reason it does not qualify
// is reported rather than swallowed.
func TestDiscoverOnAFileExplainsARejection(t *testing.T) {
	root := writeTree(t, map[string]string{
		"swagger.yaml": "swagger: \"2.0\"\n",
		"old.json":     `{"openapi": "2.5.0"}`,
		"good.yaml":    "openapi: 3.0.0\ninfo:\n  version: 1.0.0\n",
	})

	for _, name := range []string{"swagger.yaml", "old.json"} {
		_, err := Discover(filepath.Join(root, name), Options{})
		if !errors.Is(err, ErrNotOpenAPI3) {
			t.Errorf("%s: err = %v, want ErrNotOpenAPI3", name, err)
		}
	}
	if _, err := Discover(filepath.Join(root, "missing.yaml"), Options{}); err == nil {
		t.Error("expected an error for a file that does not exist")
	}

	docs, err := Discover(filepath.Join(root, "good.yaml"), Options{})
	if err != nil || len(docs) != 1 {
		t.Fatalf("good.yaml: docs = %v, err = %v", docs, err)
	}
}

func TestLoadConfig(t *testing.T) {
	root := writeTree(t, map[string]string{
		"ok.yml":        "specs:\n  - path: ./openapi.yaml\n    api: api-1\n  - path: services/billing/api.json\n    api: api-2\n",
		"empty.yml":     "",
		"typo.yml":      "specs:\n  - path: openapi.yaml\n    api_id: api-1\n",
		"no-api.yml":    "specs:\n  - path: openapi.yaml\n",
		"no-path.yml":   "specs:\n  - api: api-1\n",
		"duplicate.yml": "specs:\n  - path: openapi.yaml\n    api: api-1\n  - path: ./openapi.yaml\n    api: api-2\n",
		"escape.yml":    "specs:\n  - path: ../other/openapi.yaml\n    api: api-1\n",
		"absolute.yml":  "specs:\n  - path: /etc/openapi.yaml\n    api: api-1\n",
	})

	cfg, err := LoadConfig(filepath.Join(root, "ok.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Specs) != 2 || cfg.Specs[0].Path != "openapi.yaml" || cfg.Specs[1].API != "api-2" {
		t.Errorf("config = %+v", cfg.Specs)
	}
	if got, want := cfg.Resolve(cfg.Specs[1]), filepath.Join(root, "services", "billing", "api.json"); got != want {
		t.Errorf("Resolve = %q, want %q", got, want)
	}

	for _, name := range []string{"empty.yml", "typo.yml", "no-api.yml", "no-path.yml", "duplicate.yml", "escape.yml", "absolute.yml", "missing.yml"} {
		if _, err := LoadConfig(filepath.Join(root, name)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestFindConfig(t *testing.T) {
	root := writeTree(t, map[string]string{"a/.treblle.yaml": "specs: []\n", "b/other.yml": ""})
	if got := FindConfig(filepath.Join(root, "a")); filepath.Base(got) != ".treblle.yaml" {
		t.Errorf("FindConfig = %q, want the .yaml spelling to be found", got)
	}
	if got := FindConfig(filepath.Join(root, "b")); got != "" {
		t.Errorf("FindConfig = %q, want none", got)
	}
}

const specYAML = `# The public API.
openapi: 3.0.3
info:
  title: Billing
  version: 1.4.0
paths:
  /invoices:
    get:
      responses:
        200:
          description: OK
          content:
            application/json:
              schema:
                type: array
                maxItems: 100
`

// The same document: reordered, reindented, comment dropped, as JSON, and
// with the response code quoted.
const specYAMLReordered = `info:
    version: 1.4.0
    title: "Billing"
openapi: "3.0.3"
paths:
    /invoices:
        get:
            responses:
                "200":
                    content:
                        application/json:
                            schema: {maxItems: 100, type: array}
                    description: OK
`

const specJSON = `{
	"openapi": "3.0.3",
	"paths": {"/invoices": {"get": {"responses": {"200": {
		"description": "OK",
		"content": {"application/json": {"schema": {"type": "array", "maxItems": 100.0}}}
	}}}}},
	"info": {"title": "Billing", "version": "1.4.0"}
}`

func TestEqualIgnoresEverythingButMeaning(t *testing.T) {
	for name, other := range map[string]string{
		"identical bytes":      specYAML,
		"reordered YAML":       specYAMLReordered,
		"JSON":                 specJSON,
		"trailing whitespace":  specYAML + "\n\n",
		"windows line endings": strings.ReplaceAll(specYAML, "\n", "\r\n"),
	} {
		same, err := Equal([]byte(specYAML), []byte(other))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if !same {
			t.Errorf("%s: reported as a change", name)
		}
	}
}

func TestEqualSeesARealChange(t *testing.T) {
	for name, other := range map[string]string{
		"description edited": strings.Replace(specYAML, "description: OK", "description: Fine", 1),
		"limit changed":      strings.Replace(specYAML, "maxItems: 100", "maxItems: 50", 1),
		"path added":         specYAML + "  /refunds:\n    get:\n      responses: {}\n",
		"type of a value":    strings.Replace(specYAML, "maxItems: 100", "maxItems: \"100\"", 1),
	} {
		same, err := Equal([]byte(specYAML), []byte(other))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if same {
			t.Errorf("%s: not reported as a change", name)
		}
	}
}

func TestEqualRejectsWhatItCannotParse(t *testing.T) {
	if _, err := Equal([]byte(specYAML), []byte("openapi: [unclosed\n")); err == nil {
		t.Error("expected an error for an unparseable document")
	}
}

func TestNormalizeVersion(t *testing.T) {
	for in, want := range map[string]string{
		"1.2.0": "1.2.0", "v1.2.0": "1.2.0", "V2": "2", " v3 ": "3", "v": "v", "": "",
	} {
		if got := NormalizeVersion(in); got != want {
			t.Errorf("NormalizeVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadConfigReadsAPinnedVersion(t *testing.T) {
	root := writeTree(t, map[string]string{
		".treblle.yml": "specs:\n  - path: openapi.yaml\n    api: api-1\n    version: \" 1.2.0 \"\n  - path: other.yaml\n    api: api-2\n",
	})
	cfg, err := LoadConfig(filepath.Join(root, ".treblle.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Specs[0].Version != "1.2.0" || cfg.Specs[1].Version != "" {
		t.Errorf("versions = %q, %q; want 1.2.0 and none", cfg.Specs[0].Version, cfg.Specs[1].Version)
	}
}

func TestReformatKeepsMeaningAndLeavesTheRightFormatAlone(t *testing.T) {
	yamlDoc := []byte("# kept\nopenapi: 3.0.3\ninfo:\n  title: T\n  version: \"1.0\"\npaths:\n  /a:\n    get:\n      responses:\n        200: {description: \"no\"}\nx-big: 9007199254740993\nx-date: 2024-01-02\n")

	same, err := Reformat(yamlDoc, false)
	if err != nil || string(same) != string(yamlDoc) {
		t.Errorf("YAML asked for as YAML was rewritten (err %v):\n%s", err, same)
	}

	asJSON, err := Reformat(yamlDoc, true)
	if err != nil {
		t.Fatal(err)
	}
	if !IsJSON(asJSON) {
		t.Fatalf("not JSON:\n%s", asJSON)
	}
	for _, want := range []string{`"version": "1.0"`, `"description": "no"`, `"x-big": 9007199254740993`, `"x-date": "2024-01-02"`, `"200"`} {
		if !strings.Contains(string(asJSON), want) {
			t.Errorf("JSON is missing %s:\n%s", want, asJSON)
		}
	}

	back, err := Reformat(asJSON, false)
	if err != nil {
		t.Fatal(err)
	}
	if equal, err := Equal(back, yamlDoc); err != nil || !equal {
		t.Errorf("YAML -> JSON -> YAML changed the document (err %v):\n%s", err, back)
	}
	if _, version, err := Inspect(back); err != nil || version != "1.0" {
		t.Errorf("Inspect after the round trip: version %q, err %v", version, err)
	}
}

func TestInspectRejectsWhatIsNotOpenAPI3(t *testing.T) {
	for _, content := range []string{"<html>Bad Gateway</html>", "swagger: \"2.0\"\n", `{"message": "Unauthenticated."}`, ""} {
		if _, _, err := Inspect([]byte(content)); !errors.Is(err, ErrNotOpenAPI3) {
			t.Errorf("Inspect(%q) = %v, want ErrNotOpenAPI3", content, err)
		}
	}
}
