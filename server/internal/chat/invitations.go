package chat

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

var ErrInvitation = errors.New("invitation is no longer actionable")
var ErrAlreadyMember = errors.New("already in group")

type Invitation struct {
	GroupID          int64      `json:"groupId,string,omitempty"`
	Kind             string     `json:"kind"`
	InviteeID        int64      `json:"inviteeId,string,omitempty"`
	ID               int64      `json:"invitationId,string"`
	ConversationID   int64      `json:"conversationId,string"`
	State            string     `json:"state"`
	Title            string     `json:"title,omitempty"`
	InviterID        int64      `json:"inviterId,string,omitempty"`
	InviterName      string     `json:"inviterName,omitempty"`
	InviterAvatarURL string     `json:"inviterAvatarUrl,omitempty"`
	CreatedAt        *time.Time `json:"createdAt,omitempty"`
	Membership       string     `json:"membershipId,omitempty"`
}

func invite(ctx context.Context, q *query.Queries, cid, uid, target int64) (int64, error) {
	if err := activeUser(ctx, q, target); err != nil {
		return 0, err
	}
	_, err := q.Member(ctx, query.MemberParams{ConversationID: cid, UserID: target})
	if err == nil {
		return 0, ErrAlreadyMember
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

func (s *Service) InviteMember(ctx context.Context, uid, cid, target int64, membership string) (Invitation, error) {
	var id int64
	err := s.editGroup(ctx, uid, cid, membership, inviteMember, func(q *query.Queries, _ query.GroupActorRow) error {
		var err error
		id, err = invite(ctx, q, cid, uid, target)
		return err
	})
	return Invitation{ID: id, Kind: "group", GroupID: cid, InviteeID: target, ConversationID: cid, State: "pending"}, err
}

func cancelInvitations(ctx context.Context, q *query.Queries, cid, actor int64) error {
	return q.CancelInvitations(ctx, query.CancelInvitationsParams{ConversationID: cid, Actor: actor, ResolvedAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}})
}

func (s *Service) Invitations(ctx context.Context, uid, cursor, limit int64) (Page[Invitation], error) {
	page := Page[Invitation]{Items: []Invitation{}}
	rows, err := s.db.Read.InvitationInbox(ctx, query.InvitationInboxParams{InviteeID: uid, ID: cursor, Limit: limit + 1})
	if err != nil {
		return page, err
	}
	for i, r := range rows {
		if int64(i) == limit {
			next := strconv.FormatInt(rows[i-1].ID, 10)
			page.More = true
			page.Next = &next
			break
		}
		created := time.UnixMilli(r.CreatedAt).UTC()
		item := Invitation{ID: r.ID, ConversationID: r.ConversationID, Kind: r.Kind, Title: r.Title.String, State: "pending", InviterID: r.InviterID, InviterName: r.DisplayName, InviterAvatarURL: avatarURL(r.InviterID, r.AvatarID), CreatedAt: &created}
		if r.Kind == "group" {
			item.GroupID = r.ConversationID
		}
		page.Items = append(page.Items, item)
	}
	return page, nil
}

func (s *Service) DecideInvitation(ctx context.Context, uid, id int64, decision string) (Invitation, error) {
	var result Invitation
	if id <= 0 || (decision != "accept" && decision != "decline") {
		return result, ErrInvalid
	}
	state := "accepted"
	if decision == "decline" {
		state = "declined"
	}
	err := s.db.Write(ctx, func(q *query.Queries) error {
		r, err := q.OwnInvitation(ctx, query.OwnInvitationParams{ID: id, InviteeID: uid})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if r.DissolvedAt.Valid || r.State != "pending" && r.State != state {
			return ErrInvitation
		}
		result = Invitation{ID: id, ConversationID: r.ConversationID, Kind: r.Kind, State: state, Membership: r.JoinedMembership.String}
		if r.Kind == "group" {
			result.GroupID = r.ConversationID
		}
		// A retry must never rejoin someone who has already left.
		if r.State == state {
			if state == "accepted" {
				if err := verifyMember(ctx, q, uid, r.ConversationID, r.JoinedMembership.String); err != nil {
					if errors.Is(err, ErrMember) {
						return ErrInvitation
					}
					return err
				}
			}
			return nil
		}
		var membership sql.NullString
		if decision == "accept" {
			if err := activeUser(ctx, q, r.InviterID); err != nil {
				return err
			}
			visibleFrom := r.LatestSeq + 1
			if r.Kind == "group" {
				actor, err := q.GroupActor(ctx, query.GroupActorParams{ConversationID: r.ConversationID, UserID: r.InviterID})
				if errors.Is(err, sql.ErrNoRows) {
					return ErrInvitation
				}
				if err != nil {
					return err
				}
				if actor.Role != Owner && actor.Role != Admin {
					return ErrInvitation
				}
				visibleFrom = groupHistoryStart(r.LatestSeq, actor.HistoryLimit)
				if err := cancelJoins(ctx, q, r.ConversationID, uid); err != nil {
					return err
				}
			} else if _, err := join(ctx, q, r.ConversationID, r.InviterID, r.LatestSeq, visibleFrom, Member); err != nil {
				return err
			}
			result.Membership, err = join(ctx, q, r.ConversationID, uid, r.LatestSeq, visibleFrom, Member)
			if err != nil {
				return err
			}
			membership = present(result.Membership)
		}
		if err := q.DecideInvitation(ctx, query.DecideInvitationParams{ID: id, State: state, JoinedMembership: membership, ResolvedAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}}); err != nil {
			return err
		}
		if decision == "accept" {
			return changed(ctx, q, r.ConversationID)
		}
		return nil
	})
	if err == nil {
		s.signal()
	}
	return result, err
}
