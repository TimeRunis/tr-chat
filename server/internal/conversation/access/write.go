// Package access keeps message and attachment writes under the same rules.
package access

import (
	"context"
	"database/sql"
	"errors"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

// Writer checks the exact membership in the same transaction as the write.
func Writer(ctx context.Context, q *query.Queries, uid, cid int64, membership string) (query.MemberRow, error) {
	m, err := q.Member(ctx, query.MemberParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) || err == nil && m.MembershipID != membership {
		return query.MemberRow{}, core.ErrMember
	}
	if err == nil && m.ReadOnly {
		return query.MemberRow{}, core.ErrReadOnly
	}
	return m, err
}
