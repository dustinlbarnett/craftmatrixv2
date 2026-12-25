package httpapi

import (
	"encoding/base64"
	"encoding/json"
)

// Page is the answer of a list with a cursor.
type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// List is the answer of a list without pages.
type List[T any] struct {
	Items []T `json:"items"`
}

// NewPage takes one item more than the limit, if there is one, and turns the
// key of the last item shown into the cursor.
func NewPage[T, K any](items []T, limit int, key func(T) K) Page[T] {
	p := Page[T]{Items: items}
	if len(items) > limit {
		p.Items = items[:limit]
		b, _ := json.Marshal(key(p.Items[limit-1]))
		c := base64.RawURLEncoding.EncodeToString(b)
		p.NextCursor = &c
	}
	return p
}

// Cursor returns the key that NewPage stored, or nil on the first page.
func Cursor[K any](q *Request) (*K, error) {
	s := q.Query("cursor")
	if s == nil || *s == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(*s)
	var k K
	if err != nil || json.Unmarshal(b, &k) != nil {
		return nil, Invalid("The cursor is not valid")
	}
	return &k, nil
}
