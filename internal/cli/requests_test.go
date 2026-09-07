package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// requestListBody mirrors a real list response closely enough to matter: it
// carries ip_address and external_user_id, which the live API returns for every
// logged request.
const requestListBody = `{
  "message": "ok",
  "data": [
    {
      "id": "req-1",
      "type": "Request",
      "attributes": {
        "path": "/v1/invoices",
        "http_code": 201,
        "method": "POST",
        "device": "desktop",
        "source": "laravel",
        "threat_level": null,
        "has_auth": true,
        "location": "Zagreb, HR",
        "ip_address": "198.51.100.7",
        "external_user_id": "user-9001",
        "formatted_load_time": {"is_good": true, "unit": "milliseconds", "value": 142.4},
        "formatted_response_size": {"is_good": true, "unit": "kilobytes", "value": 1.2},
        "created_at": null
      }
    }
  ],
  "meta": {"pagination": {"total": 1, "count": 1, "per_page": 20, "current_page": 1, "total_pages": 1}},
  "links": {"first": "f", "last": "l", "prev": null, "next": null}
}`

// A request log is the one place the CLI could print end-user PII onto a shared
// screen, so the table is built from an explicit column list.
func TestRequestsListTableOmitsPII(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, requestListBody)
	}))
	defer srv.Close()

	stdout, stderr, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1")
	if err != nil {
		t.Fatalf("requests list: %v (stderr: %s)", err, stderr)
	}
	if !strings.Contains(stdout, "/v1/invoices") {
		t.Errorf("table is missing the request path:\n%s", stdout)
	}
	for _, secret := range []string{"198.51.100.7", "user-9001"} {
		if strings.Contains(stdout, secret) || strings.Contains(stderr, secret) {
			t.Fatalf("%s leaked into rendered output:\n%s\n%s", secret, stdout, stderr)
		}
	}
}

func TestRequestsListTableFormatsColumns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, requestListBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	// Load time and size arrive pre-formatted and are rendered as-is; a null
	// created_at means the timestamp is missing, not a zero date.
	for _, want := range []string{"POST", "201", "142.4ms", "1.2 KB", "never"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("table missing %q:\n%s", want, stdout)
		}
	}
}

// --output json is the raw response by definition, so the fields the table
// omits stay reachable there.
func TestRequestsListJSONKeepsFullBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, requestListBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Data []struct {
			ID         string          `json:"id"`
			Attributes json.RawMessage `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, stdout)
	}
	if len(payload.Data) != 1 || payload.Data[0].ID != "req-1" {
		t.Fatalf("unexpected JSON payload: %s", stdout)
	}
	if !strings.Contains(string(payload.Data[0].Attributes), "198.51.100.7") {
		t.Error("json output should preserve the response verbatim, including ip_address")
	}
}

func TestRequestsListWithAPIUsesAPIRouteAndSendsFilters(t *testing.T) {
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		fmt.Fprint(w, requestListBody)
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "requests", "list",
		"--api", "api-1", "--method", "POST", "--status", "500", "--period", "hour,24", "--sort", "-latency")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/workspaces/ws-1/apis/api-1/requests" {
		t.Errorf("path = %q, want the per-API requests route", gotPath)
	}
	for _, want := range []string{
		"filter%5Bmethod%5D=POST",
		"filter%5Bhttp_codes%5D=500",
		"filter%5Btime_period%5D=hour%2C24",
		"sort=-load_time",
	} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q missing %q", gotQuery, want)
		}
	}
}

// The server registers these filters as "http_codes" and "endpoints", while
// api/openapi.json documents them as "http_code" and "endpoint_id". An
// unrecognised filter is ignored rather than rejected, so the singular names
// would return an unfiltered list that looks filtered.
func TestRequestsListUsesTheFilterNamesTheServerRegisters(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, requestListBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1", "--status", "4xx", "--endpoint", "ep-1"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"filter%5Bhttp_codes%5D=4xx", "filter%5Bendpoints%5D=ep-1"} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q missing %q", gotQuery, want)
		}
	}
	for _, unwanted := range []string{"filter%5Bhttp_code%5D=", "filter%5Bendpoint_id%5D="} {
		if strings.Contains(gotQuery, unwanted) {
			t.Errorf("query %q uses %q, which the server does not register", gotQuery, unwanted)
		}
	}
}

// The endpoint discards a search term under three characters rather than
// rejecting it, which would return every request as if it matched.
func TestRequestsListRejectsShortSearch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent for a search term the API would discard")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1", "--search", "ab")
	if err == nil {
		t.Fatal("expected an error for a search term below the server's minimum length")
	}
	if !strings.Contains(err.Error(), "3 characters") {
		t.Errorf("error should name the minimum length, got: %v", err)
	}
}

// The requests endpoint accepts different sort fields from the APIs endpoint.
// An APIs-only name must not be silently forwarded to the server.
func TestRequestsListRejectsAPIOnlySort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent for an invalid sort")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1", "--sort", "score")
	if err == nil {
		t.Fatal("expected an error for a sort the requests endpoint does not accept")
	}
	if !strings.Contains(err.Error(), "threat") {
		t.Errorf("error should list the requests sorts, got: %v", err)
	}
}

func TestRequestsListEmptyWorkspace(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[],"meta":{"pagination":{"total":0,"count":0,"per_page":20,"current_page":1,"total_pages":1}}}`)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "No requests found") {
		t.Errorf("expected an empty-state message, got:\n%s", stdout)
	}
}

func TestRequestsListWarnsWhenLimitExceedsServerCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, requestListBody)
	}))
	defer srv.Close()

	_, stderr, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1", "--limit", "500")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "100") || !strings.Contains(stderr, "--all") {
		t.Errorf("expected a note about the 100-result cap and --all, got: %q", stderr)
	}
}

// Neither requests endpoint declares a default sort, so the CLI asks for
// newest-first rather than letting the paginator's keyset decide the order.
func TestRequestsListDefaultsToNewestFirst(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, requestListBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "sort=-created_at") {
		t.Errorf("query %q should default to sort=-created_at", gotQuery)
	}
}

// An unknown method raises a server-side error whose message does not list the
// alternatives, so it is caught before the request instead.
func TestRequestsListRejectsUnknownMethod(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent for an invalid method")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1", "--method", "FETCH")
	if err == nil {
		t.Fatal("expected an error for an unknown HTTP method")
	}
	if !strings.Contains(err.Error(), "PATCH") {
		t.Errorf("error should list the valid methods, got: %v", err)
	}
}

// The API's query parser splits a comma-separated filter into a list, so a
// method filter may name several. They are upper-cased to match the enum.
func TestRequestsListNormalisesMethodList(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, requestListBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1", "--method", "get, post"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "filter%5Bmethod%5D=GET%2CPOST") {
		t.Errorf("query %q should carry the normalised method list", gotQuery)
	}
}

// Requests are only exposed per API, so the command cannot guess a scope. The
// error names where to get an id rather than just reporting a missing flag.
func TestRequestsListRequiresAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent without --api")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "requests", "list")
	if err == nil {
		t.Fatal("expected an error when --api is omitted")
	}
	if !strings.Contains(err.Error(), "treblle apis list") {
		t.Errorf("error should name the fix, got: %v", err)
	}
}

// requestBody mirrors the single-request response, which carries the captured
// headers and bodies alongside the record's own fields.
const requestBody = `{
  "message": "ok",
  "data": {
    "id": "req-1",
    "type": "Request",
    "attributes": {
      "path": "/v1/invoices",
      "endpoint_path": "/v1/invoices",
      "http_code": 201,
      "method": "Post",
      "device": "desktop",
      "source": "laravel",
      "threat_level": "None",
      "has_auth": true,
      "location": "Zagreb, HR",
      "ip_address": "198.51.100.7",
      "app_name": "billing-web",
      "request_url": "https://api.example.com/v1/invoices",
      "formatted_load_time": {"is_good": true, "unit": "milliseconds", "value": 1840},
      "formatted_response_size": {"is_good": true, "unit": "kilobytes", "value": 2048},
      "created_at": null,
      "external_user_id": "user-9001",
      "external_tag_id": "trace-77",
      "request_data": {"card": "4111111111111111"},
      "request": {"headers": {"Authorization": "Bearer SUPERSECRETTOKEN"}},
      "response": {"body": "{}"},
      "log_file": "logs/req-1.json"
    }
  }
}`

func TestRequestsGetRendersDetail(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, requestBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "requests", "get", "req-1", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/workspaces/ws-1/apis/api-1/requests/req-1" {
		t.Errorf("path = %q, want the single-request route", gotPath)
	}
	// The user named this record, so its origin is the point of the view.
	for _, want := range []string{"POST", "/v1/invoices", "201", "1.84s", "2 MB", "198.51.100.7", "user-9001", "trace-77"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("detail view missing %q:\n%s", want, stdout)
		}
	}
}

// The captured traffic routinely carries Authorization headers and request
// bodies, so the detail view leaves it to --output json.
func TestRequestsGetOmitsCapturedTraffic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, requestBody)
	}))
	defer srv.Close()

	stdout, stderr, err := runCLI(t, srv.URL, "requests", "get", "req-1", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"SUPERSECRETTOKEN", "4111111111111111", "logs/req-1.json"} {
		if strings.Contains(stdout, secret) || strings.Contains(stderr, secret) {
			t.Fatalf("%s leaked into the detail view:\n%s\n%s", secret, stdout, stderr)
		}
	}
}

func TestRequestsGetJSONKeepsFullBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, requestBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "requests", "get", "req-1", "--api", "api-1", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Data struct {
			ID         string          `json:"id"`
			Attributes json.RawMessage `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, stdout)
	}
	if payload.Data.ID != "req-1" {
		t.Fatalf("unexpected JSON payload: %s", stdout)
	}
	if !strings.Contains(string(payload.Data.Attributes), "SUPERSECRETTOKEN") {
		t.Error("json output should preserve the response verbatim, including the captured headers")
	}
}

func TestRequestsGetRequiresAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent without --api")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "requests", "get", "req-1")
	if err == nil {
		t.Fatal("expected an error when --api is omitted")
	}
	if !strings.Contains(err.Error(), "treblle apis list") {
		t.Errorf("error should name the fix, got: %v", err)
	}
}

// TimePeriodFilter returns the query untouched for a period it cannot parse, so
// a malformed window would return every request as if it had been filtered.
func TestRequestsListRejectsMalformedPeriod(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent for a period the API would discard")
	}))
	defer srv.Close()

	for _, bad := range []string{"hour", "hours,24", "hour,day", "hour,24,7"} {
		_, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1", "--period", bad)
		if err == nil {
			t.Errorf("expected an error for period %q", bad)
			continue
		}
		if !strings.Contains(err.Error(), "unit,value") {
			t.Errorf("error for %q should name the form, got: %v", bad, err)
		}
	}
}

func TestRequestsListAcceptsAWellFormedPeriod(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, requestListBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "api-1", "--period", "week,2"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "filter%5Btime_period%5D=week%2C2") {
		t.Errorf("query %q missing the period", gotQuery)
	}
}
