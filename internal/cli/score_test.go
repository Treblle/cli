package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// scoreBody carries a passing and a failing test, and the findings the API
// attaches only to the failing one.
const scoreBody = `{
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

func TestScoreDesignTimeRendersSummaryAndCategories(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, scoreBody)
	}))
	defer srv.Close()

	stdout, stderr, err := runCLI(t, srv.URL, "score", "design-time", "--api", "api-1")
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

func TestScoreDesignTimeTestsListsFindings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, scoreBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "score", "design-time", "--api", "api-1", "--tests")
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
func TestScoreDesignTimeExplainsTheMissingSpecification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"message":"ok","data":{"id":"api-1","type":"DesignTimeGovernance","attributes":{
		  "overall_governance_score":0,"overall_governance_grade":"F","spec_version":null,
		  "spec_uploaded_at":null,"categories":[]}}}`)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "score", "design-time", "--api", "api-1")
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

func TestScoreDesignTimeSendsTheSpecVersionFilter(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, scoreBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "score", "design-time", "--api", "api-1", "--spec-version", "1.2.0"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "filter%5Bspec_version%5D=1.2.0") {
		t.Errorf("query %q missing the spec version", gotQuery)
	}
}

func TestScoreDesignTimeJSONKeepsFullBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, scoreBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "score", "design-time", "--api", "api-1", "-o", "json")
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
func TestScoreDesignTimeStatesThatEverythingPassed(t *testing.T) {
	body := `{"message":"ok","data":{"id":"api-1","type":"DesignTimeGovernance","attributes":{
	  "overall_governance_score":100,"overall_governance_grade":"A","spec_version":"2",
	  "spec_uploaded_at":null,"categories":[{"title":"Security","score":100,"grade":"A",
	  "tests":[{"title":"Uses HTTPS","description":"All servers use TLS","status":"Pass"}]}]}}}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	for _, args := range [][]string{
		{"score", "design-time", "--api", "api-1"},
		{"score", "design-time", "--api", "api-1", "--tests"},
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

// The run-time score is the second report, with the same shape but keyed on
// when it last ran rather than on a spec version.
const runTimeScoreBody = `{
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

func TestScoreRunTimeUsesItsOwnRoute(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, runTimeScoreBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "score", "run-time", "--api", "api-1")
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
func TestScoreRunTimeRejectsMalformedPeriod(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent for a period the API would discard")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "score", "run-time", "--api", "api-1", "--period", "days,7")
	if err == nil {
		t.Fatal("expected an error for a malformed period")
	}
	if !strings.Contains(err.Error(), "unit,value") {
		t.Errorf("error should name the form, got: %v", err)
	}
}

func TestScoreRunTimeSendsThePeriod(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, runTimeScoreBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "score", "run-time", "--api", "api-1", "--period", "day,30"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "filter%5Btime_period%5D=day%2C30") {
		t.Errorf("query %q missing the period", gotQuery)
	}
}

// An API that has never been scored comes back as a zero rather than an error,
// the same as design-time.
func TestScoreRunTimeExplainsTheEmptyReport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"message":"ok","data":{"id":"api-1","type":"RuntimeGovernance","attributes":{
		  "overall_governance_score":0,"overall_governance_grade":"F","last_check_done_at":null,"categories":[]}}}`)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "score", "run-time", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "No run-time score") {
		t.Errorf("expected the empty state to be explained, got:\n%s", stdout)
	}
	if strings.Contains(stdout, "Grade") {
		t.Errorf("an unscored API should not be rendered as a grade:\n%s", stdout)
	}
}

// Score is a group of two peer reports, not a mode of another command.
func TestScoreRequiresAReportKind(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("no request should be made for the bare group")
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "score")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"design-time", "run-time"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("group help should list %q:\n%s", want, stdout)
		}
	}
}

// The fixtures score 72.5 (design-time) and 81 (run-time).

func TestScoreFailUnderExitsTwoBelowTheThreshold(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, scoreBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "score", "design-time", "--api", "api-1", "--fail-under", "80")
	if err == nil {
		t.Fatal("a score of 72.5 should not meet a threshold of 80")
	}
	if got := exitCode(err); got != exitVerdict {
		t.Errorf("exit code = %d, want %d - a low score is a verdict, not a fault", got, exitVerdict)
	}
	if !strings.Contains(err.Error(), "72.5") || !strings.Contains(err.Error(), "80") {
		t.Errorf("error should name both the score and the threshold, got: %v", err)
	}
	// The numbers behind the verdict are what makes the failure actionable, so
	// the report is still printed in full.
	if !strings.Contains(stdout, "Security") {
		t.Errorf("a failing gate should still print the report:\n%s", stdout)
	}
}

func TestScoreFailUnderPassesAtOrAboveTheThreshold(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, scoreBody)
	}))
	defer srv.Close()

	// The boundary is the decision --fail-under names: "under", so a score
	// exactly on the threshold passes.
	for _, threshold := range []string{"70", "72.5"} {
		stdout, _, err := runCLI(t, srv.URL, "score", "design-time", "--api", "api-1", "--fail-under", threshold)
		if err != nil {
			t.Fatalf("--fail-under %s should pass a score of 72.5: %v", threshold, err)
		}
		if !strings.Contains(stdout, "meets the required") {
			t.Errorf("a met threshold should be stated in the log:\n%s", stdout)
		}
	}
}

// Without the flag the reports are unchanged: nothing fails, and no verdict
// line appears in output a human is reading.
func TestScoreWithoutFailUnderNeverFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, scoreBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "score", "design-time", "--api", "api-1")
	if err != nil {
		t.Fatalf("a report read without a threshold should not fail: %v", err)
	}
	if strings.Contains(stdout, "meets the required") {
		t.Errorf("no threshold was set, so none should be reported:\n%s", stdout)
	}
}

// The case the gate exists for: an API with no specification scores zero and is
// answered with an empty report, so a gate that ignored it would pass silently
// in exactly the situation a pipeline wants to catch.
func TestScoreFailUnderFailsAnUnscoredAPI(t *testing.T) {
	for _, tc := range []struct {
		name, kind, body, want string
	}{
		{
			name: "design-time",
			kind: "design-time",
			body: `{"message":"ok","data":{"id":"api-1","type":"DesignTimeGovernance","attributes":{
			  "overall_governance_score":0,"overall_governance_grade":"F","spec_version":null,
			  "spec_uploaded_at":null,"categories":[]}}}`,
			want: "no specification has been uploaded",
		},
		{
			name: "run-time",
			kind: "run-time",
			body: `{"message":"ok","data":{"id":"api-1","type":"RuntimeGovernance","attributes":{
			  "overall_governance_score":0,"overall_governance_grade":"F","last_check_done_at":null,"categories":[]}}}`,
			want: "no run-time score has been recorded",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()

			// Zero is the weakest threshold there is, and an unscored API must
			// still fail it: there is no score to compare, not a score of nought.
			_, _, err := runCLI(t, srv.URL, "score", tc.kind, "--api", "api-1", "--fail-under", "0")
			if err == nil {
				t.Fatal("an unscored API should not pass a score gate")
			}
			if got := exitCode(err); got != exitVerdict {
				t.Errorf("exit code = %d, want %d", got, exitVerdict)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error should explain why there is nothing to score, got: %v", err)
			}
		})
	}
}

// A pipeline reading the report with jq needs stdout to stay parseable whether
// or not the gate failed.
func TestScoreFailUnderKeepsJSONOnStdout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, scoreBody)
	}))
	defer srv.Close()

	for _, tc := range []struct {
		threshold string
		wantFail  bool
	}{
		{"80", true},
		{"70", false},
	} {
		stdout, _, err := runCLI(t, srv.URL,
			"score", "design-time", "--api", "api-1", "-o", "json", "--fail-under", tc.threshold)
		if gotFail := err != nil; gotFail != tc.wantFail {
			t.Fatalf("--fail-under %s: failed = %v, want %v (%v)", tc.threshold, gotFail, tc.wantFail, err)
		}
		var payload map[string]any
		if jsonErr := json.Unmarshal([]byte(stdout), &payload); jsonErr != nil {
			t.Errorf("--fail-under %s left stdout unparseable: %v\n%s", tc.threshold, jsonErr, stdout)
		}
	}
}

// A threshold outside 0-100 is a mistake in the pipeline, not a verdict about
// the API, so it exits 1 and never reaches the API.
func TestScoreFailUnderRejectsAnImpossibleThreshold(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("no request should be made for a threshold that cannot be met")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "score", "design-time", "--api", "api-1", "--fail-under", "101")
	if err == nil {
		t.Fatal("expected an error for a threshold above 100")
	}
	if got := exitCode(err); got != exitFailure {
		t.Errorf("exit code = %d, want %d - a bad flag is a fault, not a verdict", got, exitFailure)
	}
	if !strings.Contains(err.Error(), "between 0 and 100") {
		t.Errorf("error should name the range, got: %v", err)
	}
}

func TestScoreRunTimeFailUnderGatesOnItsOwnScore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, runTimeScoreBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "score", "run-time", "--api", "api-1", "--fail-under", "80"); err != nil {
		t.Fatalf("a score of 81 should meet a threshold of 80: %v", err)
	}

	_, _, err := runCLI(t, srv.URL, "score", "run-time", "--api", "api-1", "--fail-under", "90")
	if err == nil {
		t.Fatal("a score of 81 should not meet a threshold of 90")
	}
	if got := exitCode(err); got != exitVerdict {
		t.Errorf("exit code = %d, want %d", got, exitVerdict)
	}
}

// "governance" was the group's name up to v1.2.0. Pipelines written against it
// keep working, but help only offers "score".
func TestLegacyGovernanceNameStillWorks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, scoreBody)
	}))
	defer srv.Close()

	for _, name := range []string{"governance", "gov"} {
		stdout, _, err := runCLI(t, srv.URL, name, "design-time", "--api", "api-1")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(stdout, "72.5%") {
			t.Errorf("%s: expected the report, got:\n%s", name, stdout)
		}
	}

	help, _, err := runCLI(t, srv.URL, "--help")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(help, "governance") {
		t.Errorf("help should only offer score:\n%s", help)
	}
}
