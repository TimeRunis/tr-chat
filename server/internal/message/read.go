package message

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

type Receipt struct {
	ID         int64  `json:"conversationId,string"`
	Membership string `json:"membershipId"`
	ReadSeq    int64  `json:"readSeq,string"`
	Unread     int64  `json:"unreadCount,string"`
}

func NewReceipt(cid int64, r query.ReadStateRow) Receipt {
	return Receipt{cid, r.MembershipID, r.ReadSeq, Unread(r.LatestSeq, r.ReadSeq, r.SentCount, r.SentAtRead, r.RecalledUnread)}
}

func (s *Service) MarkRead(ctx context.Context, uid, cid int64, membership string, seq int64) (Receipt, error) {
	var out Receipt
	if !core.ValidUUID(membership) || seq < 0 {
		return out, core.ErrInvalid
	}
	err := s.db.WriteEvent(ctx, func(q *query.Queries) error {
		state, err := q.ReadState(ctx, query.ReadStateParams{ConversationID: cid, UserID: uid})
		if errors.Is(err, sql.ErrNoRows) {
			return core.ErrMember
		}
		if err != nil {
			return err
		}
		if state.MembershipID != membership {
			return core.ErrMember
		}
		if seq > state.LatestSeq {
			return core.ErrInvalid
		}
		if seq <= state.ReadSeq {
			out = NewReceipt(cid, state)
			return nil
		}
		state.ReadSeq = seq
		state.SentAtRead = state.SentCount
		if seq < state.LatestSeq {
			n, err := q.SentAt(ctx, query.SentAtParams{ConversationID: cid, SenderID: uid, MembershipID: membership, Seq: seq})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			state.SentAtRead = n
		}
		err = q.AdvanceRead(ctx, query.AdvanceReadParams{ReadSeq: seq, SentAtRead: state.SentAtRead, ConversationID: cid, UserID: uid, MembershipID: membership})
		if err != nil {
			return err
		}
		if state.RecalledUnread > 0 {
			state, err = q.ReadState(ctx, query.ReadStateParams{ConversationID: cid, UserID: uid})
			if err != nil {
				return err
			}
		}
		out = NewReceipt(cid, state)
		now := time.Now().UnixMilli()
		return q.EnqueueRead(ctx, query.EnqueueReadParams{
			ResourceID: cid, RecipientID: sql.NullInt64{Int64: uid, Valid: true},
			MembershipID: store.Present(membership), CreatedAt: now, AvailableAt: now,
		})
	})
	return out, err
}

func Unread(latest, read, sent, atRead, recalled int64) int64 {
	return latest - read - (sent - atRead) - recalled
}
