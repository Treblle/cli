package specsync

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ConfigName is the mapping file looked for at the root of a sync.
const ConfigName = ".treblle.yml"

var configNames = []string{ConfigName, ".treblle.yaml"}

// Mapping ties one specification file to the Treblle API it documents.
type Mapping struct {
	// Path is relative to the config file and always slash-separated, so one
	// file works on every platform.
	Path string `yaml:"path"`
	API  string `yaml:"api"`
	// Version pins the file to one stored version for `specs pull`, which
	// otherwise takes the newest. `specs sync` uploads whatever version the
	// file itself carries and does not read it.
	Version string `yaml:"version,omitempty"`
}

// Config is the contents of a .treblle.yml.
type Config struct {
	Specs []Mapping `yaml:"specs"`

	// File is where the config was loaded from.
	File string `yaml:"-"`
}

// FindConfig returns the mapping file in dir, or "" if there is none.
func FindConfig(dir string) string {
	for _, name := range configNames {
		file := filepath.Join(dir, name)
		if info, err := os.Stat(file); err == nil && !info.IsDir() {
			return file
		}
	}
	return ""
}

// LoadConfig reads and checks a mapping file.
func LoadConfig(file string) (*Config, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", file, err)
	}

	cfg := &Config{File: file}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	// A misspelt key would otherwise be dropped, leaving a specification
	// unmapped for no visible reason.
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parsing %s: %w", file, err)
	}
	if len(cfg.Specs) == 0 {
		return nil, fmt.Errorf("%s lists no specifications\nExpected:\n\n%s", file, ConfigExample)
	}

	seen := map[string]bool{}
	for i := range cfg.Specs {
		m := &cfg.Specs[i]
		m.Path, m.API, m.Version = strings.TrimSpace(m.Path), strings.TrimSpace(m.API), strings.TrimSpace(m.Version)

		if m.Path == "" {
			return nil, fmt.Errorf("%s: specs[%d] has no path", file, i)
		}
		if m.API == "" {
			return nil, fmt.Errorf("%s: %s has no api id\nFind ids with: treblle apis list", file, m.Path)
		}
		clean := path.Clean(filepath.ToSlash(m.Path))
		if path.IsAbs(clean) || filepath.IsAbs(m.Path) || clean == ".." || strings.HasPrefix(clean, "../") {
			return nil, fmt.Errorf("%s: %s must be a path inside the directory holding the config file", file, m.Path)
		}
		if seen[clean] {
			return nil, fmt.Errorf("%s: %s is listed more than once", file, m.Path)
		}
		seen[clean] = true
		m.Path = clean
	}
	return cfg, nil
}

// Resolve returns the location on disk of a mapped specification.
func (c *Config) Resolve(m Mapping) string {
	return filepath.Join(filepath.Dir(c.File), filepath.FromSlash(m.Path))
}

// ConfigExample is shown wherever the user needs to be told the file's shape.
const ConfigExample = `  specs:
    - path: openapi.yaml
      api: <api id>
    - path: services/billing/openapi.json
      api: <api id>`
