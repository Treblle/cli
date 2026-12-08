// Package config resolves CLI configuration from flags, environment variables
// and the two files under ~/.treblle.
//
// Configuration is split by secrecy: config.yaml holds non-sensitive profile
// settings and credentials.yaml holds the bearer token and nothing else, so the
// latter can carry a stricter file mode and be excluded from backups or dotfile
// repos independently.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"

	"gopkg.in/yaml.v3"
)

const (
	DefaultBaseURL     = "https://api.treblle.com/v1"
	DefaultIdentityURL = "https://auth.treblle.com"
	DefaultOutput      = "table"
	DefaultProfile     = "default"

	// RequiredApp is the token scope the Platform API needs. A token minted for
	// another app authenticates successfully and then carries no platform
	// abilities at all, which surfaces as a 403 on every command, so it is
	// checked at login rather than left to fail later.
	RequiredApp = "platform"
)

// Profile holds the non-secret settings for one named profile.
type Profile struct {
	BaseURL     string `yaml:"base_url,omitempty"`
	IdentityURL string `yaml:"identity_url,omitempty"`
	Workspace   string `yaml:"workspace,omitempty"`
	Output      string `yaml:"output,omitempty"`
}

// Credentials holds the secret material for one named profile.
type Credentials struct {
	// Token is the Sanctum personal access token.
	Token string `yaml:"token"`
	// ExpiresAt is nil when the token was minted with the "Never" option.
	// A nil value means it never expires; it does not mean "unknown".
	ExpiresAt *string `yaml:"expires_at"`
	App       string  `yaml:"app,omitempty"`
}

// Resolved is a profile with credentials merged in and environment overrides
// applied. Commands depend on this rather than reading files themselves.
//
// The embedded Profile is the *effective* configuration for this run. What was
// actually read from disk is kept separately in stored, because the two must
// not be confused when writing: persisting the effective profile would bake a
// one-off `TREBLLE_BASE_URL=... treblle auth login` into the user's config file
// as though they had chosen it.
type Resolved struct {
	Name string
	Profile
	Credentials

	stored Profile
}

// ToSave returns the profile to write back: the values that came from the file,
// with defaults filled in for anything still unset, and never an environment
// override.
func (r *Resolved) ToSave() Profile {
	p := r.stored
	if p.BaseURL == "" {
		p.BaseURL = DefaultBaseURL
	}
	if p.IdentityURL == "" {
		p.IdentityURL = DefaultIdentityURL
	}
	if p.Output == "" {
		p.Output = DefaultOutput
	}
	return p
}

// SetWorkspace records a deliberately chosen workspace, both for this run and
// for the next call to ToSave.
func (r *Resolved) SetWorkspace(id string) {
	r.Workspace = id
	r.stored.Workspace = id
}

// EnvWorkspaceSet reports whether TREBLLE_WORKSPACE names a workspace, so
// callers can tell an explicit choice from a value merely loaded from a profile.
func EnvWorkspaceSet() bool {
	return os.Getenv("TREBLLE_WORKSPACE") != ""
}

var ErrNoCredentials = errors.New("no credentials for profile")

// Dir returns the configuration directory, honouring TREBLLE_CONFIG_DIR so
// tests never touch the real one.
func Dir() (string, error) {
	if dir := os.Getenv("TREBLLE_CONFIG_DIR"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locating home directory: %w", err)
	}
	return filepath.Join(home, ".treblle"), nil
}

func configPath() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.yaml"), nil
}

func credentialsPath() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "credentials.yaml"), nil
}

// ProfileName resolves which profile to use: an explicit flag wins, then
// TREBLLE_PROFILE, then "default".
func ProfileName(flag string) string {
	if flag != "" {
		return flag
	}
	if env := os.Getenv("TREBLLE_PROFILE"); env != "" {
		return env
	}
	return DefaultProfile
}

func readYAML[T any](path string) (map[string]T, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]T{}, nil
		}
		return nil, err
	}
	out := map[string]T{}
	if err := yaml.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if out == nil {
		out = map[string]T{}
	}
	return out, nil
}

// LoadProfiles reads config.yaml.
func LoadProfiles() (map[string]Profile, error) {
	path, err := configPath()
	if err != nil {
		return nil, err
	}
	return readYAML[Profile](path)
}

// LoadCredentials reads credentials.yaml, refusing to read it if the file is
// readable by anyone other than the owner. A token in a group- or
// world-readable file is already compromised on a shared machine; failing
// loudly is better than silently using it.
func LoadCredentials() (map[string]Credentials, error) {
	path, err := credentialsPath()
	if err != nil {
		return nil, err
	}
	if err := checkFileMode(path); err != nil {
		return nil, err
	}
	return readYAML[Credentials](path)
}

func checkFileMode(path string) error {
	if runtime.GOOS == "windows" {
		// Unix permission bits are not meaningful here. The file is covered
		// instead by the ACL it inherits from the user's profile directory,
		// which by default admits only that user, SYSTEM and administrators.
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf(
			"%s is readable by other users (mode %04o)\nfix it with: chmod 600 %s",
			path, perm, path)
	}
	return nil
}

// Load resolves a single profile, layering environment overrides on top of the
// files. Env vars win outright so CI can run with no ~/.treblle at all.
func Load(profileFlag string) (*Resolved, error) {
	name := ProfileName(profileFlag)

	profiles, err := LoadProfiles()
	if err != nil {
		return nil, err
	}
	creds, err := LoadCredentials()
	if err != nil {
		return nil, err
	}

	r := &Resolved{
		Name:        name,
		Profile:     profiles[name],
		Credentials: creds[name],
		stored:      profiles[name],
	}

	if v := os.Getenv("TREBLLE_BASE_URL"); v != "" {
		r.BaseURL = v
	}
	if v := os.Getenv("TREBLLE_WORKSPACE"); v != "" {
		r.Workspace = v
	}
	if v := os.Getenv("TREBLLE_TOKEN"); v != "" {
		r.Token = v
		// The token came from the environment, so any expiry or app scope
		// recorded on disk describes a different token and must not be
		// reported alongside it.
		r.ExpiresAt = nil
		r.App = ""
	}

	if r.BaseURL == "" {
		r.BaseURL = DefaultBaseURL
	}
	if r.IdentityURL == "" {
		r.IdentityURL = DefaultIdentityURL
	}
	if r.Output == "" {
		r.Output = DefaultOutput
	}

	if err := checkBaseURL(r.BaseURL); err != nil {
		return nil, err
	}

	return r, nil
}

// checkBaseURL refuses a base URL the access token cannot safely be sent to.
//
// Every request carries the token as a bearer header, so a plain http:// base
// - a typo, or a value copied from an internal note - would put it on the
// network unencrypted on the first command. Loopback addresses are exempt:
// nothing leaves the machine, and local development and the tests depend on it.
func checkBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid API base URL %q: expected an address such as %s", raw, DefaultBaseURL)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
		return fmt.Errorf(
			"refusing to use API base URL %q: it is not https, so your access token would be sent unencrypted\n"+
				"Use an https:// address in base_url or TREBLLE_BASE_URL", raw)
	default:
		return fmt.Errorf("invalid API base URL %q: expected an https:// address", raw)
	}
}

func writeYAML(path string, v any, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	data, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	// Write via a temporary file in the same directory so an interrupted write
	// cannot leave a half-written config behind, and create it with the final
	// mode so a token is never briefly world-readable.
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// SaveProfile merges one profile into config.yaml, leaving others untouched.
func SaveProfile(name string, p Profile) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	all, err := LoadProfiles()
	if err != nil {
		return err
	}
	all[name] = p
	return writeYAML(path, all, 0o644)
}

// SaveCredentials merges one profile's credentials into credentials.yaml.
func SaveCredentials(name string, c Credentials) error {
	path, err := credentialsPath()
	if err != nil {
		return err
	}
	all, err := LoadCredentials()
	if err != nil {
		return err
	}
	all[name] = c
	return writeYAML(path, all, 0o600)
}
