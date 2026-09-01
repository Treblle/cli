package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/treblle/cli/internal/config"
)

func meBody(app string, expires string) string {
	exp := "null"
	if expires != "" {
		exp = fmt.Sprintf("%q", expires)
	}
	return fmt.Sprintf(`{
	  "message":"ok",
	  "data":{"id":"u-1","type":"User","attributes":{
	    "first_name":"Ada","last_name":"Lovelace","email":"ada@example.com",
	    "app_name":%q,"token_expires_at":%s}}
	}`, app, exp)
}

func TestValidateAcceptsPlatformToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/me") {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		fmt.Fprint(w, meBody("platform", ""))
	}))
	defer srv.Close()

	me, err := Validate(context.Background(), srv.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	if me.Email != "ada@example.com" {
		t.Errorf("Email = %q", me.Email)
	}
	// A "Never" token reports a null expiry. That means permanent, not unknown.
	if me.TokenExpiresAt != nil {
		t.Errorf("TokenExpiresAt = %v, want nil for a never-expiring token", *me.TokenExpiresAt)
	}
}

// A token minted for another Treblle app authenticates successfully and then
// carries no abilities here, so every later call fails with 403 and nothing
// names the cause. Catching it at login is the only place the diagnosis is cheap.
func TestValidateRejectsWrongAppScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, meBody("insights", ""))
	}))
	defer srv.Close()

	_, err := Validate(context.Background(), srv.URL, "tok")
	if err == nil {
		t.Fatal("expected an error for a token scoped to another app")
	}

	var wrong *WrongAppError
	if !errors.As(err, &wrong) {
		t.Fatalf("got %T, want *WrongAppError", err)
	}
	msg := err.Error()
	for _, want := range []string{"insights", config.RequiredApp, "403"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message should mention %q:\n%s", want, msg)
		}
	}
}

func TestValidatePropagatesAuthFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"message":"You are not authenticated.","error":{"detail":"bad token"}}`)
	}))
	defer srv.Close()

	if _, err := Validate(context.Background(), srv.URL, "bad"); err == nil {
		t.Fatal("expected an error for an invalid token")
	}
}

// Without a terminal the token is read as a plain line so that
// `echo "$PAT" | treblle auth login` works in CI instead of blocking on a prompt.
func TestPasteStrategyReadsPipedStdin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, meBody("platform", ""))
	}))
	defer srv.Close()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		fmt.Fprintln(w, "  piped-token  ")
		w.Close()
	}()

	var out strings.Builder
	s := &PasteStrategy{In: r, Out: &out}

	creds, err := s.Login(context.Background(), &config.Resolved{
		Name:    "default",
		Profile: config.Profile{BaseURL: srv.URL},
	})
	if err != nil {
		t.Fatal(err)
	}
	if creds.Token != "piped-token" {
		t.Errorf("Token = %q, want the trimmed piped value", creds.Token)
	}
	if creds.App != "platform" {
		t.Errorf("App = %q", creds.App)
	}
}

// An invalid token must never reach disk; Login returns before the caller can
// persist anything.
func TestPasteStrategyRejectsBadTokenBeforeSaving(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"message":"You are not authenticated."}`)
	}))
	defer srv.Close()

	r, w, _ := os.Pipe()
	go func() {
		fmt.Fprintln(w, "bad-token")
		w.Close()
	}()

	var out strings.Builder
	s := &PasteStrategy{In: r, Out: &out}

	if _, err := s.Login(context.Background(), &config.Resolved{
		Name:    "default",
		Profile: config.Profile{BaseURL: srv.URL},
	}); err == nil {
		t.Fatal("expected Login to fail for an invalid token")
	}
}
