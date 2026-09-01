package client

// The Platform API serves JSON:API-shaped responses: the useful fields of every
// record live under "attributes", and list responses carry pagination under
// "meta". These types mirror that envelope so commands can work with typed
// attributes instead of maps.

// Resource is a single JSON:API record.
type Resource[T any] struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Attributes T      `json:"attributes"`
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
}

// Single is a single-record response.
type Single[T any] struct {
	Message string      `json:"message"`
	Data    Resource[T] `json:"data"`
}
