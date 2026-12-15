package user

import (
	"context"
	"database/sql"
	"errors"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

func RequireActive(ctx context.Context, q *query.Queries, uid int64) error {
	_, err := q.DisplayName(ctx, uid)
	if errors.Is(err, sql.ErrNoRows) {
		return core.ErrNotFound
	}
	return err
}
