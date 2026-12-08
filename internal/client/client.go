// Package client is a thin transport for the Treblle Platform API.
//
// It is written by hand rather than generated: most response bodies in the
// OpenAPI document are inline rather than referenced components, so generation
// would produce anonymous structs, and the JSON:API "attributes" envelope means
// the fields a command renders are hand-picked anyway.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Version is stamped by the CLI at startup for the User-Agent.
var Version = "dev"

// MaxPerPage is the server-side cap applied by the API's EnsureQueryLimit
// middleware. Requests above it are silently clamped, so the CLI surfaces the
// limit rather than letting a large --limit appear to work.
//
// This mirrors constants.pagination.max_limit in the platform repository; it is
// a copy rather than a derivation, so it needs updating if that value changes.
const MaxPerPage = 100

// requestTimeout covers a normal read. uploadTimeout replaces it for a file
// upload: the timeout spans sending the body as well as waiting for the reply,
// and a specification at the API's 15MB ceiling would otherwise trip a 30s
// deadline mid-transfer - after the user has already confirmed the write, and
// with no way to tell whether it landed.
const (
	requestTimeout = 30 * time.Second
	uploadTimeout  = 5 * time.Minute
)

// Retry policy. A failure is retried only when repeating the request is known
// to be safe: a 429 was refused before it was processed, so any method may be
// sent again, while a gateway error or a dropped connection is retried for
// reads only, because a write may have landed.
//
// The waits are short on purpose. The CLI is used interactively and as a CI
// step; a few seconds rides out a rate-limit window or a restarting gateway,
// and anything longer is better reported than slept through.
const (
	maxRetries       = 3
	defaultRetryBase = time.Second
	// maxRetryWait bounds a server-supplied Retry-After. A longer one is not
	// honoured: the error is returned instead, with the usual hint.
	maxRetryWait = 60 * time.Second
)

type Client struct {
	baseURL string
	token   string
	http    *http.Client
	// retryBase is the first backoff interval; it doubles per attempt. A field
	// rather than the constant so tests do not have to wait.
	retryBase time.Duration
}

func New(baseURL, token string) *Client {
	return &Client{
		baseURL:   strings.TrimRight(baseURL, "/"),
		token:     token,
		http:      &http.Client{Timeout: requestTimeout},
		retryBase: defaultRetryBase,
	}
}

// BaseURL is exposed so error messages can quote it.
func (c *Client) BaseURL() string { return c.baseURL }

func (c *Client) get(ctx context.Context, path string, q url.Values) ([]byte, error) {
	req, err := c.newRequest(ctx, http.MethodGet, path, q, nil, "")
	if err != nil {
		return nil, err
	}
	return c.do(req)
}

// GetRaw fetches a response body as it is served, for the routes that return a
// file rather than a JSON:API record.
//
// It runs on the upload deadline: a stored specification can be as large as
// one being uploaded, and takes as long to move in the other direction.
func (c *Client) GetRaw(ctx context.Context, path string) ([]byte, error) {
	req, err := c.newRequest(ctx, http.MethodGet, path, nil, nil, "")
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "*/*")
	return c.doWith(req, &http.Client{Timeout: uploadTimeout})
}

// newRequest builds a request with the URL and headers every call shares.
func (c *Client) newRequest(ctx context.Context, method, path string, q url.Values, body io.Reader, contentType string) (*http.Request, error) {
	// Ids are escaped by the Path* builders, so a "/" cannot add a segment;
	// what escaping cannot neutralise is an id that is empty or a dot segment,
	// which would address a different route entirely (the collection instead
	// of a record, or a parent path).
	// Only the leading slash is trimmed: a trailing one is an empty final id.
	for _, s := range strings.Split(strings.TrimLeft(path, "/"), "/") {
		if s == "" || s == "." || s == ".." {
			return nil, fmt.Errorf("invalid request path %q: an id cannot be empty, \".\" or \"..\"", path)
		}
	}

	endpoint := c.baseURL + "/" + strings.TrimLeft(path, "/")
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.api+json")
	req.Header.Set("User-Agent", "treblle-cli/"+Version)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return req, nil
}

// do sends a request and turns a non-2xx response into an APIError.
func (c *Client) do(req *http.Request) ([]byte, error) {
	return c.doWith(req, c.http)
}

// doWith is do against a specific http.Client, so a slow upload can be given a
// deadline of its own without loosening it for every read. It retries the
// failures that are safe to retry; see the policy above.
func (c *Client) doWith(req *http.Request, hc *http.Client) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		body, retryAfter, err := c.send(req, hc)
		if err == nil {
			return body, nil
		}

		wait, ok := c.retryWait(req, err, retryAfter, attempt)
		if !ok {
			return nil, err
		}
		if req.Body != nil {
			// A sent body is spent; without a way to rewind it there is
			// nothing to retry with.
			if req.GetBody == nil {
				return nil, err
			}
			fresh, bodyErr := req.GetBody()
			if bodyErr != nil {
				return nil, err
			}
			req.Body = fresh
		}

		timer := time.NewTimer(wait)
		select {
		case <-req.Context().Done():
			timer.Stop()
			return nil, err
		case <-timer.C:
		}
	}
}

// retryWait decides whether a failed attempt should be repeated and how long
// to wait first.
func (c *Client) retryWait(req *http.Request, err error, retryAfter time.Duration, attempt int) (time.Duration, bool) {
	if attempt >= maxRetries || req.Context().Err() != nil {
		return 0, false
	}
	isRead := req.Method == http.MethodGet

	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusTooManyRequests:
			// Refused before processing: safe for any method.
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			if !isRead {
				return 0, false
			}
		default:
			return 0, false
		}
	} else {
		// A transport failure. What is worth repeating is a connection that
		// dropped mid-request. A timeout is not: the request already used its
		// full deadline, and repeating it would hang for minutes. Nor is a
		// failure to connect at all - no network, a bad hostname, a refused
		// port - which will not change in a few seconds and should be
		// reported at once.
		var netErr net.Error
		var opErr *net.OpError
		if !isRead ||
			(errors.As(err, &netErr) && netErr.Timeout()) ||
			(errors.As(err, &opErr) && opErr.Op == "dial") {
			return 0, false
		}
	}

	if retryAfter > maxRetryWait {
		return 0, false
	}
	if retryAfter > 0 {
		return retryAfter, true
	}
	return c.retryBase << attempt, true
}

// parseRetryAfter reads a Retry-After header, which is either a number of
// seconds or an HTTP date. Zero means absent or unusable.
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		if d := time.Until(at); d > 0 {
			return d
		}
	}
	return 0
}

// send makes one attempt, turning a non-2xx response into an APIError. The
// duration is the response's Retry-After, if it carried one.
func (c *Client) send(req *http.Request, hc *http.Client) ([]byte, time.Duration, error) {
	endpoint := req.URL.String()

	res, err := hc.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("requesting %s: %w", endpoint, err)
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, 0, fmt.Errorf("reading response from %s: %w", endpoint, err)
	}

	// 2xx rather than 200: a create returns 201.
	if res.StatusCode < 200 || res.StatusCode > 299 {
		apiErr := &APIError{
			StatusCode: res.StatusCode,
			URL:        endpoint,
			BaseURL:    c.baseURL,
		}
		var p problemBody
		if json.Unmarshal(body, &p) == nil {
			apiErr.Message = p.Message
			apiErr.Detail = p.Error.Detail
			apiErr.Title = p.Error.Title
			apiErr.Fields = p.fieldErrors()
		}
		return nil, parseRetryAfter(res.Header.Get("Retry-After")), apiErr
	}

	return body, 0, nil
}

// postFile uploads one file as multipart/form-data.
//
// The server identifies the upload by its original filename - it takes the
// extension from it to decide whether the file is accepted - so the basename is
// sent as given rather than normalised.
func (c *Client) postFile(ctx context.Context, path, field, fileName string, content []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)

	part, err := w.CreateFormFile(field, fileName)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(content); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}

	req, err := c.newRequest(ctx, http.MethodPost, path, nil, &buf, w.FormDataContentType())
	if err != nil {
		return nil, err
	}
	return c.doWith(req, &http.Client{Timeout: uploadTimeout})
}

// PostFile uploads a file and decodes the single record it returns.
func PostFile[T any](ctx context.Context, c *Client, path, field, fileName string, content []byte) (*Single[T], error) {
	body, err := c.postFile(ctx, path, field, fileName, content)
	if err != nil {
		return nil, err
	}
	var out Single[T]
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decoding response from %s: %w", path, err)
	}
	return &out, nil
}

// GetList fetches one page of a collection.
func GetList[T any](ctx context.Context, c *Client, path string, q url.Values) (*List[T], error) {
	body, err := c.get(ctx, path, q)
	if err != nil {
		return nil, err
	}
	var out List[T]
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decoding response from %s: %w", path, err)
	}
	return &out, nil
}

// GetSingle fetches one record.
func GetSingle[T any](ctx context.Context, c *Client, path string, q url.Values) (*Single[T], error) {
	body, err := c.get(ctx, path, q)
	if err != nil {
		return nil, err
	}
	var out Single[T]
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decoding response from %s: %w", path, err)
	}
	return &out, nil
}

// EachPage walks every page of a collection, handing each to fn as it
// arrives so a caller can render or write it without holding the whole
// collection in memory. fn returning an error stops the walk.
//
// It advances by page number rather than following links.next, because those
// URLs are built server-side from the API's own host and path and will not
// match the CLI's configured base URL when the two differ (for example behind a
// gateway that rewrites the prefix).
//
// Page numbers are offsets into a collection that can change underneath the
// walk: a record created while it runs shifts everything after it down a page.
// A record already delivered is therefore dropped if it turns up again, so the
// result never contains duplicates. The reverse case - a record removed
// mid-walk pulling one past the page boundary unseen - cannot be detected from
// here.
func EachPage[T any](ctx context.Context, c *Client, path string, q url.Values, fn func(*List[T]) error) error {
	// A copy: the walk sets "page", which is not the caller's to find changed.
	query := url.Values{}
	for k, v := range q {
		query[k] = append([]string(nil), v...)
	}

	seen := map[string]struct{}{}

	for page := 1; ; page++ {
		query.Set("page", strconv.Itoa(page))
		res, err := GetList[T](ctx, c, path, query)
		if err != nil {
			return err
		}
		fetched := len(res.Data)

		unique := res.Data[:0]
		for _, item := range res.Data {
			if item.ID != "" {
				key := item.Type + "\x00" + item.ID
				if _, dup := seen[key]; dup {
					continue
				}
				seen[key] = struct{}{}
			}
			unique = append(unique, item)
		}
		res.Data = unique

		if err := fn(res); err != nil {
			return err
		}

		p := res.Meta.Pagination
		// Guard against a missing or malformed meta block: without a sane
		// total_pages this would loop forever re-fetching page 1.
		if p.TotalPages <= 0 || p.CurrentPage <= 0 || page >= p.TotalPages {
			return nil
		}
		if fetched == 0 {
			return nil
		}
	}
}

// GetAllPages collects every page of a collection into one slice. It suits
// collections that are small by nature; a command listing something that can
// run to many pages should use EachPage.
func GetAllPages[T any](ctx context.Context, c *Client, path string, q url.Values) ([]Resource[T], error) {
	var all []Resource[T]
	err := EachPage(ctx, c, path, q, func(page *List[T]) error {
		all = append(all, page.Data...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return all, nil
}
