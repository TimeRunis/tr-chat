package core

import (
	"errors"

	"github.com/google/uuid"
)

var (
	ErrInvalid       = errors.New("invalid request")
	ErrNotFound      = errors.New("resource not found")
	ErrMember        = errors.New("invalid membership")
	ErrReadOnly      = errors.New("read-only conversation")
	ErrConflict      = errors.New("idempotency conflict")
	ErrInvitation    = errors.New("invitation is no longer actionable")
	ErrAlreadyMember = errors.New("already in group")
)

func ValidUUID(v string) bool {
	id, err := uuid.Parse(v)
	return err == nil && id != uuid.Nil && id.String() == v
}

type Page[T any] struct {
	Items []T     `json:"items"`
	Next  *string `json:"nextCursor"`
	More  bool    `json:"hasMore"`
}

const (
	DefaultPageSize = 30
	MaxPageSize     = 100
)

func ValidLimit(limit int64) bool { return limit >= 1 && limit <= MaxPageSize }

// TrimPage computes the cursor in the query's order before any display reversal.
func TrimPage[T any](items []T, limit int64, cursor func(T) string) Page[T] {
	if limit < 1 || len(items) == 0 {
		return Page[T]{Items: []T{}}
	}
	if int64(len(items)) <= limit {
		return Page[T]{Items: items}
	}
	next := cursor(items[limit-1])
	return Page[T]{Items: items[:limit], Next: &next, More: true}
}
