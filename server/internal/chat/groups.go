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

func join(ctx context.Context, q *query.Queries, cid, uid, latest int64, role string) error {
	return q.JoinGroup(ctx, query.JoinGroupParams{
		ConversationID: cid, UserID: uid, MembershipID: uuid.NewString(), Role: role,
		VisibleFromSeq: latest + 1, ReadSeq: latest, CreatedAt: time.Now().UnixMilli(),
	})
}

func changed(ctx context.Context, q *query.Queries, cid int64) error {
	return q.EnqueueGroupChanges(ctx, query.EnqueueGroupChangesParams{Cid: cid, EventTime: time.Now().UnixMilli()})
}

func (s *Service) CreateGroup(ctx context.Context, uid int64, requestID, name string, memberIDs []int64) (Summary, error) {
	title, err := groupTitle(name)
	if err != nil || !validUUID(requestID) {
		return Summary{}, ErrInvalid
	}
	ids := append(slices.Clone(memberIDs), uid)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if ids[0] < 1 {
		return Summary{}, ErrInvalid
	}
	// Keep the creation fingerprint independent of later edits to the group.
	canonical, err := json.Marshal(struct {
		Title   string
		Members []int64
	}{title.String, ids})
	if err != nil {
		return Summary{}, err
	}
	fingerprint := digest(string(canonical))
	var cid int64
	err = s.db.Write(ctx, func(q *query.Queries) error {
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
			Title: title, CreatorID: uid, ClientRequestID: requestID,
			CreationDigest: sql.NullString{String: fingerprint, Valid: true}, CreatedAt: now, LastActivityAt: now,
		})
		if err != nil {
			return err
		}
		for _, id := range ids {
			role := Member
			if id == uid {
				role = Owner
			} else if err := activeUser(ctx, q, id); err != nil {
				return err
			}
			if err := join(ctx, q, cid, id, 0, role); err != nil {
				return err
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
		page.Items[i] = GroupMember{ConversationID: cid, UserID: m.UserID, DisplayName: m.DisplayName, Membership: m.MembershipID, Role: m.Role, Active: true}
	}
	return page, nil
}

// Validate the actor inside the same serialized transaction as the mutation.
// Only role changes and dissolution require ownership.
type groupAction int

const (
	renameGroup groupAction = iota
	addMember
	removeMember
	leaveGroup
	setRole
	dissolveGroup
)

func (s *Service) editGroup(ctx context.Context, uid, cid int64, membership string, action groupAction,
	edit func(*query.Queries, query.GroupActorRow) error) error {
	if cid < 1 || !validUUID(membership) {
		return ErrInvalid
	}
	err := s.db.Write(ctx, func(q *query.Queries) error {
		actor, err := q.GroupActor(ctx, query.GroupActorParams{ConversationID: cid, UserID: uid})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMember
		}
		if err != nil {
			return err
		}
		if actor.MembershipID != membership {
			return ErrMember
		}
		switch action {
		case setRole, dissolveGroup:
			if actor.Role != Owner {
				return ErrForbidden
			}
		case renameGroup, addMember, removeMember:
			if actor.Role != Owner && actor.Role != Admin {
				return ErrForbidden
			}
		case leaveGroup:
			if actor.Role == Owner {
				return ErrForbidden
			}
		default:
			return ErrForbidden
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

func groupMember(ctx context.Context, q *query.Queries, cid, target int64) (GroupMember, error) {
	row, err := q.GroupMember(ctx, query.GroupMemberParams{ConversationID: cid, UserID: target})
	if errors.Is(err, sql.ErrNoRows) {
		return GroupMember{}, ErrNotFound
	}
	if err != nil {
		return GroupMember{}, err
	}
	return GroupMember{ConversationID: cid, UserID: row.UserID, DisplayName: row.DisplayName, Membership: row.MembershipID, Role: row.Role, Active: true}, nil
}

func (s *Service) AddMember(ctx context.Context, uid, cid, target int64, membership string) (GroupMember, error) {
	var result GroupMember
	err := s.editGroup(ctx, uid, cid, membership, addMember, func(q *query.Queries, actor query.GroupActorRow) error {
		if err := activeUser(ctx, q, target); err != nil {
			return err
		}
		var err error
		result, err = groupMember(ctx, q, cid, target)
		if !errors.Is(err, ErrNotFound) {
			return err
		} // An existing member keeps its role and read position.
		if err = join(ctx, q, cid, target, actor.LatestSeq, Member); err != nil {
			return err
		}
		result, err = groupMember(ctx, q, cid, target)
		if err != nil {
			return err
		}
		return changed(ctx, q, cid)
	})
	return result, err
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
		return q.DeactivateGroup(ctx, cid)
	})
}
