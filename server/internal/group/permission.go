package group

import (
	"context"
	"database/sql"
	"errors"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

const (
	Owner  = "owner"
	Admin  = "admin"
	Member = "member"
)

var ErrForbidden = errors.New("group permission denied")

// Validate the actor inside the same serialized transaction as the mutation.
type groupAction int

const (
	renameGroup groupAction = iota
	setGroupAvatar
	setJoinPolicy
	reviewJoin
	inviteMember
	removeMember
	leaveGroup
	setRole
	setHistoryPolicy
	dissolveGroup
)

func authorizedActor(ctx context.Context, q *query.Queries, uid, cid int64, membership string, action groupAction) (query.GroupActorRow, error) {
	if cid < 1 || !core.ValidUUID(membership) {
		return query.GroupActorRow{}, core.ErrInvalid
	}
	actor, err := q.GroupActor(ctx, query.GroupActorParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) || err == nil && actor.MembershipID != membership {
		return actor, core.ErrMember
	}
	if err != nil {
		return actor, err
	}
	var allowed bool
	switch action {
	case setRole, setHistoryPolicy, dissolveGroup:
		allowed = actor.Role == Owner
	case renameGroup, setGroupAvatar, setJoinPolicy, reviewJoin, inviteMember, removeMember:
		allowed = canManage(actor.Role)
	case leaveGroup:
		allowed = actor.Role != Owner
	}
	if !allowed {
		return actor, ErrForbidden
	}
	return actor, nil
}

func (s *Service) editGroup(ctx context.Context, uid, cid int64, membership string, action groupAction,
	edit func(*query.Queries, query.GroupActorRow) error) error {
	return s.db.WriteEvent(ctx, func(q *query.Queries) error {
		actor, err := authorizedActor(ctx, q, uid, cid, membership, action)
		if err != nil {
			return err
		}
		return edit(q, actor)
	})
}

func canManage(role string) bool { return role == Owner || role == Admin }

func AuthorizeAvatar(ctx context.Context, q *query.Queries, uid, cid int64, membership string) error {
	_, err := authorizedActor(ctx, q, uid, cid, membership, setGroupAvatar)
	return err
}
