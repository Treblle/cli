package client

// Typed views over the "attributes" object of the resources this CLI renders.
//
// These deliberately cover only the fields the CLI uses. Responses carry far
// more (ApiResource alone returns around fifty attributes), and the full body
// stays available through --output json, which re-emits the response verbatim.

// Me is the authenticated user, from GET /me.
type Me struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
	Email     string `json:"email"`
	// AppName is the token's app scope. Anything other than "platform" leaves
	// the token with no abilities on this API.
	AppName string `json:"app_name"`
	// TokenExpiresAt is null for tokens minted with the "Never" option. Null
	// means the token never expires; it does not mean the expiry is unknown.
	TokenExpiresAt *string `json:"token_expires_at"`
}

// Workspace is a workspace, from GET /workspaces.
type Workspace struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// NOTE: this response also contains treblle_api_token. It is intentionally
	// not modelled here so it cannot reach rendered output by accident.
}

// Governance is the nested governance block on an API.
type Governance struct {
	Grade           string   `json:"grade"`
	ScorePercentage *float64 `json:"score_percentage"`
	OverallGrade    string   `json:"overall_grade"`
	OverallScore    *int     `json:"overall_score"`
}

// API is an API record, from GET /workspaces/{id}/apis.
type API struct {
	Name          string     `json:"name"`
	SDK           string     `json:"sdk"`
	Type          string     `json:"type"`
	TotalRequests int        `json:"total_requests"`
	Issues        int        `json:"issues"`
	Score         int        `json:"score"`
	Governance    Governance `json:"governance"`
	// LatestRequestAt is null for an API that has never received traffic.
	LatestRequestAt *string `json:"latest_request_at"`
	IsPrivate       bool    `json:"is_private"`
	// NOTE: this response also contains api_key, one per API. It is
	// intentionally not modelled here so a rendered table cannot leak every key
	// in the workspace onto a shared screen.
}
