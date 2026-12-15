package conversation

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/google/uuid"
)

type HistoryPolicy struct {
	Mode  string `json:"mode"`
	Count *int32 `json:"count,omitempty"`
}

func (p HistoryPolicy) Limit() (sql.NullInt64, error) {
	switch {
	case p.Mode == "all" && p.Count == nil:
		return sql.NullInt64{}, nil
	case p.Mode == "none" && p.Count == nil:
		return sql.NullInt64{Valid: true}, nil
	case p.Mode == "last" && p.Count != nil && *p.Count > 0:
		return sql.NullInt64{Int64: int64(*p.Count), Valid: true}, nil
	default:
		return sql.NullInt64{}, core.ErrInvalid
	}
}

func historyPolicy(limit sql.NullInt64) *HistoryPolicy {
	if !limit.Valid {
		return &HistoryPolicy{Mode: "all"}
	}
	if limit.Int64 == 0 {
		return &HistoryPolicy{Mode: "none"}
	}
	count := int32(limit.Int64)
	return &HistoryPolicy{Mode: "last", Count: &count}
}

func Join(ctx context.Context, q *query.Queries, cid, uid, latest, visibleFrom int64, role string) (string, error) {
	membership, err := q.JoinGroup(ctx, query.JoinGroupParams{
		ConversationID: cid, UserID: uid, MembershipID: uuid.NewString(), Role: role,
		VisibleFromSeq: visibleFrom, LatestSeq: latest, CreatedAt: time.Now().UnixMilli(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", core.ErrAlreadyMember
	}
	return membership, err
}

func Changed(ctx context.Context, q *query.Queries, cid int64) error {
	return q.EnqueueGroupChanges(ctx, query.EnqueueGroupChangesParams{Cid: cid, EventTime: time.Now().UnixMilli()})
}

func VerifyMember(ctx context.Context, q *query.Queries, uid, cid int64, membership string) error {
	m, err := q.Member(ctx, query.MemberParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) || err == nil && membership != "" && m.MembershipID != membership {
		return core.ErrMember
	}
	return err
}
