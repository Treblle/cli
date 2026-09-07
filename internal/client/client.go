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
	"fmt"
	"io"
	"mime/multipart"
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

type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

func New(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    &http.Client{Timeout: requestTimeout},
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

// newRequest builds a request with the URL and headers every call shares.
func (c *Client) newRequest(ctx context.Context, method, path string, q url.Values, body io.Reader, contentType string) (*http.Request, error) {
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
// deadline of its own without loosening it for every read.
func (c *Client) doWith(req *http.Request, hc *http.Client) ([]byte, error) {
	endpoint := req.URL.String()

	res, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("requesting %s: %w", endpoint, err)
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("reading response from %s: %w", endpoint, err)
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
		}
		return nil, apiErr
	}

	return body, nil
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

// GetAllPages walks every page of a collection.
//
// It advances by page number rather than following links.next, because those
// URLs are built server-side from the API's own host and path and will not
// match the CLI's configured base URL when the two differ (for example behind a
// gateway that rewrites the prefix).
func GetAllPages[T any](ctx context.Context, c *Client, path string, q url.Values) ([]Resource[T], error) {
	if q == nil {
		q = url.Values{}
	}
	page := 1
	var all []Resource[T]

	for {
		q.Set("page", strconv.Itoa(page))
		res, err := GetList[T](ctx, c, path, q)
		if err != nil {
			return nil, err
		}
		all = append(all, res.Data...)

		p := res.Meta.Pagination
		// Guard against a missing or malformed meta block: without a sane
		// total_pages this would loop forever re-fetching page 1.
		if p.TotalPages <= 0 || p.CurrentPage <= 0 || page >= p.TotalPages {
			break
		}
		if len(res.Data) == 0 {
			break
		}
		page++
	}
	return all, nil
}
