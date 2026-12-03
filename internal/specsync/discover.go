// Package specsync finds the OpenAPI specifications in a directory tree and
// decides whether one differs from a stored copy.
//
// It holds the parts of `treblle specs sync` that need neither the network nor
// a terminal, so they can be tested against files alone.
package specsync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// ErrNotOpenAPI3 marks a file that is not an OpenAPI 3.x document: the wrong
// extension, something that does not parse, a Swagger 2.0 document, or YAML
// and JSON that is about something else entirely.
var ErrNotOpenAPI3 = errors.New("not an OpenAPI 3.x document")

// ErrTooLarge marks a file over the size the API accepts.
var ErrTooLarge = errors.New("over the size limit")

// openAPI3 matches the "openapi" field of a 3.x document. Only the major
// version is pinned, so 3.0.x, 3.1.x and whatever 3.x follows are all taken.
var openAPI3 = regexp.MustCompile(`^3\.\d+\.\d+`)

var extensions = []string{".json", ".yaml", ".yml"}

// skippedDirs are never walked into. They hold other people's files: a
// dependency's own specification is not one this repository publishes.
var skippedDirs = []string{".git", "node_modules", "vendor"}

// Document is one OpenAPI 3.x specification found on disk.
type Document struct {
	// File is the path it was read from.
	File string
	// Path is the path shown to the user: slash-separated, and relative to the
	// root of the walk when there was one.
	Path string
	// Name is the base name, which the API reads the file type from.
	Name    string
	Content []byte
	// OpenAPI is the document's "openapi" field, for example 3.1.0.
	OpenAPI string
	// Version is info.version exactly as written, or empty if absent.
	Version string
}

// Options tunes a walk.
type Options struct {
	// Excludes are globs, in path.Match syntax, tested against both the
	// slash-separated path relative to the root and the bare file or directory
	// name. A matching directory is not walked into.
	Excludes []string
	// MaxBytes is the largest file considered. Zero means no limit.
	MaxBytes int64
}

// Discover returns every OpenAPI 3.x document under root, in path order.
//
// A file that merely is not a specification is skipped without comment, since
// most YAML and JSON in a repository is something else. When root names a file
// rather than a directory the caller asked for that file specifically, so the
// reason it does not qualify is returned instead.
func Discover(root string, opts Options) ([]*Document, error) {
	for _, pattern := range opts.Excludes {
		if _, err := path.Match(pattern, ""); err != nil {
			return nil, fmt.Errorf("invalid --exclude pattern %q: %w", pattern, err)
		}
	}

	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", root, err)
	}
	if !info.IsDir() {
		doc, err := Read(root, opts.MaxBytes)
		if err != nil {
			return nil, err
		}
		return []*Document{doc}, nil
	}

	var docs []*Document
	err = filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if file == root {
			return nil
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)

		if d.IsDir() {
			if slices.Contains(skippedDirs, d.Name()) || excluded(opts.Excludes, rel, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		// Regular files only: a symlink could point outside the tree.
		if !d.Type().IsRegular() || !hasSpecExtension(file) || excluded(opts.Excludes, rel, d.Name()) {
			return nil
		}

		doc, err := Read(file, opts.MaxBytes)
		if errors.Is(err, ErrNotOpenAPI3) || errors.Is(err, ErrTooLarge) {
			return nil
		}
		if err != nil {
			return err
		}
		doc.Path = rel
		docs = append(docs, doc)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return docs, nil
}

func excluded(patterns []string, rel, name string) bool {
	for _, pattern := range patterns {
		// The patterns were validated up front, so the error is always nil.
		if ok, _ := path.Match(pattern, rel); ok {
			return true
		}
		if ok, _ := path.Match(pattern, name); ok {
			return true
		}
	}
	return false
}

func hasSpecExtension(file string) bool {
	return slices.Contains(extensions, strings.ToLower(filepath.Ext(file)))
}

// Read loads one file and reports whether it is an OpenAPI 3.x document. The
// error wraps ErrNotOpenAPI3 or ErrTooLarge when it is the file, rather than
// the reading of it, that is at fault.
func Read(file string, maxBytes int64) (*Document, error) {
	info, err := os.Stat(file)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", file, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory, not a specification file", file)
	}
	if !hasSpecExtension(file) {
		return nil, fmt.Errorf("%s: %w (expected a .json, .yaml or .yml file)", file, ErrNotOpenAPI3)
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, fmt.Errorf("%s: %w of %d MB", file, ErrTooLarge, maxBytes/1024/1024)
	}

	content, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", file, err)
	}

	openapi, version, err := head(content, strings.EqualFold(filepath.Ext(file), ".json"))
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %v", file, ErrNotOpenAPI3, err)
	}
	if !openAPI3.MatchString(openapi) {
		if openapi == "" {
			return nil, fmt.Errorf("%s: %w (no top-level \"openapi\" field)", file, ErrNotOpenAPI3)
		}
		return nil, fmt.Errorf("%s: %w (its \"openapi\" field is %q)", file, ErrNotOpenAPI3, openapi)
	}

	return &Document{
		File:    file,
		Path:    filepath.ToSlash(filepath.Clean(file)),
		Name:    filepath.Base(file),
		Content: content,
		OpenAPI: openapi,
		Version: version,
	}, nil
}

// head extracts the two fields that identify a specification.
//
// Both come back as the text written in the file. A YAML author who leaves
// info.version unquoted has written a number as far as YAML is concerned, and
// decoding it as one would turn 1.0 into 1.
func head(content []byte, isJSON bool) (openapi, version string, err error) {
	// Most YAML and JSON in a repository never mentions the word, and this
	// spares parsing a lockfile to find that out.
	if !bytes.Contains(content, []byte("openapi")) {
		return "", "", nil
	}

	if isJSON {
		var doc struct {
			OpenAPI json.RawMessage `json:"openapi"`
			Info    struct {
				Version json.RawMessage `json:"version"`
			} `json:"info"`
		}
		if err := json.Unmarshal(content, &doc); err != nil {
			return "", "", err
		}
		return jsonScalar(doc.OpenAPI), jsonScalar(doc.Info.Version), nil
	}

	var doc struct {
		OpenAPI yaml.Node `yaml:"openapi"`
		Info    struct {
			Version yaml.Node `yaml:"version"`
		} `yaml:"info"`
	}
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return "", "", err
	}
	return yamlScalar(doc.OpenAPI), yamlScalar(doc.Info.Version), nil
}

func jsonScalar(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}

func yamlScalar(n yaml.Node) string {
	if n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		return ""
	}
	return n.Value
}
