package group

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group/role"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
)

// Invitations, direct joins and approvals freeze the same history window at entry.
func groupHistoryStart(latest int64, limit sql.NullInt64) int64 {
	if limit.Valid {
		return max(1, latest-limit.Int64+1)
	}
	return 1
}

func admit(ctx context.Context, q *query.Queries, uid, cid, latest int64, limit sql.NullInt64) (string, error) {
	if err := user.RequireActive(ctx, q, uid); err != nil {
		return "", err
	}
	return conversation.Join(ctx, q, cid, uid, latest, groupHistoryStart(latest, limit), role.Member)
}

func (s *Service) JoinGroup(ctx context.Context, uid, cid int64, clientID, message string) (JoinRequest, error) {
	message = strings.TrimSpace(message)
	if !core.ValidUUID(clientID) || !validJoinText(message) {
		return JoinRequest{}, core.ErrInvalid
	}
	var result JoinRequest
	err := s.db.WriteEvent(ctx, func(q *query.Queries) error {
		group, err := joinTarget(ctx, q, uid, cid)
		if err != nil {
			return err
		}
		prior, err := q.PreviousJoin(ctx, query.PreviousJoinParams{ApplicantID: uid, ClientRequestID: clientID})
		if err == nil {
			if prior.ConversationID != cid || prior.Message != message {
				return core.ErrConflict
			}
			if prior.JoinedMembership.Valid && prior.JoinedMembership != group.MembershipID {
				return ErrJoinClosed
			}
			result = joinResult(prior)
			result.Membership = prior.JoinedMembership.String
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if group.MembershipID.Valid {
			return core.ErrAlreadyMember
		}
		if group.PendingID.Valid {
			return ErrJoinPending
		}
		now := time.Now()
		in := query.InsertJoinParams{ConversationID: cid, ApplicantID: uid, ClientRequestID: clientID,
			Message: message, State: "pending", CreatedAt: now.UnixMilli()}
		if group.JoinPolicy == JoinOpen {
			membership, err := admit(ctx, q, uid, cid, group.LatestSeq, group.HistoryLimit)
			if err != nil {
				return err
			}
			in.JoinedMembership = store.Present(membership)
			in.State, in.ResolvedAt = "approved", store.Millis(now)
			if err := q.CancelGroupInvite(ctx, query.CancelGroupInviteParams{ConversationID: cid, InviteeID: uid, ResolvedAt: in.ResolvedAt}); err != nil {
				return err
			}
		}
		row, err := q.InsertJoin(ctx, in)
		if err != nil {
			return err
		}
		result = joinResult(row)
		if row.JoinedMembership.Valid {
			result.Membership = row.JoinedMembership.String
			return conversation.Changed(ctx, q, cid)
		}
		return nil
	})
	return result, err
}

func (s *Service) ReviewJoin(ctx context.Context, uid, cid, id int64, membership, decision, remark string) (JoinRequest, error) {
	remark = strings.TrimSpace(remark)
	if id <= 0 || (decision != "approve" && decision != "reject") || !validJoinText(remark) {
		return JoinRequest{}, core.ErrInvalid
	}
	state := "rejected"
	if decision == "approve" {
		state = "approved"
	}
	var result JoinRequest
	err := s.editGroup(ctx, uid, cid, membership, reviewJoin, func(q *query.Queries, actor query.GroupActorRow) error {
		row, err := q.ReviewTarget(ctx, query.ReviewTargetParams{ConversationID: cid, ID: id})
		if errors.Is(err, sql.ErrNoRows) {
			return core.ErrNotFound
		}
		if err != nil {
			return err
		}
		if row.State != "pending" {
			if row.ReviewerID.Int64 != uid || row.State != state || row.Remark != remark {
				return ErrJoinClosed
			}
			result = joinResult(row)
			return nil
		}
		update := query.ResolveJoinParams{ID: id, State: state, Remark: remark, ReviewerID: sql.NullInt64{Int64: uid, Valid: true}, ResolvedAt: store.Millis(time.Now())}
		if state == "approved" {
			membership, err := admit(ctx, q, row.ApplicantID, cid, actor.LatestSeq, actor.HistoryLimit)
			if err != nil {
				return err
			}
			update.JoinedMembership = store.Present(membership)
		}
		// An older invitation cannot override a manager's latest decision.
		if err := q.CancelGroupInvite(ctx, query.CancelGroupInviteParams{ConversationID: cid, InviteeID: row.ApplicantID, ResolvedAt: update.ResolvedAt}); err != nil {
			return err
		}
		row, err = q.ResolveJoin(ctx, update)
		if err != nil {
			return err
		}
		result = joinResult(row)
		if state == "approved" {
			return conversation.Changed(ctx, q, cid)
		}
		return nil
	})
	return result, err
}
