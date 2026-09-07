package client

import "encoding/json"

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
	URL           string     `json:"api_url"`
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

// Request is a logged HTTP request, from GET /workspaces/{id}/requests and
// GET /workspaces/{id}/apis/{id}/requests.
type Request struct {
	Path     string `json:"path"`
	HTTPCode int    `json:"http_code"`
	Method   string `json:"method"`
	Device   string `json:"device"`
	Source   string `json:"source"`
	HasAuth  bool   `json:"has_auth"`
	// ThreatLevel and Location are null on a request the platform could not
	// classify or geolocate.
	ThreatLevel *string `json:"threat_level"`
	Location    *string `json:"location"`
	// LoadTime and ResponseSize are objects rather than preformatted strings:
	// the API rounds the figure and names its unit, leaving the display to the
	// caller (Format::loadTime / Format::responseSize in the platform).
	LoadTime     Measure `json:"formatted_load_time"`
	ResponseSize Measure `json:"formatted_response_size"`
	// CreatedAt is modelled as a pointer so output.Since can render a missing
	// timestamp rather than a zero date.
	CreatedAt *string `json:"created_at"`
	// NOTE: this response also contains ip_address and external_user_id. They
	// are intentionally not rendered into the table: a request list is the one
	// place the CLI could print end-user PII onto a shared screen. Both stay
	// available through --output json.
	IPAddress      *string `json:"ip_address"`
	ExternalUserID *string `json:"external_user_id"`

	// The remaining fields are rendered only by the single-request view, where
	// the user asked for this one record by id.
	EndpointPath  string  `json:"endpoint_path"`
	RequestURL    string  `json:"request_url"`
	AppName       string  `json:"app_name"`
	ExternalTagID *string `json:"external_tag_id"`
	// NOTE: the single-request response also carries request/response headers
	// and bodies (request_data, request, response, server, queries,
	// security_data, log_file). They routinely contain Authorization headers
	// and cookies, so they are intentionally not modelled here; --output json
	// remains the way to read them.
}

// Measure is a numeric display value with the unit it is expressed in. Load
// times, response sizes and average load times all arrive in this shape.
//
// IsGood is the API's own verdict on the figure (a load time under 150ms, a
// response under 500KB) and is carried here rather than re-derived.
type Measure struct {
	Value  float64 `json:"value"`
	Unit   string  `json:"unit"`
	IsGood bool    `json:"is_good"`
}

// Endpoint is an API endpoint, from GET /workspaces/{id}/apis/{id}/endpoints.
type Endpoint struct {
	Path   string `json:"path"`
	Method string `json:"method"`
	// APIName is present only on the single-endpoint response, which loads the
	// relation; the list omits it.
	APIName     string `json:"api_name"`
	Description string `json:"description"`
	Alias       string `json:"alias"`
	// NumberOfRequests counts the selected metrics window, not all time.
	NumberOfRequests       float64 `json:"number_of_requests"`
	NumberOfRequestsChange float64 `json:"number_of_requests_percentage"`
	AverageLoadTime        Measure `json:"formatted_average_load_time"`
	AverageLoadTimeChange  float64 `json:"average_load_time_percentage"`
	IsMuted                bool    `json:"is_muted"`
	IncludeInDocs          bool    `json:"include_in_docs"`
	IsZombie               bool    `json:"is_zombie"`
	UpdatedAt              *string `json:"updated_at"`
	// NOTE: this response also carries graph_data (a per-endpoint sparkline
	// series) and request_schema/response_schema. They are many kilobytes each
	// and are left to --output json rather than modelled for a table.
}

// Uploader is who uploaded a specification. It is null for a spec the platform
// generated itself.
type Uploader struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// GovernanceScore is a grade with the percentage behind it. Named apart from
// the plain string grades on API and DesignTimeGovernance, which it is not.
type GovernanceScore struct {
	Grade string  `json:"grade"`
	Score float64 `json:"score"`
}

// Specification is an uploaded OpenAPI document, from the specification upload.
type Specification struct {
	FileName string `json:"file_name"`
	// Version is the bare info.version with any leading "v" stripped by the
	// server, so an uploaded "v2" comes back as "2".
	Version         string          `json:"version"`
	Source          string          `json:"source"`
	CreatedAt       *string         `json:"created_at"`
	UploadedBy      *Uploader       `json:"uploaded_by"`
	GovernanceScore GovernanceScore `json:"governance_score"`
}

// GovernanceTest is one rule the specification was checked against.
//
// Locations, Reason and Remediation are only present on a failing or warning
// test. Locations is left raw because its shape is not part of the contract the
// CLI renders; LocationsCount is what the summary needs.
type GovernanceTest struct {
	Title          string          `json:"title"`
	Description    string          `json:"description"`
	Status         string          `json:"status"`
	Locations      json.RawMessage `json:"locations"`
	LocationsCount int             `json:"locations_count"`
	Reason         string          `json:"reason"`
	Remediation    string          `json:"remediation"`
}

// GovernanceCategory groups the tests under one heading.
type GovernanceCategory struct {
	Title string           `json:"title"`
	Score float64          `json:"score"`
	Grade string           `json:"grade"`
	Tests []GovernanceTest `json:"tests"`
}

// GovernanceReport is a governance report. Both kinds share this shape and
// differ only in the field naming what was scored.
//
// Named for the report rather than reusing Governance, which is already the
// nested grade block on an API.
//
// An unscored API is not an error: both endpoints answer 200 with a zero score,
// an "F" grade and no categories. Categories is therefore what distinguishes
// "never scored" from a genuine F.
type GovernanceReport struct {
	Score float64 `json:"overall_governance_score"`
	Grade string  `json:"overall_governance_grade"`
	// SpecVersion and SpecUploadedAt are design-time only.
	SpecVersion    *string `json:"spec_version"`
	SpecUploadedAt *string `json:"spec_uploaded_at"`
	// LastCheckedAt is run-time only.
	LastCheckedAt *string              `json:"last_check_done_at"`
	Categories    []GovernanceCategory `json:"categories"`
}
