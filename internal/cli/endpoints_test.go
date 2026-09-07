package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Treblle/cli/internal/client"
)

// endpointListBody mirrors a real response: formatted_average_load_time is an
// object rather than a string, and graph_data is the kilobyte-scale series the
// table must not try to render.
const endpointListBody = `{
  "message": "ok",
  "data": [
    {
      "id": "ep-1",
      "type": "Endpoint",
      "attributes": {
        "path": "/v1/invoices/{id}",
        "method": "Get",
        "description": "Fetch one invoice",
        "alias": "Show invoice",
        "number_of_requests": 48210,
        "number_of_requests_percentage": 12.5,
        "formatted_average_load_time": {"is_good": true, "unit": "milliseconds", "value": 142.4},
        "average_load_time_percentage": -3,
        "is_muted": false,
        "include_in_docs": true,
        "is_zombie": false,
        "graph_data": [1, 2, 3],
        "request_schema": {"big": "blob"},
        "updated_at": null
      }
    }
  ],
  "meta": {"pagination": {"total": 1, "count": 1, "per_page": 20, "current_page": 1, "total_pages": 1}},
  "links": {"first": "f", "last": "l", "prev": null, "next": null}
}`

const endpointBody = `{
  "message": "ok",
  "data": {
    "id": "ep-1",
    "type": "Endpoint",
    "attributes": {
      "api_name": "Billing API",
      "path": "/v1/invoices/{id}",
      "method": "Get",
      "description": "Fetch one invoice",
      "alias": "Show invoice",
      "number_of_requests": 48210,
      "number_of_requests_percentage": 1900,
      "formatted_average_load_time": {"is_good": true, "unit": "milliseconds", "value": 142.4},
      "average_load_time_percentage": -3,
      "is_muted": false,
      "include_in_docs": true,
      "is_zombie": false,
      "graph_data": [1, 2, 3],
      "updated_at": null
    }
  }
}`

func TestEndpointsListTableFormatsColumns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, endpointListBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "endpoints", "list", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	// The count is a float in the response but a count to a reader; the load
	// time is an object that has to be assembled from its value and unit.
	for _, want := range []string{"GET", "/v1/invoices/{id}", "48.2K", "142.4ms", "yes"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("table missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "graph_data") || strings.Contains(stdout, "big") {
		t.Errorf("table should not render the bulk fields:\n%s", stdout)
	}
}

func TestEndpointsListUsesTheAPIRoute(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, endpointListBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "endpoints", "list", "--api", "api-1"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/workspaces/ws-1/apis/api-1/endpoints" {
		t.Errorf("path = %q, want the per-API endpoints route", gotPath)
	}
}

func TestEndpointsListRequiresAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent without --api")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "endpoints", "list")
	if err == nil {
		t.Fatal("expected an error when --api is omitted")
	}
	if !strings.Contains(err.Error(), "treblle apis list") {
		t.Errorf("error should name the fix, got: %v", err)
	}
}

// The endpoints sorts are aliases over computed columns, and differ from both
// the APIs and the requests sets.
func TestEndpointsListSendsTheSortAlias(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, endpointListBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "endpoints", "list", "--api", "api-1", "--sort", "-latency"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "sort=-average_load_time") {
		t.Errorf("query %q should carry the endpoints sort alias", gotQuery)
	}
}

func TestEndpointsListRejectsRequestsOnlySort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent for an invalid sort")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "endpoints", "list", "--api", "api-1", "--sort", "threat")
	if err == nil {
		t.Fatal("expected an error for a sort the endpoints route does not accept")
	}
	if !strings.Contains(err.Error(), "rpm") {
		t.Errorf("error should list the endpoints sorts, got: %v", err)
	}
}

// The controller matches filter[time_period] against a closed set and falls
// back to ninety days for anything else, so an unrecognised window would report
// ninety-day figures while appearing to honour the flag.
func TestEndpointsListRejectsUnknownPeriod(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent for a period the API would ignore")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "endpoints", "list", "--api", "api-1", "--period", "hour,6")
	if err == nil {
		t.Fatal("expected an error for a period outside the recognised set")
	}
	if !strings.Contains(err.Error(), "hour,24") {
		t.Errorf("error should list the valid periods, got: %v", err)
	}
}

func TestEndpointsListAcceptsARecognisedPeriod(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, endpointListBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "endpoints", "list", "--api", "api-1", "--period", "day,7"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "filter%5Btime_period%5D=day%2C7") {
		t.Errorf("query %q missing the period", gotQuery)
	}
}

// An unset boolean flag means "no filter". Sending its false default would
// silently narrow the list to the opposite set.
func TestEndpointsListOmitsUnsetBooleanFilters(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, endpointListBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "endpoints", "list", "--api", "api-1"); err != nil {
		t.Fatal(err)
	}
	for _, unwanted := range []string{"included_in_docs", "has_problems", "is_zombie"} {
		if strings.Contains(gotQuery, unwanted) {
			t.Errorf("query %q should not carry %q when the flag was not given", gotQuery, unwanted)
		}
	}
}

func TestEndpointsListSendsBooleanFiltersWhenGiven(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, endpointListBody)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "endpoints", "list", "--api", "api-1", "--in-docs=false", "--has-problems"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"filter%5Bincluded_in_docs%5D=false", "filter%5Bhas_problems%5D=true"} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q missing %q", gotQuery, want)
		}
	}
}

// The API reads is_zombie=false as no filter at all rather than as "exclude
// zombies", so a negated flag would quietly return every endpoint.
func TestEndpointsListRejectsNegatedZombie(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent for a filter the API ignores")
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "endpoints", "list", "--api", "api-1", "--zombie=false")
	if err == nil {
		t.Fatal("expected an error for --zombie=false")
	}
	if !strings.Contains(err.Error(), "Omit --zombie") {
		t.Errorf("error should name the fix, got: %v", err)
	}
}

func TestEndpointsGetRendersDetail(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, endpointBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "endpoints", "get", "ep-1", "--api", "api-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/workspaces/ws-1/apis/api-1/endpoints/ep-1" {
		t.Errorf("path = %q, want the single-endpoint route", gotPath)
	}
	for _, want := range []string{"Billing API", "/v1/invoices/{id}", "GET", "142.4ms", "48.2K"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("detail view missing %q:\n%s", want, stdout)
		}
	}
	// A period-over-period change is rendered next to the figure it describes.
	// A change is a percentage, not a count, so a whole large value must not
	// pick up Count's K/M abbreviation: 1900% is not "+1.9K%".
	if !strings.Contains(stdout, "+1900%") {
		t.Errorf("detail view should render the change unabbreviated:\n%s", stdout)
	}
	if strings.Contains(stdout, "1.9K%") {
		t.Errorf("percentage change was abbreviated as a count:\n%s", stdout)
	}
}

func TestEndpointsGetJSONKeepsFullBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, endpointBody)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "endpoints", "get", "ep-1", "--api", "api-1", "-o", "json")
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
	if payload.Data.ID != "ep-1" {
		t.Fatalf("unexpected JSON payload: %s", stdout)
	}
	if !strings.Contains(string(payload.Data.Attributes), "graph_data") {
		t.Error("json output should preserve the response verbatim, including graph_data")
	}
}

func TestEndpointsGetRequiresAnID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request should not have been sent without an endpoint id")
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "endpoints", "get", "--api", "api-1"); err == nil {
		t.Fatal("expected an error when no endpoint id is given")
	}
}

// Load times and response sizes arrive as {value, unit}, not as preformatted
// strings, and the API reports milliseconds and kilobytes at any magnitude. A
// large figure steps up a unit rather than being abbreviated as a count.
func TestMeasureTextStepsUpUnits(t *testing.T) {
	cases := []struct {
		in   client.Measure
		want string
	}{
		{client.Measure{Value: 142.4, Unit: "milliseconds"}, "142.4ms"},
		{client.Measure{Value: 1840, Unit: "milliseconds"}, "1.84s"},
		{client.Measure{Value: 1.2, Unit: "kilobytes"}, "1.2 KB"},
		{client.Measure{Value: 2048, Unit: "kilobytes"}, "2 MB"},
		{client.Measure{}, "-"},
	}
	for _, c := range cases {
		if got := measureText(c.in); got != c.want {
			t.Errorf("measureText(%+v) = %q, want %q", c.in, got, c.want)
		}
	}
}
