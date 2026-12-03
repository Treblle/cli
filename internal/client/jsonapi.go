package client

import "encoding/json"

// The Platform API serves JSON:API-shaped responses: the useful fields of every
// record live under "attributes", and list responses carry pagination under
// "meta". These types mirror that envelope so commands can work with typed
// attributes instead of maps.

// Resource is a single JSON:API record.
//
// It remembers the JSON it was decoded from and marshals back to exactly that,
// so --output json reproduces a record in full - including members this type
// does not model, such as "relationships" or "links" - rather than only the
// three named here.
type Resource[T any] struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Attributes T      `json:"attributes"`

	raw json.RawMessage
}

func (r *Resource[T]) UnmarshalJSON(b []byte) error {
	// plain has the fields without the methods, so decoding into it does not
	// recurse back here.
	type plain struct {
		ID         string `json:"id"`
		Type       string `json:"type"`
		Attributes T      `json:"attributes"`
	}
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	r.ID, r.Type, r.Attributes = p.ID, p.Type, p.Attributes
	// b belongs to the decoder and is reused, so it is copied. A null record
	// has nothing worth replaying.
	r.raw = nil
	if string(b) != "null" {
		r.raw = append(json.RawMessage(nil), b...)
	}
	return nil
}

func (r Resource[T]) MarshalJSON() ([]byte, error) {
	if len(r.raw) > 0 {
		return r.raw, nil
	}
	return json.Marshal(struct {
		ID         string `json:"id"`
		Type       string `json:"type"`
		Attributes T      `json:"attributes"`
	}{r.ID, r.Type, r.Attributes})
}

// Pagination is the "meta.pagination" object.
type Pagination struct {
	Total       int `json:"total"`
	Count       int `json:"count"`
	PerPage     int `json:"per_page"`
	CurrentPage int `json:"current_page"`
	TotalPages  int `json:"total_pages"`
}

// Links is the "links" object. The URLs are built server-side and may not share
// the CLI's base URL, so pagination walks page numbers rather than following
// them.
type Links struct {
	First *string `json:"first"`
	Last  *string `json:"last"`
	Prev  *string `json:"prev"`
	Next  *string `json:"next"`
}

// List is a paginated collection response.
type List[T any] struct {
	Message string        `json:"message"`
	Data    []Resource[T] `json:"data"`
	Meta    struct {
		Pagination Pagination `json:"pagination"`
	} `json:"meta"`
	Links Links `json:"links"`
	// Included holds JSON:API compound-document records, kept raw so they can
	// be passed through to --output json.
	Included json.RawMessage `json:"included,omitempty"`
}

// Single is a single-record response.
type Single[T any] struct {
	Message  string          `json:"message"`
	Data     Resource[T]     `json:"data"`
	Included json.RawMessage `json:"included,omitempty"`
}
