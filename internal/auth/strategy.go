// Package auth obtains and validates Treblle credentials.
package auth

import (
	"context"
	"fmt"

	"github.com/treblle/cli/internal/client"
	"github.com/treblle/cli/internal/config"
)

// Strategy obtains credentials for a profile.
//
// The interface exists so a browser-based login can be added later as a second
// implementation without touching the commands, the client, or the on-disk
// config format. Today there is exactly one implementation, PasteStrategy.
type Strategy interface {
	// Name identifies the strategy in messages.
	Name() string
	// Login returns validated credentials ready to persist.
	Login(ctx context.Context, profile *config.Resolved) (config.Credentials, error)
}

// WrongAppError reports a token scoped to a different Treblle app.
//
// This is worth its own type because the failure is otherwise invisible: such a
// token authenticates successfully, so /me succeeds, and only later does every
// authorised call return 403 with nothing naming the cause.
type WrongAppError struct {
	Got string
}

func (e *WrongAppError) Error() string {
	got := e.Got
	if got == "" {
		got = "(none)"
	}
	return fmt.Sprintf(
		"this token is scoped to the %q app, but the Platform API needs %q.\n"+
			"It would authenticate but have no permissions, so every command would fail with 403.\n"+
			"Create a new token with the app set to %q and try again.",
		got, config.RequiredApp, config.RequiredApp)
}

// Validate checks a token against GET /me and confirms its app scope.
// It returns the identity behind the token so callers can record the expiry.
func Validate(ctx context.Context, baseURL, token string) (*client.Me, error) {
	c := client.New(baseURL, token)

	res, err := client.GetSingle[client.Me](ctx, c, client.RouteMe, nil)
	if err != nil {
		return nil, err
	}
	me := res.Data.Attributes

	if me.AppName != config.RequiredApp {
		return nil, &WrongAppError{Got: me.AppName}
	}
	return &me, nil
}
