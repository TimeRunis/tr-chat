package conversation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group/role"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
)

// Direct returns an active conversation or a request awaiting the peer's decision.
func (s *Service) Direct(ctx context.Context, uid, peer int64, requestID string) (Summary, *Invitation, error) {
	if uid == peer || peer < 1 || !core.ValidUUID(requestID) {
		return Summary{}, nil, core.ErrInvalid
	}
	key := sql.NullString{String: fmt.Sprintf("%d/%d", min(uid, peer), max(uid, peer)), Valid: true}
	rid := sql.NullString{String: requestID, Valid: true}
	var cid int64
	var pending *Invitation
	err := s.db.WriteEvent(ctx, func(q *query.Queries) error {
		if err := user.RequireActive(ctx, q, peer); err != nil {
			return err
		}
		prior, err := q.CreatedConversation(ctx, query.CreatedConversationParams{CreatorID: uid, ClientRequestID: requestID})
		if err == nil && prior.DirectKey != key {
			return core.ErrConflict
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		prev, err := q.PreviousInvitation(ctx, query.PreviousInvitationParams{InviterID: uid, ClientRequestID: rid})
		if err == nil && prev.InviteeID != peer {
			return core.ErrConflict
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := time.Now().UnixMilli()
		cid, err = q.DirectID(ctx, key)
		if errors.Is(err, sql.ErrNoRows) {
			if err = q.CreateDirect(ctx, query.CreateDirectParams{CreatorID: uid, ClientRequestID: requestID, DirectKey: key, CreatedAt: now, LastActivityAt: now}); err != nil {
				return err
			}
			cid, err = q.DirectID(ctx, key)
		}
		if err != nil {
			return err
		}
		member, err := q.Member(ctx, query.MemberParams{ConversationID: cid, UserID: uid})
		if err == nil && !member.ReadOnly {
			return nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		pending = &Invitation{Kind: "direct", ConversationID: cid, State: "pending", InviteeID: peer}
		if prev.ID != 0 {
			if prev.State == "accepted" {
				return core.ErrInvitation
			}
			pending.ID = prev.ID
			pending.State = prev.State
			return nil
		}
		existing, err := q.DirectPending(ctx, cid)
		if err == nil {
			pending.ID = existing.ID
			pending.InviteeID = existing.InviteeID
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err = q.CreateInvitation(ctx, query.CreateInvitationParams{ConversationID: cid, InviterID: uid, InviteeID: peer, CreatedAt: now, ClientRequestID: rid}); err != nil {
			return err
		}
		pending.ID, err = q.PendingInvitation(ctx, query.PendingInvitationParams{ConversationID: cid, InviteeID: peer})
		return err
	})
	if err != nil {
		return Summary{}, nil, err
	}
	if pending != nil {
		return Summary{}, pending, nil
	}
	summary, err := s.Summary(ctx, uid, cid)
	return summary, nil, err
}

// DeleteDirect clears shared history, but only removes the caller's list entry.
// Snapshot both memberships before changing the peer to read-only.
func (s *Service) DeleteDirect(ctx context.Context, uid, cid int64, membership string) error {
	if cid < 1 || !core.ValidUUID(membership) {
		return core.ErrInvalid
	}
	return s.db.WriteEvent(ctx, func(q *query.Queries) error {
		party, err := q.DirectParty(ctx, query.DirectPartyParams{ConversationID: cid, UserID: uid, MembershipID: membership})
		if errors.Is(err, sql.ErrNoRows) {
			return core.ErrMember
		}
		// Retrying a successful delete cannot cancel a subsequent invitation.
		if err != nil || party.Active == 0 {
			return err
		}
		if err := Changed(ctx, q, cid); err != nil {
			return err
		}
		if err := q.CancelInvitations(ctx, query.CancelInvitationsParams{ConversationID: cid, Actor: 0, ResolvedAt: store.Millis(time.Now())}); err != nil {
			return err
		}
		// Resolve message IDs before deleting the rows. Object I/O stays with
		// the retryable file cleaner, outside this write transaction.
		if err := q.PurgeDirectEvents(ctx, cid); err != nil {
			return err
		}
		if err := q.PurgeDirectMessages(ctx, cid); err != nil {
			return err
		}
		if err := q.PurgeDeletedDirectFiles(ctx, cid); err != nil {
			return err
		}
		if err := q.RetireDirectFiles(ctx, cid); err != nil {
			return err
		}
		// Preserve sequence numbers already used in the peer's local cache.
		return q.RemoveDirect(ctx, query.RemoveDirectParams{Cid: cid, Actor: uid, Latest: party.LatestSeq})
	})
}

// Renewed consent starts fresh memberships at the same history boundary.
func JoinDirect(ctx context.Context, q *query.Queries, cid, uid, latest int64) (string, error) {
	return Join(ctx, q, cid, uid, latest, latest+1, role.Member)
}
