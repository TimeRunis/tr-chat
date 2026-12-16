package event

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

type Dispatcher struct {
	db       *store.DB
	messages *message.Service
}

func New(db *store.DB, messages *message.Service) *Dispatcher {
	return &Dispatcher{db: db, messages: messages}
}

type Notify func(device int64, eventID int64, kind string, created time.Time, data any)

// Run one local consumer. A crash between enqueueing a WebSocket frame and
// marking the batch done can repeat an event. History remains authoritative.
func (s *Dispatcher) Dispatch(ctx context.Context, notify Notify) {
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
		case <-s.db.Events():
		case <-tick.C:
		}
	}
}

func (s *Dispatcher) dispatchBatch(ctx context.Context, notify Notify) (bool, error) {
	rows, err := s.db.Read.Pending(ctx, time.Now().UnixMilli())
	if err != nil || len(rows) == 0 {
		return false, err
	}
	ids := make([]int64, 0, len(rows))
	for _, e := range rows {
		ids = append(ids, e.ID)
		switch e.EventType {
		case "message.created", "message.edited", "message.recalled", "message.file_invalidated":
			if err := s.dispatchMessage(ctx, e, notify); err != nil {
				return false, err
			}
		default:
			if err := s.dispatchPersonal(ctx, e, notify); err != nil {
				return false, err
			}
		}
	}
	err = s.db.Write(ctx, func(q *query.Queries) error { return q.Delivered(ctx, ids) })
	return true, err
}

func (s *Dispatcher) dispatchMessage(ctx context.Context, e query.PendingRow, notify Notify) error {
	m, err := s.db.Read.ByID(ctx, e.ResourceID)
	// A direct deletion may have committed after Pending loaded this batch.
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// A queued creation or edit must never republish a recalled message.
	if m.RecalledAt.Valid && e.EventType != "message.recalled" {
		return nil
	}
	params := query.RecipientsParams{ConversationID: m.ConversationID, MessageSeq: m.Seq, ExpiresAt: time.Now().UnixMilli()}
	if e.EventType != "message.created" {
		params.IsChange = 1
	}
	recipients, err := s.db.Read.Recipients(ctx, params)
	if err != nil {
		return err
	}
	msg := message.FromRow(m)
	if err := s.messages.PopulateFiles(ctx, []*message.Message{&msg}); err != nil {
		if errors.Is(err, core.ErrNotFound) {
			return nil
		}
		return err
	}
	if msg.RecalledAt != nil && e.EventType != "message.recalled" {
		return nil
	}
	for _, r := range recipients {
		notify(r.DeviceID, e.ID, e.EventType, time.UnixMilli(e.CreatedAt).UTC(), map[string]any{"membershipId": r.MembershipID, "message": msg})
	}
	return nil
}

// Recheck management rights and membership at delivery time. Group notices
// never carry the request message or the private review remark.
func (s *Dispatcher) dispatchPersonal(ctx context.Context, e query.PendingRow, notify Notify) error {
	var data any
	id := strconv.FormatInt(e.ResourceID, 10)
	switch e.EventType {
	case "invitation.changed":
		data = map[string]string{"invitationId": id, "state": e.InvitationState}
	case "profile.changed":
		data = map[string]string{"userId": id}
	case "join_request.changed":
		notice, err := s.db.Read.JoinNotice(ctx, query.JoinNoticeParams{ID: e.ResourceID, Uid: e.RecipientID.Int64, Membership: e.MembershipID.String})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		data = map[string]string{"joinRequestId": id, "groupId": strconv.FormatInt(notice.ConversationID, 10), "state": notice.State}
	case "read.updated", "conversation.changed":
		state, err := s.db.Read.ReadState(ctx, query.ReadStateParams{ConversationID: e.ResourceID, UserID: e.RecipientID.Int64})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// Never turn a delayed read-only refresh into a removal after rejoining.
		if err == nil && state.MembershipID != e.MembershipID.String {
			return nil
		}
		active := err == nil
		if e.EventType == "conversation.changed" {
			data = struct {
				ID         int64  `json:"conversationId,string"`
				Membership string `json:"membershipId"`
				Active     bool   `json:"active"`
				ReadOnly   bool   `json:"readOnly,omitempty"`
			}{e.ResourceID, e.MembershipID.String, active, active && state.ReadOnly}
		} else {
			if !active || state.ReadOnly {
				return nil
			}
			data = message.NewReceipt(e.ResourceID, state)
		}
	default:
		return nil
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
