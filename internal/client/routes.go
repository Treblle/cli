package client

// Route templates for every endpoint the CLI calls.
//
// They are declared in one place so `make verify-spec` can check them against
// the API's OpenAPI document and catch a path that has been renamed or removed
// upstream, rather than discovering it as a 404 in someone's terminal.
const (
	RouteMe            = "me"
	RouteWorkspaces    = "workspaces"
	RouteWorkspaceAPIs = "workspaces/{workspaceId}/apis"
)

// Routes is the full set, in the form used by the spec check.
var Routes = []string{
	RouteMe,
	RouteWorkspaces,
	RouteWorkspaceAPIs,
}

// PathWorkspaceAPIs builds the APIs path for a workspace.
func PathWorkspaceAPIs(workspaceID string) string {
	return "workspaces/" + workspaceID + "/apis"
}
