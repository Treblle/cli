package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// skipWithoutUnixModes skips a test of permission bits on Windows, where they
// are not meaningful: the credentials file is protected there by the ACL it
// inherits from the user's profile directory.
func skipWithoutUnixModes(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits are not meaningful on Windows")
	}
}

func withTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TREBLLE_CONFIG_DIR", dir)
	// Clear inherited overrides so a developer's real environment cannot
	// change what these tests observe.
	for _, k := range []string{"TREBLLE_PROFILE", "TREBLLE_TOKEN", "TREBLLE_WORKSPACE", "TREBLLE_BASE_URL"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	return dir
}

func TestProfileNamePrecedence(t *testing.T) {
	withTempDir(t)

	if got := ProfileName(""); got != DefaultProfile {
		t.Fatalf("no flag, no env: got %q want %q", got, DefaultProfile)
	}

	t.Setenv("TREBLLE_PROFILE", "from-env")
	if got := ProfileName(""); got != "from-env" {
		t.Fatalf("env: got %q want from-env", got)
	}

	// The flag is the most explicit signal and must win over the environment.
	if got := ProfileName("from-flag"); got != "from-flag" {
		t.Fatalf("flag over env: got %q want from-flag", got)
	}
}

func TestLoadAppliesDefaults(t *testing.T) {
	withTempDir(t)

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.BaseURL != DefaultBaseURL {
		t.Errorf("BaseURL = %q, want %q", cfg.BaseURL, DefaultBaseURL)
	}
	if cfg.IdentityURL != DefaultIdentityURL {
		t.Errorf("IdentityURL = %q, want %q", cfg.IdentityURL, DefaultIdentityURL)
	}
	if cfg.Output != DefaultOutput {
		t.Errorf("Output = %q, want %q", cfg.Output, DefaultOutput)
	}
}

func TestEnvOverridesFile(t *testing.T) {
	withTempDir(t)

	if err := SaveProfile("default", Profile{BaseURL: "https://from-file.example", Workspace: "ws-file"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TREBLLE_BASE_URL", "https://from-env.example")
	t.Setenv("TREBLLE_WORKSPACE", "ws-env")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BaseURL != "https://from-env.example" {
		t.Errorf("BaseURL = %q, want the environment value", cfg.BaseURL)
	}
	if cfg.Workspace != "ws-env" {
		t.Errorf("Workspace = %q, want the environment value", cfg.Workspace)
	}
}

// A token supplied through the environment is a different token from the one on
// disk, so the stored expiry and app scope must not be reported next to it.
func TestEnvTokenDropsStoredMetadata(t *testing.T) {
	withTempDir(t)

	expires := "2020-01-01T00:00:00Z"
	if err := SaveCredentials("default", Credentials{Token: "disk-token", ExpiresAt: &expires, App: "platform"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TREBLLE_TOKEN", "env-token")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Token != "env-token" {
		t.Fatalf("Token = %q, want env-token", cfg.Token)
	}
	if cfg.ExpiresAt != nil {
		t.Errorf("ExpiresAt = %v, want nil for an environment-supplied token", *cfg.ExpiresAt)
	}
	if cfg.App != "" {
		t.Errorf("App = %q, want empty for an environment-supplied token", cfg.App)
	}
}

func TestSaveCredentialsIsOwnerOnly(t *testing.T) {
	skipWithoutUnixModes(t)
	dir := withTempDir(t)

	if err := SaveCredentials("default", Credentials{Token: "secret"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "credentials.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("credentials.yaml mode = %04o, want 0600", perm)
	}
}

// A token in a group- or world-readable file is already exposed on a shared
// machine. Refusing to read it is better than silently using it.
func TestLoadCredentialsRefusesLooseMode(t *testing.T) {
	skipWithoutUnixModes(t)
	dir := withTempDir(t)

	if err := SaveCredentials("default", Credentials{Token: "secret"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "credentials.yaml")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadCredentials(); err == nil {
		t.Fatal("expected an error for a world-readable credentials file, got nil")
	}
}

func TestSaveProfilePreservesOtherProfiles(t *testing.T) {
	withTempDir(t)

	if err := SaveProfile("default", Profile{Workspace: "ws-1"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveProfile("staging", Profile{Workspace: "ws-2"}); err != nil {
		t.Fatal(err)
	}

	all, err := LoadProfiles()
	if err != nil {
		t.Fatal(err)
	}
	if all["default"].Workspace != "ws-1" || all["staging"].Workspace != "ws-2" {
		t.Fatalf("profiles clobbered each other: %+v", all)
	}
}

func TestMissingFilesAreNotAnError(t *testing.T) {
	withTempDir(t)

	if _, err := Load("nonexistent-profile"); err != nil {
		t.Fatalf("Load with no files present: %v", err)
	}
}

// A one-off environment override must not become the profile's permanent
// setting. Writing the effective profile back would turn
// `TREBLLE_BASE_URL=... treblle auth login` into a permanent repoint of the
// user's config.
func TestToSaveExcludesEnvironmentOverrides(t *testing.T) {
	withTempDir(t)

	if err := SaveProfile("default", Profile{BaseURL: "https://real.example/v1", Workspace: "ws-real"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TREBLLE_BASE_URL", "http://127.0.0.1:8877/v1")
	t.Setenv("TREBLLE_WORKSPACE", "ws-throwaway")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	// The override applies to this run...
	if cfg.BaseURL != "http://127.0.0.1:8877/v1" {
		t.Fatalf("effective BaseURL = %q, want the override", cfg.BaseURL)
	}
	// ...but must not be what gets written back.
	saved := cfg.ToSave()
	if saved.BaseURL != "https://real.example/v1" {
		t.Errorf("ToSave().BaseURL = %q, want the on-disk value", saved.BaseURL)
	}
	if saved.Workspace != "ws-real" {
		t.Errorf("ToSave().Workspace = %q, want the on-disk value", saved.Workspace)
	}
}

// A fresh profile still gets sensible defaults written, taken from the
// constants rather than from the environment.
func TestToSaveFillsDefaultsForNewProfile(t *testing.T) {
	withTempDir(t)
	t.Setenv("TREBLLE_BASE_URL", "http://127.0.0.1:9999/v1")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	saved := cfg.ToSave()
	if saved.BaseURL != DefaultBaseURL {
		t.Errorf("ToSave().BaseURL = %q, want the default %q", saved.BaseURL, DefaultBaseURL)
	}
	if saved.IdentityURL != DefaultIdentityURL {
		t.Errorf("ToSave().IdentityURL = %q", saved.IdentityURL)
	}
}

func TestSetWorkspaceUpdatesBothViews(t *testing.T) {
	withTempDir(t)

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.SetWorkspace("ws-chosen")

	if cfg.Workspace != "ws-chosen" {
		t.Errorf("effective Workspace = %q", cfg.Workspace)
	}
	if cfg.ToSave().Workspace != "ws-chosen" {
		t.Errorf("ToSave().Workspace = %q, want the chosen value", cfg.ToSave().Workspace)
	}
}

// Every request carries the token as a bearer header, so a plain-http base
// URL would put it on the network unencrypted on the first command.
func TestLoadRefusesInsecureBaseURL(t *testing.T) {
	for _, bad := range []string{"http://api.treblle.com/v1", "http://10.0.0.5/v1", "ftp://api.treblle.com", "api.treblle.com/v1", "not a url"} {
		withTempDir(t)
		t.Setenv("TREBLLE_BASE_URL", bad)
		if _, err := Load(""); err == nil {
			t.Errorf("Load accepted base URL %q", bad)
		}
	}
	for _, ok := range []string{"https://api.treblle.com/v1", "http://localhost:8080/v1", "http://127.0.0.1:8877/v1", "http://[::1]:8877/v1"} {
		withTempDir(t)
		t.Setenv("TREBLLE_BASE_URL", ok)
		if _, err := Load(""); err != nil {
			t.Errorf("Load rejected base URL %q: %v", ok, err)
		}
	}
}
