package cli

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/Treblle/cli/internal/client"
)

// The exit code is the whole point of a gate: a pipeline has to tell a verdict
// about the API from a fault in the run. runCLI drives the command tree
// directly and never reaches Execute, so the mapping is tested here.
func TestExitCodeSeparatesAVerdictFromAFault(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"success", nil, exitOK},
		{"governance verdict", &verdictError{code: exitVerdict, err: errors.New("score too low")}, exitVerdict},
		{"a verdict wrapped further up", fmt.Errorf("scoring: %w",
			&verdictError{code: exitVerdict, err: errors.New("score too low")}), exitVerdict},
		{"an expired token", &client.APIError{StatusCode: http.StatusUnauthorized}, exitFailure},
		{"anything else", errors.New("connection refused"), exitFailure},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := exitCode(tc.err); got != tc.want {
				t.Errorf("exitCode(%v) = %d, want %d", tc.err, got, tc.want)
			}
		})
	}
}
