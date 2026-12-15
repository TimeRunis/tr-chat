package group

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group/role"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
)

func invite(ctx context.Context, q *query.Queries, cid, uid, target int64) (int64, error) {
	if err := user.RequireActive(ctx, q, target); err != nil {
		return 0, err
	}
	_, err := q.Member(ctx, query.MemberParams{ConversationID: cid, UserID: target})
	if err == nil {
		return 0, core.ErrAlreadyMember
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	err = q.CreateInvitation(ctx, query.CreateInvitationParams{ConversationID: cid, InviterID: uid, InviteeID: target, CreatedAt: time.Now().UnixMilli()})
	if err != nil {
		return 0, err
	}
	return q.PendingInvitation(ctx, query.PendingInvitationParams{ConversationID: cid, InviteeID: target})
}

func (s *Service) InviteMember(ctx context.Context, uid, cid, target int64, membership string) (conversation.Invitation, error) {
	var id int64
	err := s.editGroup(ctx, uid, cid, membership, inviteMember, func(q *query.Queries, _ query.GroupActorRow) error {
		var err error
		id, err = invite(ctx, q, cid, uid, target)
		return err
	})
	return conversation.Invitation{ID: id, Kind: "group", GroupID: cid, InviteeID: target, ConversationID: cid, State: "pending"}, err
}

func cancelInvitations(ctx context.Context, q *query.Queries, cid, actor int64) error {
	return q.CancelInvitations(ctx, query.CancelInvitationsParams{ConversationID: cid, Actor: actor, ResolvedAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}})
}

// AcceptInvitation runs inside the invitation decision transaction.
func AcceptInvitation(ctx context.Context, q *query.Queries, cid, inviter, uid int64) (string, error) {
	if err := user.RequireActive(ctx, q, inviter); err != nil {
		return "", err
	}
	actor, err := q.GroupActor(ctx, query.GroupActorParams{ConversationID: cid, UserID: inviter})
	if errors.Is(err, sql.ErrNoRows) || err == nil && !role.CanManage(actor.Role) {
		return "", core.ErrInvitation
	}
	if err != nil {
		return "", err
	}
	if err := cancelJoins(ctx, q, cid, uid); err != nil {
		return "", err
	}
	return admit(ctx, q, uid, cid, actor.LatestSeq, actor.HistoryLimit)
}
