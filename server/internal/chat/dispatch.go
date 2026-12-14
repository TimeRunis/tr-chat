package chat

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

type Notify func(device int64, eventID int64, kind string, created time.Time, data any)

func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run one local consumer. A crash between enqueueing a WebSocket frame and
// marking the batch done can repeat an event. History remains authoritative.
func (s *Service) Dispatch(ctx context.Context, notify Notify) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		more, err := s.dispatchBatch(ctx, notify)
		if err != nil && ctx.Err() == nil {
			slog.Error("outbox", "error", err)
		}
		if more && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-tick.C:
		}
	}
}

func (s *Service) dispatchBatch(ctx context.Context, notify Notify) (bool, error) {
	rows, err := s.db.Read.Pending(ctx, time.Now().UnixMilli())
	if err != nil || len(rows) == 0 {
		return false, err
	}
	ids := make([]int64, 0, len(rows))
	for _, e := range rows {
		ids = append(ids, e.ID)
		if e.EventType == "invitation.changed" || e.EventType == "profile.changed" {
			devices, err := s.db.Read.Devices(ctx, query.DevicesParams{UserID: e.RecipientID.Int64, ExpiresAt: time.Now().UnixMilli()})
			if err != nil {
				return false, err
			}
			key := "invitationId"
			if e.EventType == "profile.changed" {
				key = "userId"
			}
			data := map[string]string{key: strconv.FormatInt(e.ResourceID, 10)}
			if e.EventType == "invitation.changed" {
				data["state"] = e.InvitationState
			}
			for _, device := range devices {
				notify(device, e.ID, e.EventType, time.UnixMilli(e.CreatedAt).UTC(), data)
			}
			continue
		}
		if e.EventType == "read.updated" || e.EventType == "conversation.changed" {
			if err := s.dispatchPersonal(ctx, e, notify); err != nil {
				return false, err
			}
			continue
		}
		m, err := s.db.Read.ByID(ctx, e.ResourceID)
		if err != nil {
			return false, err
		}
		recipients, err := s.db.Read.Recipients(ctx, query.RecipientsParams{ConversationID: m.ConversationID, VisibleFromSeq: m.Seq, ExpiresAt: time.Now().UnixMilli()})
		if err != nil {
			return false, err
		}
		msg := messageFrom(m)
		if err := s.populateFiles(ctx, []*Message{&msg}); err != nil {
			return false, err
		}
		for _, r := range recipients {
			notify(r.DeviceID, e.ID, e.EventType, msg.CreatedAt, map[string]any{"membershipId": r.MembershipID, "message": msg})
		}
	}
	err = s.db.Write(ctx, func(q *query.Queries) error { return q.Delivered(ctx, ids) })
	return true, err
}

// Recheck membership at delivery time. Removed users only receive a cache
// invalidation for the membership that ended, even if they have since rejoined.
func (s *Service) dispatchPersonal(ctx context.Context, e query.PendingRow, notify Notify) error {
	state, err := s.db.Read.ReadState(ctx, query.ReadStateParams{ConversationID: e.ResourceID, UserID: e.RecipientID.Int64})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	active := err == nil && state.MembershipID == e.MembershipID.String
	var data any
	if e.EventType == "conversation.changed" {
		data = struct {
			ID         int64  `json:"conversationId,string"`
			Membership string `json:"membershipId"`
			Active     bool   `json:"active"`
		}{e.ResourceID, e.MembershipID.String, active}
	} else {
		if !active {
			return nil
		}
		data = receipt(e.ResourceID, state)
	}
	devices, err := s.db.Read.Devices(ctx, query.DevicesParams{UserID: e.RecipientID.Int64, ExpiresAt: time.Now().UnixMilli()})
	if err != nil {
		return err
	}
	for _, device := range devices {
		notify(device, e.ID, e.EventType, time.UnixMilli(e.CreatedAt).UTC(), data)
	}
	return nil
}
