package store

import (
	"database/sql"
	"time"
)

func Millis(t time.Time) sql.NullInt64 { return sql.NullInt64{Int64: t.UnixMilli(), Valid: true} }

func Present(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
