package invitation

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/group/role"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
)

type Service struct {
	db *store.DB
}

func New(db *store.DB) *Service {
	return &Service{db: db}
}

func (s *Service) DecideInvitation(ctx context.Context, uid, id int64, decision string) (conversation.Invitation, error) {
	var result conversation.Invitation
	if id <= 0 || (decision != "accept" && decision != "decline") {
		return result, core.ErrInvalid
	}
	state := "accepted"
	if decision == "decline" {
		state = "declined"
	}
	err := s.db.WriteEvent(ctx, func(q *query.Queries) error {
		r, err := q.OwnInvitation(ctx, query.OwnInvitationParams{ID: id, InviteeID: uid})
		if errors.Is(err, sql.ErrNoRows) {
			return core.ErrNotFound
		}
		if err != nil {
			return err
		}
		if r.DissolvedAt.Valid || r.State != "pending" && r.State != state {
			return core.ErrInvitation
		}
		result = conversation.Invitation{ID: id, ConversationID: r.ConversationID, Kind: r.Kind, State: state, Membership: r.JoinedMembership.String}
		if r.Kind == "group" {
			result.GroupID = r.ConversationID
		}
		// A retry must never rejoin someone who has already left.
		if r.State == state {
			if state == "accepted" {
				if err := conversation.VerifyMember(ctx, q, uid, r.ConversationID, r.JoinedMembership.String); err != nil {
					if errors.Is(err, core.ErrMember) {
						return core.ErrInvitation
					}
					return err
				}
			}
			return nil
		}
		var membership sql.NullString
		if decision == "accept" {
			if r.Kind == "group" {
				result.Membership, err = group.AcceptInvitation(ctx, q, r.ConversationID, r.InviterID, uid)
			} else {
				if err := user.RequireActive(ctx, q, r.InviterID); err != nil {
					return err
				}
				if _, err := conversation.Join(ctx, q, r.ConversationID, r.InviterID, r.LatestSeq, r.LatestSeq+1, role.Member); err != nil {
					return err
				}
				result.Membership, err = conversation.Join(ctx, q, r.ConversationID, uid, r.LatestSeq, r.LatestSeq+1, role.Member)
			}
			if err != nil {
				return err
			}
			membership = store.Present(result.Membership)
		}
		if err := q.DecideInvitation(ctx, query.DecideInvitationParams{
			ID: id, State: state, JoinedMembership: membership, ResolvedAt: store.Millis(time.Now()),
		}); err != nil {
			return err
		}
		if decision == "accept" {
			return conversation.Changed(ctx, q, r.ConversationID)
		}
		return nil
	})
	return result, err
}
