package message

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group/role"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

var (
	ErrForbidden   = errors.New("message modification denied")
	ErrNotEditable = errors.New("message cannot be edited")
	ErrStale       = errors.New("message version changed")
)

type EditRequest struct {
	Membership string `json:"membershipId"`
	Text       string `json:"text"`
	Expected   *int64 `json:"expectedChangeSeq,string"`
}

func (s *Service) Edit(ctx context.Context, uid, cid, id int64, req EditRequest) (Message, error) {
	if !validBody(req.Text) || req.Expected != nil && *req.Expected < 0 {
		return Message{}, core.ErrInvalid
	}
	return s.change(ctx, uid, cid, id, req.Membership, &req)
}

func (s *Service) Recall(ctx context.Context, uid, cid, id int64, membership string) (Message, error) {
	return s.change(ctx, uid, cid, id, membership, nil)
}

// Check visibility before authorizing the action, using the same transaction as the write.
func target(ctx context.Context, q *query.Queries, uid, cid, id int64, membership string, recall bool) (query.Message, error) {
	member, err := q.Member(ctx, query.MemberParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) || err == nil && member.MembershipID != membership {
		return query.Message{}, core.ErrMember
	}
	if err != nil {
		return query.Message{}, err
	}
	m, err := q.ByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (m.ConversationID != cid || m.Seq < member.VisibleFromSeq) {
		return query.Message{}, core.ErrNotFound
	}
	if err != nil || m.SenderID == uid {
		return m, err
	}
	if !recall {
		return query.Message{}, ErrForbidden
	}
	roles, err := q.MessageRoles(ctx, query.MessageRolesParams{Cid: cid, ActorID: uid, SenderID: m.SenderID})
	if errors.Is(err, sql.ErrNoRows) || err == nil && (!role.CanManage(roles.ActorRole) || roles.SenderRole != role.Member) {
		return query.Message{}, ErrForbidden
	}
	return m, err
}

func (s *Service) change(ctx context.Context, uid, cid, id int64, membership string, edit *EditRequest) (Message, error) {
	if cid < 1 || id < 1 || !core.ValidUUID(membership) {
		return Message{}, core.ErrInvalid
	}
	var result query.Message
	err := s.db.WriteEvent(ctx, func(q *query.Queries) error {
		m, err := target(ctx, q, uid, cid, id, membership, edit == nil)
		if err != nil {
			return err
		}
		if edit != nil {
			if m.RecalledAt.Valid || m.Kind != "text" {
				return ErrNotEditable
			}
			if m.Body.String == edit.Text {
				result = m
				return nil
			}
			if edit.Expected != nil && *edit.Expected != m.ChangeSeq {
				return ErrStale
			}
		} else if m.RecalledAt.Valid {
			result = m
			return nil
		}
		seq, err := q.AdvanceChange(ctx, cid)
		if err != nil {
			return err
		}
		now := time.Now()
		event := "message.edited"
		if edit != nil {
			result, err = q.EditMessage(ctx, query.EditMessageParams{
				ID: id, Body: store.Present(edit.Text), EditedAt: store.Millis(now), ChangeSeq: seq,
			})
		} else {
			event = "message.recalled"
			result, err = recallMessage(ctx, q, m, uid, seq, now)
		}
		if err != nil {
			return err
		}
		return q.EnqueueMessage(ctx, query.EnqueueMessageParams{
			EventType: event, ResourceID: id, AvailableAt: now.UnixMilli(), CreatedAt: now.UnixMilli(),
		})
	})
	if err != nil {
		return Message{}, err
	}
	return FromRow(result), nil
}

func recallMessage(ctx context.Context, q *query.Queries, m query.Message, uid, seq int64, now time.Time) (query.Message, error) {
	if m.FileID.Valid {
		n, err := q.RetireAttachment(ctx, m.FileID.Int64)
		if err != nil {
			return query.Message{}, err
		}
		if n != 1 {
			return query.Message{}, ErrFile
		}
	}
	return q.RecallMessage(ctx, query.RecallMessageParams{
		ID: m.ID, RecalledAt: store.Millis(now), RecalledBy: sql.NullInt64{Int64: uid, Valid: true}, ChangeSeq: seq,
	})
}
