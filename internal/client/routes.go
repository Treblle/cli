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
	RouteAPIRequests   = "workspaces/{workspaceId}/apis/{apiId}/requests"
	RouteAPIRequest    = "workspaces/{workspaceId}/apis/{apiId}/requests/{requestId}"
	RouteAPIEndpoints  = "workspaces/{workspaceId}/apis/{apiId}/endpoints"
	RouteAPIEndpoint   = "workspaces/{workspaceId}/apis/{apiId}/endpoints/{endpointId}"
)

// Routes is the full set, in the form used by the spec check.
var Routes = []string{
	RouteMe,
	RouteWorkspaces,
	RouteWorkspaceAPIs,
	RouteAPIRequests,
	RouteAPIRequest,
	RouteAPIEndpoints,
	RouteAPIEndpoint,
}

// PathWorkspaceAPIs builds the APIs path for a workspace.
func PathWorkspaceAPIs(workspaceID string) string {
	return "workspaces/" + workspaceID + "/apis"
}

// PathAPIRequests builds the requests path for a single API.
func PathAPIRequests(workspaceID, apiID string) string {
	return "workspaces/" + workspaceID + "/apis/" + apiID + "/requests"
}

// PathAPIRequest builds the path for a single logged request.
func PathAPIRequest(workspaceID, apiID, requestID string) string {
	return PathAPIRequests(workspaceID, apiID) + "/" + requestID
}

// PathAPIEndpoints builds the endpoints path for a single API.
func PathAPIEndpoints(workspaceID, apiID string) string {
	return "workspaces/" + workspaceID + "/apis/" + apiID + "/endpoints"
}

// PathAPIEndpoint builds the path for a single endpoint.
func PathAPIEndpoint(workspaceID, apiID, endpointID string) string {
	return PathAPIEndpoints(workspaceID, apiID) + "/" + endpointID
}
