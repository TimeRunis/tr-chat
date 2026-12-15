package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/google/uuid"
)

const (
	Owner  = "owner"
	Admin  = "admin"
	Member = "member"
)

var ErrForbidden = errors.New("group permission denied")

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

func groupTitle(title string) (sql.NullString, error) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > 100 || strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return sql.NullString{}, ErrInvalid
	}
	return sql.NullString{String: title, Valid: true}, nil
}

type HistoryPolicy struct {
	Mode  string `json:"mode"`
	Count *int32 `json:"count,omitempty"`
}

func (p HistoryPolicy) limit() (sql.NullInt64, error) {
	switch {
	case p.Mode == "all" && p.Count == nil:
		return sql.NullInt64{}, nil
	case p.Mode == "none" && p.Count == nil:
		return sql.NullInt64{Valid: true}, nil
	case p.Mode == "last" && p.Count != nil && *p.Count > 0:
		return sql.NullInt64{Int64: int64(*p.Count), Valid: true}, nil
	default:
		return sql.NullInt64{}, ErrInvalid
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

func join(ctx context.Context, q *query.Queries, cid, uid, latest, visibleFrom int64, role string) (string, error) {
	membership, err := q.JoinGroup(ctx, query.JoinGroupParams{
		ConversationID: cid, UserID: uid, MembershipID: uuid.NewString(), Role: role,
		VisibleFromSeq: visibleFrom, LatestSeq: latest, CreatedAt: time.Now().UnixMilli(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrAlreadyMember
	}
	return membership, err
}

func changed(ctx context.Context, q *query.Queries, cid int64) error {
	return q.EnqueueGroupChanges(ctx, query.EnqueueGroupChangesParams{Cid: cid, EventTime: time.Now().UnixMilli()})
}

func (s *Service) CreateGroup(ctx context.Context, uid int64, requestID, name string, memberIDs []int64, policy *HistoryPolicy, joinPolicy string) (Summary, error) {
	title, err := groupTitle(name)
	if joinPolicy == "" {
		joinPolicy = JoinApproval
	}
	if err != nil || !validUUID(requestID) || !validJoinPolicy(joinPolicy) {
		return Summary{}, ErrInvalid
	}
	ids := append(slices.Clone(memberIDs), uid)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if ids[0] < 1 {
		return Summary{}, ErrInvalid
	}
	var limit sql.NullInt64
	if policy != nil {
		limit, err = policy.limit()
		if err != nil {
			return Summary{}, err
		}
		// An explicit default and an omitted policy have the same fingerprint.
		if !limit.Valid {
			policy = nil
		}
	}
	// Keep the original fingerprint for groups created before join policies.
	var nonDefault string
	if joinPolicy != JoinApproval {
		nonDefault = joinPolicy
	}
	canonical, err := json.Marshal(struct {
		Title      string
		Members    []int64
		History    *HistoryPolicy `json:",omitempty"`
		JoinPolicy string         `json:",omitempty"`
	}{title.String, ids, policy, nonDefault})
	if err != nil {
		return Summary{}, err
	}
	fingerprint := digest(string(canonical))
	var cid int64
	err = s.db.Write(ctx, func(q *query.Queries) error {
		if _, err := q.PreviousInvitation(ctx, query.PreviousInvitationParams{InviterID: uid, ClientRequestID: sql.NullString{String: requestID, Valid: true}}); err == nil {
			return ErrConflict
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		prior, err := q.CreatedConversation(ctx, query.CreatedConversationParams{CreatorID: uid, ClientRequestID: requestID})
		if err == nil {
			if prior.CreationDigest.String != fingerprint {
				return ErrConflict
			}
			if prior.DissolvedAt.Valid {
				return ErrNotFound
			}
			cid = prior.ID
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := time.Now().UnixMilli()
		cid, err = q.CreateGroup(ctx, query.CreateGroupParams{
			Title: title, CreatorID: uid, ClientRequestID: requestID, HistoryLimit: limit, JoinPolicy: joinPolicy,
			CreationDigest: sql.NullString{String: fingerprint, Valid: true}, CreatedAt: now, LastActivityAt: now,
		})
		if err != nil {
			return err
		}
		if _, err := join(ctx, q, cid, uid, 0, 1, Owner); err != nil {
			return err
		}
		for _, id := range ids {
			if id != uid {
				if _, err := invite(ctx, q, cid, uid, id); err != nil {
					return err
				}
			}
		}
		return changed(ctx, q, cid)
	})
	if err != nil {
		return Summary{}, err
	}
	s.signal()
	return s.summary(ctx, uid, cid)
}

func activeUser(ctx context.Context, q *query.Queries, uid int64) error {
	_, err := q.DisplayName(ctx, uid)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (s *Service) Members(ctx context.Context, uid, cid int64) (Page[GroupMember], error) {
	var page Page[GroupMember]
	rows, err := s.db.Read.GroupRoster(ctx, query.GroupRosterParams{Cid: cid, ViewerID: uid})
	if err != nil {
		return page, err
	}
	if len(rows) == 0 {
		return page, ErrNotFound
	}
	page.Items = make([]GroupMember, len(rows))
	for i, m := range rows {
		page.Items[i] = GroupMember{ConversationID: cid, UserID: m.UserID, DisplayName: m.DisplayName, AvatarURL: avatarURL(m.UserID, m.AvatarID), Membership: m.MembershipID, Role: m.Role, Active: true}
	}
	return page, nil
}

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
	if cid < 1 || !validUUID(membership) {
		return query.GroupActorRow{}, ErrInvalid
	}
	actor, err := q.GroupActor(ctx, query.GroupActorParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) || err == nil && actor.MembershipID != membership {
		return actor, ErrMember
	}
	if err != nil {
		return actor, err
	}
	var allowed bool
	switch action {
	case setRole, setHistoryPolicy, dissolveGroup:
		allowed = actor.Role == Owner
	case renameGroup, setGroupAvatar, setJoinPolicy, reviewJoin, inviteMember, removeMember:
		allowed = actor.Role == Owner || actor.Role == Admin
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
	err := s.db.Write(ctx, func(q *query.Queries) error {
		actor, err := authorizedActor(ctx, q, uid, cid, membership, action)
		if err != nil {
			return err
		}
		return edit(q, actor)
	})
	if err == nil {
		s.signal()
	}
	return err
}

func (s *Service) Rename(ctx context.Context, uid, cid int64, membership, name string) (Summary, error) {
	title, err := groupTitle(name)
	if err != nil {
		return Summary{}, err
	}
	err = s.editGroup(ctx, uid, cid, membership, renameGroup, func(q *query.Queries, _ query.GroupActorRow) error {
		if err := q.RenameGroup(ctx, query.RenameGroupParams{ID: cid, Title: title}); err != nil {
			return err
		}
		return changed(ctx, q, cid)
	})
	if err != nil {
		return Summary{}, err
	}
	return s.summary(ctx, uid, cid)
}

func (s *Service) SetHistoryPolicy(ctx context.Context, uid, cid int64, membership string, policy HistoryPolicy) (Summary, error) {
	limit, err := policy.limit()
	if err != nil {
		return Summary{}, err
	}
	err = s.editGroup(ctx, uid, cid, membership, setHistoryPolicy, func(q *query.Queries, actor query.GroupActorRow) error {
		if actor.HistoryLimit == limit {
			return nil
		}
		if err := q.SetGroupHistory(ctx, query.SetGroupHistoryParams{ID: cid, HistoryLimit: limit}); err != nil {
			return err
		}
		return changed(ctx, q, cid)
	})
	if err != nil {
		return Summary{}, err
	}
	return s.summary(ctx, uid, cid)
}

func groupMember(ctx context.Context, q *query.Queries, cid, target int64) (GroupMember, error) {
	row, err := q.GroupMember(ctx, query.GroupMemberParams{ConversationID: cid, UserID: target})
	if errors.Is(err, sql.ErrNoRows) {
		return GroupMember{}, ErrNotFound
	}
	if err != nil {
		return GroupMember{}, err
	}
	return GroupMember{ConversationID: cid, UserID: row.UserID, DisplayName: row.DisplayName, AvatarURL: avatarURL(row.UserID, row.AvatarID), Membership: row.MembershipID, Role: row.Role, Active: true}, nil
}

func (s *Service) SetRole(ctx context.Context, uid, cid, target int64, membership, role string) (GroupMember, error) {
	var result GroupMember
	if role != Admin && role != Member {
		return result, ErrInvalid
	}
	err := s.editGroup(ctx, uid, cid, membership, setRole, func(q *query.Queries, _ query.GroupActorRow) error {
		var err error
		result, err = groupMember(ctx, q, cid, target)
		if err != nil {
			return err
		}
		if result.Role == Owner {
			return ErrForbidden
		}
		if result.Role == role {
			return nil
		}
		if role == Member {
			if err := cancelInvitations(ctx, q, cid, target); err != nil {
				return err
			}
		}
		result.Role = role
		if err = q.ChangeGroupRole(ctx, query.ChangeGroupRoleParams{Role: role, ConversationID: cid, UserID: target}); err != nil {
			return err
		}
		return changed(ctx, q, cid)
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
		if target != uid && member.Role != Member {
			return ErrForbidden
		}
		// Snapshot recipients before removal so the leaving member can clear its cache.
		if err = changed(ctx, q, cid); err != nil {
			return err
		}
		if err := cancelInvitations(ctx, q, cid, target); err != nil {
			return err
		}
		return q.RemoveGroupMember(ctx, query.RemoveGroupMemberParams{ConversationID: cid, UserID: target})
	})
}

func (s *Service) Dissolve(ctx context.Context, uid, cid int64, membership string) error {
	return s.editGroup(ctx, uid, cid, membership, dissolveGroup, func(q *query.Queries, _ query.GroupActorRow) error {
		if err := changed(ctx, q, cid); err != nil {
			return err
		}
		if err := q.DissolveGroup(ctx, query.DissolveGroupParams{
			ID: cid, DissolvedAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true},
		}); err != nil {
			return err
		}
		if err := cancelInvitations(ctx, q, cid, 0); err != nil {
			return err
		}
		if _, err := q.RetireGroupAvatar(ctx, sql.NullInt64{Int64: cid, Valid: true}); err != nil {
			return err
		}
		if err := q.DeactivateGroup(ctx, cid); err != nil {
			return err
		}
		return cancelJoins(ctx, q, cid, 0)
	})
}
