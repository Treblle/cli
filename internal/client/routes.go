package client

import "net/url"

// Route templates for every endpoint the CLI calls.
//
// They are declared in one place so `make verify-spec` can check them against
// the API's OpenAPI document and catch a path that has been renamed or removed
// upstream, rather than discovering it as a 404 in someone's terminal.
const (
	RouteMe            = "me"
	RouteWorkspaces    = "workspaces"
	RouteWorkspaceAPIs = "workspaces/{workspaceId}/apis"
	RouteAPI           = "workspaces/{workspaceId}/apis/{apiId}"
	RouteAPIRequests   = "workspaces/{workspaceId}/apis/{apiId}/requests"
	RouteAPIRequest    = "workspaces/{workspaceId}/apis/{apiId}/requests/{requestId}"
	RouteAPIEndpoints  = "workspaces/{workspaceId}/apis/{apiId}/endpoints"
	RouteAPIEndpoint   = "workspaces/{workspaceId}/apis/{apiId}/endpoints/{endpointId}"

	RouteAPISpecs      = "workspaces/{workspaceId}/apis/{apiId}/documentation/specifications"
	RouteAPISpec       = "workspaces/{workspaceId}/apis/{apiId}/documentation/specifications/{specificationId}"
	RouteAPISpecUpload = "workspaces/{workspaceId}/apis/{apiId}/documentation/specifications/upload/user"
	// The stored document itself, as opposed to RouteAPISpec's record of it.
	RouteAPISpecDownload = "workspaces/{workspaceId}/apis/{apiId}/documentation/specifications/{specificationId}/download"

	// Governance comes in two reports: design-time scores the uploaded
	// specification, run-time scores observed traffic. They are separate
	// endpoints rather than one with a mode, so the CLI keeps them separate too.
	RouteAPIDesignTimeGovernance = "workspaces/{workspaceId}/apis/{apiId}/design-time-governance"
	RouteAPIRunTimeGovernance    = "workspaces/{workspaceId}/apis/{apiId}/run-time-governance"
)

// Routes is the full set, in the form used by the spec check.
var Routes = []string{
	RouteMe,
	RouteWorkspaces,
	RouteWorkspaceAPIs,
	RouteAPI,
	RouteAPIRequests,
	RouteAPIRequest,
	RouteAPIEndpoints,
	RouteAPIEndpoint,
	RouteAPISpecs,
	RouteAPISpec,
	RouteAPISpecUpload,
	RouteAPISpecDownload,
	RouteAPIDesignTimeGovernance,
	RouteAPIRunTimeGovernance,
}

// seg escapes one caller-supplied id for use as a single path segment.
//
// Ids arrive from flags, arguments and the environment, so they are escaped
// rather than trusted: an unescaped "/", "?" or "#" would let a value address
// a different route or smuggle in a query. A segment that would be empty or a
// "." / ".." reference is rejected separately by newRequest, since escaping
// cannot neutralise those.
func seg(id string) string {
	return url.PathEscape(id)
}

// PathWorkspaceAPIs builds the APIs path for a workspace.
func PathWorkspaceAPIs(workspaceID string) string {
	return "workspaces/" + seg(workspaceID) + "/apis"
}

// PathAPIRequests builds the requests path for a single API.
func PathAPIRequests(workspaceID, apiID string) string {
	return PathAPI(workspaceID, apiID) + "/requests"
}

// PathAPIRequest builds the path for a single logged request.
func PathAPIRequest(workspaceID, apiID, requestID string) string {
	return PathAPIRequests(workspaceID, apiID) + "/" + seg(requestID)
}

// PathAPIEndpoints builds the endpoints path for a single API.
func PathAPIEndpoints(workspaceID, apiID string) string {
	return PathAPI(workspaceID, apiID) + "/endpoints"
}

// PathAPIEndpoint builds the path for a single endpoint.
func PathAPIEndpoint(workspaceID, apiID, endpointID string) string {
	return PathAPIEndpoints(workspaceID, apiID) + "/" + seg(endpointID)
}

// PathAPI builds the path for a single API.
func PathAPI(workspaceID, apiID string) string {
	return PathWorkspaceAPIs(workspaceID) + "/" + seg(apiID)
}

// PathAPISpecs builds the specifications path for an API.
func PathAPISpecs(workspaceID, apiID string) string {
	return PathAPI(workspaceID, apiID) + "/documentation/specifications"
}

// PathAPISpec builds the path for a single specification.
func PathAPISpec(workspaceID, apiID, specID string) string {
	return PathAPISpecs(workspaceID, apiID) + "/" + seg(specID)
}

// PathAPISpecDownload builds the path that serves a stored specification file.
func PathAPISpecDownload(workspaceID, apiID, specID string) string {
	return PathAPISpec(workspaceID, apiID, specID) + "/download"
}

// PathAPIRunTimeGovernance builds the run-time governance path for an API.
func PathAPIRunTimeGovernance(workspaceID, apiID string) string {
	return PathAPI(workspaceID, apiID) + "/run-time-governance"
}

// PathAPISpecUpload builds the specification upload path for an API.
func PathAPISpecUpload(workspaceID, apiID string) string {
	return PathAPISpecs(workspaceID, apiID) + "/upload/user"
}

// PathAPIDesignTimeGovernance builds the design-time governance path for an API.
//
// Design-time governance scores the uploaded specification; run-time governance
// is a separate report scored from observed traffic.
func PathAPIDesignTimeGovernance(workspaceID, apiID string) string {
	return PathAPI(workspaceID, apiID) + "/design-time-governance"
}
