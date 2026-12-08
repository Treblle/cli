package client

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// APIError is a non-2xx response. Its Error() is written to be the last thing a
// user needs to read: it says what to run next rather than only what went wrong.
type APIError struct {
	StatusCode int
	// Message and Detail come from the API's problem+json body:
	// {"message": ..., "error": {"title": ..., "detail": ...}}
	Message string
	Detail  string
	Title   string
	// Fields holds per-field validation messages, when the response carried
	// an "errors" object: {"errors": {"openapi_spec": ["..."]}}.
	Fields map[string][]string
	// URL is the request URL, used to suggest a base-path fix on a 404.
	URL string
	// BaseURL is the configured API base, quoted in the 404 hint.
	BaseURL string
}

type problemBody struct {
	Message string `json:"message"`
	Error   struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
		Link   string `json:"link"`
	} `json:"error"`
	// Errors is decoded separately and leniently: if it is not the field map
	// expected, the rest of the body must still be read.
	Errors json.RawMessage `json:"errors"`
}

// fieldErrors returns the per-field validation messages, or nil when the body
// has none in the expected shape.
func (p problemBody) fieldErrors() map[string][]string {
	if len(p.Errors) == 0 {
		return nil
	}
	var fields map[string][]string
	if json.Unmarshal(p.Errors, &fields) != nil || len(fields) == 0 {
		return nil
	}
	return fields
}

func (e *APIError) Error() string {
	var b strings.Builder

	headline := e.Message
	if headline == "" {
		headline = http.StatusText(e.StatusCode)
	}
	fmt.Fprintf(&b, "%s (HTTP %d)", headline, e.StatusCode)

	if e.Detail != "" && e.Detail != e.Message {
		fmt.Fprintf(&b, "\n%s", e.Detail)
	}

	// Which field failed, and why, is the whole answer to a validation error.
	names := make([]string, 0, len(e.Fields))
	for name := range e.Fields {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(&b, "\n  %s: %s", name, strings.Join(e.Fields[name], "; "))
	}

	if hint := e.hint(); hint != "" {
		fmt.Fprintf(&b, "\n\n%s", hint)
	}
	return b.String()
}

// hint turns a status code into the specific next action. Each case here is a
// failure mode that is genuinely hard to diagnose from the status code alone.
func (e *APIError) hint() string {
	switch e.StatusCode {
	case http.StatusUnauthorized:
		return "Your token is missing, invalid, or expired.\nRun: treblle auth login"

	case http.StatusForbidden:
		// A token minted for a different app (insights, aspen, alfred)
		// authenticates fine but carries no platform abilities, so every
		// request 403s with nothing pointing at the real cause.
		return "You may not have access to this workspace, or your token may be\n" +
			"scoped to the wrong app. Check with: treblle auth status\n" +
			"The app scope must be \"platform\"."

	case http.StatusNotFound:
		// The API prefix differs between deployments; a 404 on every route is
		// far more likely to be a wrong base path than a missing record.
		if alt := alternateBase(e.BaseURL); alt != "" {
			return fmt.Sprintf(
				"If every command fails this way, the API base path may be wrong.\nTry: TREBLLE_BASE_URL=%s treblle apis list", alt)
		}
		return ""

	case http.StatusTooManyRequests:
		return "Rate limit exceeded (the API allows 2000 requests/minute).\nWait a moment and try again."
	}

	if e.StatusCode >= 500 {
		return "This is a server-side error. If it persists, contact Treblle support."
	}
	return ""
}

// alternateBase proposes the other plausible API prefix. The OpenAPI spec
// documents paths under /api/v1 while the configured default is /v1, so if one
// 404s the other is the first thing worth trying.
func alternateBase(base string) string {
	base = strings.TrimRight(base, "/")
	switch {
	case strings.HasSuffix(base, "/api/v1"):
		return strings.TrimSuffix(base, "/api/v1") + "/v1"
	case strings.HasSuffix(base, "/v1"):
		return strings.TrimSuffix(base, "/v1") + "/api/v1"
	default:
		return ""
	}
}
