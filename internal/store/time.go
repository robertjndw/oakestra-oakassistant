package store

import (
	"database/sql"
	"time"
)

// Millis converts t to the unix-millisecond integer stored in the schema.
func Millis(t time.Time) int64 { return t.UnixMilli() }

// FromMillis converts a stored unix-millisecond value back to a UTC time.
func FromMillis(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

// OptTime converts a nullable unix-millisecond column; NULL is the zero time.
func OptTime(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return FromMillis(v.Int64)
}
