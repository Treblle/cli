package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// governanceBody carries a passing and a failing test, and the findings the API
// attaches only to the failing one.
const governanceBody = `{
  "message": "ok",
  "data": {
    "id": "api-1",
    "type": "DesignTimeGovernance",
    "attributes": {
      "overall_governance_score": 72.5,
      "overall_governance_grade": "C",
      "spec_version": "2",
      "spec_uploaded_at": null,
      "categories": [
        {
          "title": "Security",
          "score": 50,
          "grade": "D",
          "tests": [
            {"title": "Uses HTTPS", "description": "All servers use TLS", "status": "Pass"},
            {
              "title": "Defines a security scheme",
              "description": "The document declares how callers authenticate",
              "status": "Fail",
              "locations": [{"path": "/paths/~1invoices"}],
              "locations_count": 3,
              "reason": "No securitySchemes block was found",
              "remediation": "Add components.securitySchemes and reference it"
            }
          ]
        },
        {
          "title": "Documentation",
          "score": 95,
          "grade": "A",
          "tests": [{"title": "Has descriptions", "description": "Operations are described", "status": "Pass"}]
        }
      ]
    }
  }
}`

func TestGovernanceDesignTimeRendersSummaryAndCategories(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, governanceBody)
	}))
	defer srv.Close()

	stdout, stderr, err := runCLI(t, srv.URL, "governance", "design-time", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/workspaces/ws-1/apis/api-1/design-time-governance" {
		t.Errorf("path = %q, want the design-time governance route", gotPath)
	}
	for _, want := range []string{"72.5%", "Security", "Documentation", "95%"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("report missing %q:\n%s", want, stdout)
		}
	}
	// The findings themselves are behind --tests, but the count is not, or a
	// passing-looking table would hide them.
	if !strings.Contains(stderr, "--tests") {
		t.Errorf("expected a pointer to --tests, got: %q", stderr)
	}
}

func TestGovernanceDesignTimeTestsListsFindings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, governanceBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "governance", "design-time", "--api", "api-1", "--tests")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Defines a security scheme",
		"No securitySchemes block was found",
		"Add components.securitySchemes",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("--tests output missing %q:\n%s", want, stdout)
		}
	}
	// Only failing and warning tests carry findings; a passing one would be
	// noise in a list meant to be acted on.
	if strings.Contains(stdout, "Uses HTTPS") {
		t.Errorf("--tests should list only the failing tests:\n%s", stdout)
	}
}

// An API with no specification is answered with a zero score and an "F", not an
// error. Rendering that as a real failing grade would be wrong.
func TestGovernanceDesignTimeExplainsTheMissingSpecification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"message":"ok","data":{"id":"api-1","type":"DesignTimeGovernance","attributes":{
		  "overall_governance_score":0,"overall_governance_grade":"F","spec_version":null,
		  "spec_uploaded_at":null,"categories":[]}}}`)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "governance", "design-time", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "No specification has been uploaded") {
		t.Errorf("expected the empty state to be explained, got:\n%s", stdout)
	}
	if strings.Contains(stdout, "Grade") {
		t.Errorf("an unscored API should not be rendered as a grade:\n%s", stdout)
	}
	if !strings.Contains(stdout, "specs upload") {
		t.Errorf("empty state should name the fix, got:\n%s", stdout)
	}
}

func TestGovernanceDesignTimeSendsTheSpecVersionFilter(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, governanceBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "governance", "design-time", "--api", "api-1", "--spec-version", "1.2.0"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "filter%5Bspec_version%5D=1.2.0") {
		t.Errorf("query %q missing the spec version", gotQuery)
	}
}

func TestGovernanceDesignTimeJSONKeepsFullBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, governanceBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "governance", "design-time", "--api", "api-1", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Data struct {
			Attributes json.RawMessage `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, stdout)
	}
	// locations is left raw rather than modelled, so it must still reach json.
	if !strings.Contains(string(payload.Data.Attributes), "locations") {
		t.Error("json output should preserve the response verbatim, including locations")
	}
}

// A table of grades with no verdict leaves a piped log ambiguous, so both the
// summary and the --tests view state the outcome when nothing failed.
func TestGovernanceDesignTimeStatesThatEverythingPassed(t *testing.T) {
	body := `{"message":"ok","data":{"id":"api-1","type":"DesignTimeGovernance","attributes":{
	  "overall_governance_score":100,"overall_governance_grade":"A","spec_version":"2",
	  "spec_uploaded_at":null,"categories":[{"title":"Security","score":100,"grade":"A",
	  "tests":[{"title":"Uses HTTPS","description":"All servers use TLS","status":"Pass"}]}]}}}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	for _, args := range [][]string{
		{"governance", "design-time", "--api", "api-1"},
		{"governance", "design-time", "--api", "api-1", "--tests"},
	} {
		stdout, _, err := runCLI(t, srv.URL, args...)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stdout, "Every test passed") {
			t.Errorf("%v should state the outcome:\n%s", args, stdout)
		}
	}
}

// Run-time governance is the second report, with the same shape but keyed on
// when it last ran rather than on a spec version.
const runTimeGovernanceBody = `{
  "message": "ok",
  "data": {
    "id": "api-1",
    "type": "RuntimeGovernance",
    "attributes": {
      "overall_governance_score": 81,
      "overall_governance_grade": "B",
      "last_check_done_at": null,
      "categories": [
        {"title": "Performance", "score": 81, "grade": "B", "tests": [
          {"title": "Responds under 500ms", "description": "p95 latency", "status": "Pass"},
          {"title": "No 5xx responses", "description": "Server errors", "status": "Fail",
           "reason": "14 requests returned 500", "remediation": "Investigate the failing endpoint"}
        ]}
      ]
    }
  }
}`

func TestGovernanceRunTimeUsesItsOwnRoute(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, runTimeGovernanceBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "governance", "run-time", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/workspaces/ws-1/apis/api-1/run-time-governance" {
		t.Errorf("path = %q, want the run-time governance route", gotPath)
	}
	for _, want := range []string{"81%", "Performance", "Last checked"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("report missing %q:\n%s", want, stdout)
		}
	}
	// The design-time summary field has no place in a run-time report.
	if strings.Contains(stdout, "Spec version") {
		t.Errorf("run-time report should not carry a spec version:\n%s", stdout)
	}
}

// The run-time window is a free-form TimePeriodFilter, which discards a period
// it cannot parse, so it shares the requests validator rather than the closed
// set the endpoints routes use.
func TestGovernanceRunTimeRejectsMalformedPeriod(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent for a period the API would discard")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "governance", "run-time", "--api", "api-1", "--period", "days,7")
	if err == nil {
		t.Fatal("expected an error for a malformed period")
	}
	if !strings.Contains(err.Error(), "unit,value") {
		t.Errorf("error should name the form, got: %v", err)
	}
}

func TestGovernanceRunTimeSendsThePeriod(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, runTimeGovernanceBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "governance", "run-time", "--api", "api-1", "--period", "day,30"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "filter%5Btime_period%5D=day%2C30") {
		t.Errorf("query %q missing the period", gotQuery)
	}
}

// An API that has never been scored comes back as a zero rather than an error,
// the same as design-time.
func TestGovernanceRunTimeExplainsTheEmptyReport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"message":"ok","data":{"id":"api-1","type":"RuntimeGovernance","attributes":{
		  "overall_governance_score":0,"overall_governance_grade":"F","last_check_done_at":null,"categories":[]}}}`)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "governance", "run-time", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "No run-time governance") {
		t.Errorf("expected the empty state to be explained, got:\n%s", stdout)
	}
	if strings.Contains(stdout, "Grade") {
		t.Errorf("an unscored API should not be rendered as a grade:\n%s", stdout)
	}
}

// Governance is a group of two peer reports, not a mode of another command.
func TestGovernanceRequiresAReportKind(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("no request should be made for the bare group")
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "governance")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"design-time", "run-time"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("group help should list %q:\n%s", want, stdout)
		}
	}
}
