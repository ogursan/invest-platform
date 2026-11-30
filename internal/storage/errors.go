package storage

import (
	"context"
	"database/sql"
	"errors"

	"modernc.org/sqlite"
)

func IsUnavailable(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, sql.ErrConnDone) || err.Error() == "sql: database is closed" {
		return true
	}
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() & 0xff {
		case 5, 6, 10, 14: // SQLITE_BUSY, LOCKED, IOERR, CANTOPEN
			return true
		}
	}
	return false
}
