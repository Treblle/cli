package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// pagedServer serves `total` records in pages, honouring page and limit, and
// records the limit of every request.
func pagedServer(t *testing.T, total int, limits *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		*limits = append(*limits, q.Get("limit"))
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit == 0 {
			limit = 10
		}
		page, _ := strconv.Atoi(q.Get("page"))
		if page == 0 {
			page = 1
		}
		var items []string
		for i := (page - 1) * limit; i < page*limit && i < total; i++ {
			items = append(items, fmt.Sprintf(
				`{"id":"api-%d","type":"Api","attributes":{"name":"API <%d>","api_key":"K"},"relationships":{"owner":{"id":"u"}}}`, i, i))
		}
		fmt.Fprintf(w, `{"data":[%s],"meta":{"pagination":{"total":%d,"per_page":%d,"current_page":%d,"total_pages":%d}}}`,
			strings.Join(items, ","), total, limit, page, (total+limit-1)/limit)
	}))
}

// Walking every page at the server's default size costs several times the
// round trips for the same rows.
func TestAllRequestsTheLargestPage(t *testing.T) {
	var limits []string
	srv := pagedServer(t, 250, &limits)
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "apis", "list", "--all")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(limits, ",") != "100,100,100" {
		t.Errorf("limits requested = %v, want three pages of 100", limits)
	}
	if !strings.Contains(stdout, "api-0") || !strings.Contains(stdout, "api-249") {
		t.Error("table is missing rows from the first or last page")
	}
}

// --all writes JSON page by page rather than encoding one value, so the
// hand-assembled document has to be valid, complete and lossless.
func TestAllStreamsValidJSON(t *testing.T) {
	var limits []string
	srv := pagedServer(t, 250, &limits)
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "apis", "list", "--all", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Data []struct {
			ID            string          `json:"id"`
			Attributes    json.RawMessage `json:"attributes"`
			Relationships json.RawMessage `json:"relationships"`
		} `json:"data"`
		Meta struct {
			Pagination struct {
				Total      int `json:"total"`
				TotalPages int `json:"total_pages"`
			} `json:"pagination"`
		} `json:"meta"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("not valid JSON: %v", err)
	}
	if len(payload.Data) != 250 || payload.Meta.Pagination.Total != 250 || payload.Meta.Pagination.TotalPages != 1 {
		t.Errorf("got %d records, meta %+v", len(payload.Data), payload.Meta.Pagination)
	}
	if payload.Data[249].ID != "api-249" || len(payload.Data[0].Relationships) == 0 {
		t.Error("records are out of order or lost a member the CLI does not model")
	}
	// Not HTML-escaped, the same as single-page output.
	if !strings.Contains(stdout, `"API <0>"`) {
		t.Error("attributes were re-escaped")
	}
}

func TestAllWithNoResultsIsStillValidJSON(t *testing.T) {
	var limits []string
	srv := pagedServer(t, 0, &limits)
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "apis", "list", "--all", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, stdout)
	}
	if payload.Data == nil || len(payload.Data) != 0 {
		t.Errorf("data should be an empty array:\n%s", stdout)
	}
}

func TestSinglePageJSONKeepsUnmodelledMembers(t *testing.T) {
	var limits []string
	srv := pagedServer(t, 2, &limits)
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "apis", "list", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, `"relationships"`) {
		t.Errorf("json output dropped a member of the record:\n%s", stdout)
	}
}

func TestNegativeLimitIsRejected(t *testing.T) {
	var limits []string
	srv := pagedServer(t, 2, &limits)
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "apis", "list", "--limit", "-5"); err == nil {
		t.Error("--limit -5 should be an error, not silently ignored")
	}
	if len(limits) != 0 {
		t.Error("no request should have been made")
	}
}

// A period the filter cannot parse is discarded server-side, returning an
// unfiltered list that looks filtered. Valid-but-untidy input is normalised;
// the rest is refused.
func TestTimePeriodIsNormalisedOrRefused(t *testing.T) {
	for in, want := range map[string]string{
		"day,7":      "day,7",
		"Day, 7":     "day,7",
		" HOUR ,24 ": "hour,24",
		"week,1.5":   "week,1.5",
	} {
		got, err := normaliseTimePeriod(in)
		if err != nil || got != want {
			t.Errorf("normaliseTimePeriod(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"day", "day,", "day,nan", "day,inf", "day,-1", "day,0", "day,1e3", "day,0x10", "year,1", "day,7,1"} {
		if got, err := normaliseTimePeriod(bad); err == nil {
			t.Errorf("normaliseTimePeriod(%q) = %q, want an error", bad, got)
		}
	}

	var gotPeriod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPeriod = r.URL.Query().Get("filter[time_period]")
		fmt.Fprint(w, `{"data":[]}`)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "a", "--period", "Day, 7"); err != nil {
		t.Fatal(err)
	}
	if gotPeriod != "day,7" {
		t.Errorf("requests sent period %q, want day,7", gotPeriod)
	}
	if _, _, err := runCLI(t, srv.URL, "endpoints", "list", "--api", "a", "--period", "Day, 7"); err != nil {
		t.Fatal(err)
	}
	if gotPeriod != "day,7" {
		t.Errorf("endpoints sent period %q, want day,7", gotPeriod)
	}
}

// A request path is written by whoever called the customer's API.
func TestRequestTableStripsEscapeSequences(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"r1","type":"Request","attributes":{"path":"/a\u001b]0;PWNED\u0007\u001b[2J","method":"Get","http_code":200}}]}`)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "requests", "list", "--api", "a")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout, "\x1b]0;") || strings.Contains(stdout, "\x1b[2J") || strings.Contains(stdout, "\x07") {
		t.Errorf("escape sequence reached the terminal: %q", stdout)
	}
}

func TestIDsCannotRedirectTheRequest(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		fmt.Fprint(w, `{"data":{"id":"a","type":"Api","attributes":{}}}`)
	}))
	defer srv.Close()

	if _, _, err := runCLI(t, srv.URL, "apis", "get", "x/../../me?limit=1#f"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(gotPath, "/workspaces/ws-1/apis/x%2F") || strings.Contains(gotPath, "/me") {
		t.Errorf("request went to %q", gotPath)
	}
	if _, _, err := runCLI(t, srv.URL, "apis", "get", ".."); err == nil {
		t.Error(`an id of ".." should be refused`)
	}
}

// `auth status` answers "can this profile make calls?", and a script needs
// that answer as an exit code.
func TestAuthStatusFailsForAnUnusableToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"message":"You are not authenticated."}`)
	}))
	defer srv.Close()

	_, _, err := runCLI(t, srv.URL, "auth", "status")
	if err == nil || !strings.Contains(err.Error(), "token is not usable") {
		t.Errorf("got %v, want a token-not-usable error", err)
	}
}

// No answer from the API says nothing about the token, and must not send the
// user off to replace a working one.
func TestAuthStatusDistinguishesAnUnreachableAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	_, _, err := runCLI(t, url, "auth", "status")
	if err == nil || !strings.Contains(err.Error(), "could not check the token") || strings.Contains(err.Error(), "not usable") {
		t.Errorf("got %v, want an unreachable-API error", err)
	}
}

func TestAuthStatusSucceedsForAGoodToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"id":"u","type":"User","attributes":{"first_name":"Ada","last_name":"L","email":"ada@example.com","app_name":"platform","token_expires_at":null}}}`)
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, srv.URL, "auth", "status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "Ada L <ada@example.com>") || !strings.Contains(stdout, "never expires") {
		t.Errorf("unexpected status output:\n%s", stdout)
	}
}
