package group

import (
	"context"
	"database/sql"
	"errors"

	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group/role"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
)

type GroupMember struct {
	ConversationID int64  `json:"conversationId,string"`
	UserID         int64  `json:"userId,string"`
	DisplayName    string `json:"displayName,omitempty"`
	AvatarURL      string `json:"avatarUrl,omitempty"`
	Online         *bool  `json:"online,omitempty"`
	Membership     string `json:"membershipId,omitempty"`
	Role           string `json:"role,omitempty"`
	Active         bool   `json:"active"`
}

func activeMember(cid int64, row query.GroupMemberRow) GroupMember {
	return GroupMember{
		ConversationID: cid, UserID: row.UserID, DisplayName: row.DisplayName,
		AvatarURL:  user.AvatarURL(row.UserID, row.AvatarID),
		Membership: row.MembershipID, Role: row.Role, Active: true,
	}
}

func (s *Service) Members(ctx context.Context, uid, cid int64) (core.Page[GroupMember], error) {
	var page core.Page[GroupMember]
	rows, err := s.db.Read.GroupRoster(ctx, query.GroupRosterParams{Cid: cid, ViewerID: uid})
	if err != nil {
		return page, err
	}
	if len(rows) == 0 {
		return page, core.ErrNotFound
	}
	page.Items = make([]GroupMember, len(rows))
	for i, m := range rows {
		page.Items[i] = activeMember(cid, query.GroupMemberRow(m))
	}
	return page, nil
}

func groupMember(ctx context.Context, q *query.Queries, cid, target int64) (GroupMember, error) {
	row, err := q.GroupMember(ctx, query.GroupMemberParams{ConversationID: cid, UserID: target})
	if errors.Is(err, sql.ErrNoRows) {
		return GroupMember{}, core.ErrNotFound
	}
	if err != nil {
		return GroupMember{}, err
	}
	return activeMember(cid, row), nil
}

func (s *Service) SetRole(ctx context.Context, uid, cid, target int64, membership, newRole string) (GroupMember, error) {
	var result GroupMember
	if newRole != role.Admin && newRole != role.Member {
		return result, core.ErrInvalid
	}
	err := s.editGroup(ctx, uid, cid, membership, setRole, func(q *query.Queries, _ query.GroupActorRow) error {
		var err error
		result, err = groupMember(ctx, q, cid, target)
		if err != nil {
			return err
		}
		if result.Role == role.Owner {
			return ErrForbidden
		}
		if result.Role == newRole {
			return nil
		}
		if newRole == role.Member {
			if err := cancelInvitations(ctx, q, cid, target); err != nil {
				return err
			}
		}
		result.Role = newRole
		if err = q.ChangeGroupRole(ctx, query.ChangeGroupRoleParams{Role: newRole, ConversationID: cid, UserID: target}); err != nil {
			return err
		}
		return conversation.Changed(ctx, q, cid)
	})
	return result, err
}

func (s *Service) RemoveMember(ctx context.Context, uid, cid, target int64, membership string) error {
	action := removeMember
	if target == uid {
		action = leaveGroup
	}
	return s.editGroup(ctx, uid, cid, membership, action, func(q *query.Queries, _ query.GroupActorRow) error {
		member, err := groupMember(ctx, q, cid, target)
		if err != nil {
			return err
		}
		if target != uid && member.Role != role.Member {
			return ErrForbidden
		}
		// Snapshot recipients before removal so the leaving member can clear its cache.
		if err = conversation.Changed(ctx, q, cid); err != nil {
			return err
		}
		if err := cancelInvitations(ctx, q, cid, target); err != nil {
			return err
		}
		return q.RemoveGroupMember(ctx, query.RemoveGroupMemberParams{ConversationID: cid, UserID: target})
	})
}
