// Command verifyspec checks that every route the CLI calls still exists in the
// API's OpenAPI document.
//
// The spec is a synced copy of the one in the platform repository, so this is a
// cheap guard against upstream renaming or removing a path: the failure shows up
// in CI rather than as a 404 for a user.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/treblle/cli/internal/client"
)

// normalise strips whichever version prefix a deployment uses so the comparison
// is about the route itself. The spec documents paths under /api/v1 while the
// CLI's default base URL ends in /v1.
func normalise(path string) string {
	p := strings.Trim(path, "/")
	for _, prefix := range []string{"api/v1/", "api/v2/", "v1/", "v2/"} {
		if strings.HasPrefix(p, prefix) {
			return strings.TrimPrefix(p, prefix)
		}
	}
	return p
}

func main() {
	specPath := "api/openapi.json"
	if len(os.Args) > 1 {
		specPath = os.Args[1]
	}

	raw, err := os.ReadFile(specPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "verifyspec: %v\n", err)
		os.Exit(1)
	}

	var doc struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		fmt.Fprintf(os.Stderr, "verifyspec: parsing %s: %v\n", specPath, err)
		os.Exit(1)
	}

	known := make(map[string]bool, len(doc.Paths))
	for p := range doc.Paths {
		known[normalise(p)] = true
	}

	var missing []string
	for _, route := range client.Routes {
		if !known[normalise(route)] {
			missing = append(missing, route)
		}
	}

	if len(missing) > 0 {
		fmt.Fprintf(os.Stderr, "verifyspec: %d route(s) not found in %s:\n", len(missing), specPath)
		for _, m := range missing {
			fmt.Fprintf(os.Stderr, "  - %s\n", m)
		}
		fmt.Fprintln(os.Stderr, "\nEither the API changed, or api/openapi.json is stale. Re-sync it with: make sync-spec")
		os.Exit(1)
	}

	fmt.Printf("verifyspec: all %d routes present in %s (%d paths)\n", len(client.Routes), specPath, len(doc.Paths))
}
