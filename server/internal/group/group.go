package group

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group/role"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

type Service struct {
	db            *store.DB
	conversations *conversation.Service
}

func New(db *store.DB, conversations *conversation.Service) *Service {
	return &Service{db: db, conversations: conversations}
}

func groupTitle(title string) (sql.NullString, error) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > 100 || strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return sql.NullString{}, core.ErrInvalid
	}
	return sql.NullString{String: title, Valid: true}, nil
}

type creation struct {
	params  query.CreateGroupParams
	members []int64
}

// Normalize once before queuing the write so retries and inserts use the same values.
func prepareGroup(uid int64, requestID, name string, memberIDs []int64, policy *conversation.HistoryPolicy, joinPolicy string) (creation, error) {
	title, err := groupTitle(name)
	if joinPolicy == "" {
		joinPolicy = JoinApproval
	}
	if err != nil || !core.ValidUUID(requestID) || !validJoinPolicy(joinPolicy) {
		return creation{}, core.ErrInvalid
	}
	ids := append(slices.Clone(memberIDs), uid)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if ids[0] < 1 {
		return creation{}, core.ErrInvalid
	}
	var limit sql.NullInt64
	if policy != nil {
		limit, err = policy.Limit()
		if err != nil {
			return creation{}, err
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
		History    *conversation.HistoryPolicy `json:",omitempty"`
		JoinPolicy string                      `json:",omitempty"`
	}{title.String, ids, policy, nonDefault})
	if err != nil {
		return creation{}, err
	}
	return creation{
		params: query.CreateGroupParams{
			Title: title, CreatorID: uid, ClientRequestID: requestID, HistoryLimit: limit, JoinPolicy: joinPolicy,
			CreationDigest: store.Present(fmt.Sprintf("%x", sha256.Sum256(canonical))),
		},
		members: ids,
	}, nil
}

func (s *Service) CreateGroup(ctx context.Context, uid int64, requestID, name string, memberIDs []int64, policy *conversation.HistoryPolicy, joinPolicy string) (conversation.Summary, error) {
	group, err := prepareGroup(uid, requestID, name, memberIDs, policy, joinPolicy)
	if err != nil {
		return conversation.Summary{}, err
	}
	var cid int64
	err = s.db.WriteEvent(ctx, func(q *query.Queries) error {
		if _, err := q.PreviousInvitation(ctx, query.PreviousInvitationParams{InviterID: uid, ClientRequestID: store.Present(requestID)}); err == nil {
			return core.ErrConflict
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		prior, err := q.CreatedConversation(ctx, query.CreatedConversationParams{CreatorID: uid, ClientRequestID: requestID})
		if err == nil {
			if prior.CreationDigest != group.params.CreationDigest {
				return core.ErrConflict
			}
			if prior.DissolvedAt.Valid {
				return core.ErrNotFound
			}
			cid = prior.ID
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		group.params.CreatedAt = time.Now().UnixMilli()
		group.params.LastActivityAt = group.params.CreatedAt
		cid, err = q.CreateGroup(ctx, group.params)
		if err != nil {
			return err
		}
		if _, err := conversation.Join(ctx, q, cid, uid, 0, 1, role.Owner); err != nil {
			return err
		}
		for _, id := range group.members {
			if id != uid {
				if _, err := invite(ctx, q, cid, uid, id); err != nil {
					return err
				}
			}
		}
		return conversation.Changed(ctx, q, cid)
	})
	if err != nil {
		return conversation.Summary{}, err
	}
	return s.conversations.Summary(ctx, uid, cid)
}

func (s *Service) Rename(ctx context.Context, uid, cid int64, membership, name string) (conversation.Summary, error) {
	title, err := groupTitle(name)
	if err != nil {
		return conversation.Summary{}, err
	}
	err = s.editGroup(ctx, uid, cid, membership, renameGroup, func(q *query.Queries, _ query.GroupActorRow) error {
		if err := q.RenameGroup(ctx, query.RenameGroupParams{ID: cid, Title: title}); err != nil {
			return err
		}
		return conversation.Changed(ctx, q, cid)
	})
	if err != nil {
		return conversation.Summary{}, err
	}
	return s.conversations.Summary(ctx, uid, cid)
}

func (s *Service) SetHistoryPolicy(ctx context.Context, uid, cid int64, membership string, policy conversation.HistoryPolicy) (conversation.Summary, error) {
	limit, err := policy.Limit()
	if err != nil {
		return conversation.Summary{}, err
	}
	err = s.editGroup(ctx, uid, cid, membership, setHistoryPolicy, func(q *query.Queries, actor query.GroupActorRow) error {
		if actor.HistoryLimit == limit {
			return nil
		}
		if err := q.SetGroupHistory(ctx, query.SetGroupHistoryParams{ID: cid, HistoryLimit: limit}); err != nil {
			return err
		}
		return conversation.Changed(ctx, q, cid)
	})
	if err != nil {
		return conversation.Summary{}, err
	}
	return s.conversations.Summary(ctx, uid, cid)
}

func (s *Service) Dissolve(ctx context.Context, uid, cid int64, membership string) error {
	return s.editGroup(ctx, uid, cid, membership, dissolveGroup, func(q *query.Queries, _ query.GroupActorRow) error {
		if err := conversation.Changed(ctx, q, cid); err != nil {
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
