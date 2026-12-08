package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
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

// fastClient is a client whose retries do not wait.
func fastClient(url string) *Client {
	c := New(url, "tok")
	c.retryBase = time.Millisecond
	return c
}

// A 429 was refused before it was processed, so it is safe to send again, and
// a rate-limit window is exactly what a short wait rides out.
func TestRetriesRateLimitThenSucceeds(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `{"data":[]}`)
	}))
	defer srv.Close()

	if _, err := GetList[API](context.Background(), fastClient(srv.URL), "x", nil); err != nil {
		t.Fatalf("expected the retry to succeed: %v", err)
	}
	if calls != 3 {
		t.Errorf("calls = %d, want 3", calls)
	}
}

func TestRetriesGiveUp(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	_, err := GetList[API](context.Background(), fastClient(srv.URL), "x", nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("got %v, want the 503", err)
	}
	if calls != maxRetries+1 {
		t.Errorf("calls = %d, want %d", calls, maxRetries+1)
	}
}

// A failure that says something about the request itself is not retried.
func TestDoesNotRetryOrdinaryErrors(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusNotFound, http.StatusInternalServerError} {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(status)
		}))
		if _, err := GetList[API](context.Background(), fastClient(srv.URL), "x", nil); err == nil {
			t.Errorf("status %d: expected an error", status)
		}
		srv.Close()
		if calls != 1 {
			t.Errorf("status %d: calls = %d, want 1", status, calls)
		}
	}
}

// A write that met a gateway error may have landed, so it is not repeated; a
// write that was rate-limited was never processed, so it is - with its body.
func TestUploadRetriesOnlyWhenSafe(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadGateway)
	}))
	if _, err := PostFile[json.RawMessage](context.Background(), fastClient(srv.URL), "x", "f", "a.json", []byte(`{}`)); err == nil {
		t.Error("expected the 502")
	}
	srv.Close()
	if calls != 1 {
		t.Errorf("a 502 on an upload was sent %d times, want 1", calls)
	}

	calls = 0
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		file, _, err := r.FormFile("f")
		if err != nil {
			t.Errorf("attempt %d carried no file: %v", calls, err)
		} else {
			file.Close()
		}
		if calls == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `{"data":{"id":"s1","type":"Spec","attributes":{}}}`)
	}))
	defer srv.Close()
	if _, err := PostFile[json.RawMessage](context.Background(), fastClient(srv.URL), "x", "f", "a.json", []byte(`{}`)); err != nil {
		t.Fatalf("expected the rate-limited upload to be retried: %v", err)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2", calls)
	}
}

func TestRetryAfter(t *testing.T) {
	if got := parseRetryAfter("7"); got != 7*time.Second {
		t.Errorf("seconds form = %s", got)
	}
	if got := parseRetryAfter(time.Now().Add(30 * time.Second).UTC().Format(http.TimeFormat)); got <= 0 || got > 30*time.Second {
		t.Errorf("date form = %s", got)
	}
	for _, in := range []string{"", "soon", "-3", "0"} {
		if got := parseRetryAfter(in); got != 0 {
			t.Errorf("parseRetryAfter(%q) = %s, want 0", in, got)
		}
	}

	// A wait longer than the cap is reported, not slept through.
	c := New("https://x.example", "tok")
	req, _ := http.NewRequest(http.MethodGet, "https://x.example/y", nil)
	if _, ok := c.retryWait(req, &APIError{StatusCode: http.StatusTooManyRequests}, maxRetryWait+time.Second, 0); ok {
		t.Error("a Retry-After beyond the cap should not be honoured")
	}
	if wait, ok := c.retryWait(req, &APIError{StatusCode: http.StatusTooManyRequests}, 5*time.Second, 0); !ok || wait != 5*time.Second {
		t.Errorf("Retry-After within the cap: wait=%s ok=%v", wait, ok)
	}
}

// Ids come from flags, arguments and the environment. One must not be able to
// address a different route or smuggle in a query.
func TestPathsEscapeIDs(t *testing.T) {
	got := PathAPIRequest("ws/1", "a b?x=1#f", "r%2F")
	want := "workspaces/ws%2F1/apis/a%20b%3Fx=1%23f/requests/r%252F"
	if got != want {
		t.Errorf("PathAPIRequest = %q, want %q", got, want)
	}

	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath() + "?" + r.URL.RawQuery
		fmt.Fprint(w, `{"data":{"id":"a","type":"Api","attributes":{}}}`)
	}))
	defer srv.Close()

	if _, err := GetSingle[json.RawMessage](context.Background(), New(srv.URL, "tok"), PathAPI("ws", "x/../../me?limit=1"), nil); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/workspaces/ws/apis/x%2F..%2F..%2Fme%3Flimit=1?" {
		t.Errorf("request went to %q", gotPath)
	}
}

func TestRejectsEmptyAndDotSegments(t *testing.T) {
	c := New("https://x.example", "tok")
	for _, path := range []string{PathAPI("ws", ""), PathAPI("ws", ".."), PathAPI(".", "a"), PathAPISpec("ws", "a", "")} {
		if _, err := c.newRequest(context.Background(), http.MethodGet, path, nil, nil, ""); err == nil {
			t.Errorf("path %q should have been rejected", path)
		}
	}
	if _, err := c.newRequest(context.Background(), http.MethodGet, PathAPI("ws", "a.b"), nil, nil, ""); err != nil {
		t.Errorf("an id containing a dot is fine: %v", err)
	}
}

func TestAPIErrorListsFieldErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		fmt.Fprint(w, `{"message":"The given data was invalid.","errors":{"openapi_spec":["Version already exists.","Too large."]}}`)
	}))
	defer srv.Close()

	_, err := GetList[API](context.Background(), New(srv.URL, "tok"), "x", nil)
	if err == nil || !strings.Contains(err.Error(), "openapi_spec: Version already exists.; Too large.") {
		t.Errorf("field errors missing from:\n%v", err)
	}
}

// An "errors" member in some other shape must not cost the rest of the body.
func TestAPIErrorToleratesUnexpectedErrorsShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		fmt.Fprint(w, `{"message":"Nope.","errors":[{"detail":"x"}]}`)
	}))
	defer srv.Close()

	_, err := GetList[API](context.Background(), New(srv.URL, "tok"), "x", nil)
	if err == nil || !strings.Contains(err.Error(), "Nope.") {
		t.Errorf("message lost: %v", err)
	}
}

// --output json promises the record as the API sent it, so members this
// package does not model have to survive a decode and re-encode.
func TestResourceRoundTripsUnmodelledMembers(t *testing.T) {
	in := `{"data":[{"id":"a","type":"Api","attributes":{"name":"<x>"},"relationships":{"owner":{"data":{"id":"u1"}}},"links":{"self":"/a"}}]}`
	var list List[API]
	if err := json.Unmarshal([]byte(in), &list); err != nil {
		t.Fatal(err)
	}
	if list.Data[0].ID != "a" || list.Data[0].Attributes.Name != "<x>" {
		t.Fatalf("decoded wrongly: %+v", list.Data[0])
	}
	out, err := json.Marshal(list.Data[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"relationships"`, `"owner"`, `"links"`, `"self"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("re-encoded record lost %s: %s", want, out)
		}
	}

	// A record built in code, with nothing to replay, still encodes.
	out, err = json.Marshal(Resource[API]{ID: "b", Type: "Api"})
	if err != nil || !strings.Contains(string(out), `"id":"b"`) {
		t.Errorf("fresh record: %s %v", out, err)
	}
}

// Page numbers are offsets into a collection that can grow mid-walk, pushing a
// record already delivered onto the next page.
func TestEachPageDropsRepeatedRecords(t *testing.T) {
	pages := map[string]string{
		"1": `{"data":[{"id":"3","type":"R","attributes":{}},{"id":"2","type":"R","attributes":{}}],"meta":{"pagination":{"total":4,"per_page":2,"current_page":1,"total_pages":2}}}`,
		"2": `{"data":[{"id":"2","type":"R","attributes":{}},{"id":"1","type":"R","attributes":{}}],"meta":{"pagination":{"total":4,"per_page":2,"current_page":2,"total_pages":2}}}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, pages[r.URL.Query().Get("page")])
	}))
	defer srv.Close()

	q := url.Values{"limit": {"2"}}
	items, err := GetAllPages[json.RawMessage](context.Background(), New(srv.URL, "tok"), "x", q)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	if strings.Join(ids, ",") != "3,2,1" {
		t.Errorf("ids = %v, want 3,2,1", ids)
	}
	if q.Get("page") != "" {
		t.Error("the walk must not write its page number into the caller's query")
	}
}

// No network, a bad hostname or a refused port will not change in a few
// seconds, so the failure is reported at once rather than after the backoff.
func TestDoesNotRetryAFailureToConnect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	c := New(url, "tok")
	c.retryBase = time.Hour // a retry would hang the test
	done := make(chan error, 1)
	go func() {
		_, err := GetList[API](context.Background(), c, "x", nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("expected a connection error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a refused connection was retried")
	}
}

// A connection that drops mid-request is the transport failure worth retrying.
func TestRetriesADroppedConnection(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Fatal(err)
			}
			conn.Close()
			return
		}
		fmt.Fprint(w, `{"data":[]}`)
	}))
	defer srv.Close()

	if _, err := GetList[API](context.Background(), fastClient(srv.URL), "x", nil); err != nil {
		t.Fatalf("expected the retry to succeed: %v", err)
	}
	if calls < 2 {
		t.Errorf("calls = %d, want a retry", calls)
	}
}

// A stored specification is served as the file itself, so it must come back
// byte for byte and must not be asked for as JSON:API.
func TestGetRawReturnsTheBodyUntouched(t *testing.T) {
	const body = "openapi: 3.0.0\n# not JSON\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("Accept"); got != "*/*" {
			t.Errorf("Accept = %q, want any type", got)
		}
		if want := "/" + PathAPISpecDownload("w", "a", "s"); r.URL.Path != want {
			t.Errorf("path = %q, want %q", r.URL.Path, want)
		}
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	got, err := New(srv.URL, "tok").GetRaw(context.Background(), PathAPISpecDownload("w", "a", "s"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Errorf("body = %q, want %q", got, body)
	}
}
