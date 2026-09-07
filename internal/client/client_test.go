package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestGetListDecodesEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("Accept"); got != "application/vnd.api+json" {
			t.Errorf("Accept = %q", got)
		}
		fmt.Fprint(w, `{
		  "message": "ok",
		  "data": [{"id":"api-1","type":"Api","attributes":{"name":"Billing","sdk":"Laravel","total_requests":1234}}],
		  "meta": {"pagination":{"total":1,"count":1,"per_page":20,"current_page":1,"total_pages":1}},
		  "links": {"first":"a","last":"a","prev":null,"next":null}
		}`)
	}))
	defer srv.Close()

	res, err := GetList[API](context.Background(), New(srv.URL, "tok"), "workspaces/w/apis", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Data) != 1 {
		t.Fatalf("got %d records, want 1", len(res.Data))
	}
	if res.Data[0].ID != "api-1" || res.Data[0].Attributes.Name != "Billing" {
		t.Fatalf("decoded wrongly: %+v", res.Data[0])
	}
	if res.Meta.Pagination.Total != 1 {
		t.Errorf("pagination.total = %d, want 1", res.Meta.Pagination.Total)
	}
}

func TestGetAllPagesWalksEveryPage(t *testing.T) {
	const totalPages = 3
	var seen []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page == 0 {
			page = 1
		}
		seen = append(seen, r.URL.Query().Get("page"))
		fmt.Fprintf(w, `{"data":[{"id":"api-%d","type":"Api","attributes":{}}],
			"meta":{"pagination":{"total":3,"count":1,"per_page":1,"current_page":%d,"total_pages":%d}}}`,
			page, page, totalPages)
	}))
	defer srv.Close()

	items, err := GetAllPages[json.RawMessage](context.Background(), New(srv.URL, "tok"), "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != totalPages {
		t.Fatalf("got %d items across pages, want %d", len(items), totalPages)
	}
	if strings.Join(seen, ",") != "1,2,3" {
		t.Fatalf("requested pages %v, want 1,2,3", seen)
	}
}

// A malformed or missing meta block must not spin forever re-fetching page 1.
func TestGetAllPagesStopsWithoutPaginationMeta(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls > 5 {
			t.Fatal("GetAllPages did not terminate without pagination meta")
		}
		fmt.Fprint(w, `{"data":[{"id":"a","type":"Api","attributes":{}}]}`)
	}))
	defer srv.Close()

	items, err := GetAllPages[json.RawMessage](context.Background(), New(srv.URL, "tok"), "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(items) != 1 {
		t.Fatalf("calls=%d items=%d, want 1 and 1", calls, len(items))
	}
}

func TestGetAllPagesPreservesCallerQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("filter[search]"); got != "billing" {
			t.Errorf("filter[search] = %q, want billing", got)
		}
		fmt.Fprint(w, `{"data":[],"meta":{"pagination":{"total":0,"count":0,"per_page":20,"current_page":1,"total_pages":1}}}`)
	}))
	defer srv.Close()

	q := url.Values{}
	q.Set("filter[search]", "billing")
	if _, err := GetAllPages[json.RawMessage](context.Background(), New(srv.URL, "tok"), "x", q); err != nil {
		t.Fatal(err)
	}
}

func TestAPIErrorParsesProblemBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"message":"You are not authenticated.","error":{"title":"UNAUTHORIZED","detail":"Generate an access token."}}`)
	}))
	defer srv.Close()

	_, err := GetList[API](context.Background(), New(srv.URL, "bad"), "x", nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("got %T, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusUnauthorized {
		t.Errorf("StatusCode = %d", apiErr.StatusCode)
	}
	if apiErr.Message != "You are not authenticated." {
		t.Errorf("Message = %q", apiErr.Message)
	}
	// The message must tell the user what to run, not merely what failed.
	if !strings.Contains(apiErr.Error(), "treblle auth login") {
		t.Errorf("401 message lacks the recovery command:\n%s", apiErr.Error())
	}
}

// A 403 is the symptom of a token scoped to the wrong app, and nothing in the
// response says so, so the CLI has to.
func TestForbiddenMentionsAppScope(t *testing.T) {
	e := &APIError{StatusCode: http.StatusForbidden, Message: "Forbidden access."}
	if !strings.Contains(e.Error(), "platform") {
		t.Errorf("403 message should mention the required app scope:\n%s", e.Error())
	}
}

// Every route 404-ing is far more likely to be a wrong base path than a missing
// record, so the error offers the other prefix.
func TestNotFoundSuggestsAlternateBasePath(t *testing.T) {
	e := &APIError{StatusCode: http.StatusNotFound, BaseURL: "https://api.treblle.com/v1"}
	msg := e.Error()
	if !strings.Contains(msg, "https://api.treblle.com/api/v1") {
		t.Errorf("404 message should suggest the /api/v1 base:\n%s", msg)
	}

	e = &APIError{StatusCode: http.StatusNotFound, BaseURL: "https://api.treblle.com/api/v1"}
	if !strings.Contains(e.Error(), "https://api.treblle.com/v1") {
		t.Errorf("404 message should suggest the /v1 base:\n%s", e.Error())
	}
}

func TestRateLimitMessage(t *testing.T) {
	e := &APIError{StatusCode: http.StatusTooManyRequests}
	if !strings.Contains(e.Error(), "Rate limit") {
		t.Errorf("429 message: %s", e.Error())
	}
}

// The client timeout spans sending the body, so an upload at the API's 15MB
// ceiling would trip the read deadline mid-transfer. Uploads get their own.
func TestUploadTimeoutIsLongerThanARead(t *testing.T) {
	if uploadTimeout <= requestTimeout {
		t.Errorf("uploadTimeout (%s) must exceed requestTimeout (%s)", uploadTimeout, requestTimeout)
	}
}
