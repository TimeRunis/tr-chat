package chat

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/google/uuid"
)

func TestPendingGroupMessagesSkipHistoricalDelivery(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	password := uuid.NewString()
	owner, err := s.CreateUser(ctx, "owner", "owner", password)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := s.CreateUser(ctx, "guest", "guest", password)
	if err != nil {
		t.Fatal(err)
	}
	login, err := s.Login(ctx, "guest", password, Device{Name: "phone", Type: "mobile"})
	if err != nil {
		t.Fatal(err)
	}
	group, err := s.CreateGroup(ctx, owner, uuid.NewString(), "test", []int64{guest}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	send := func(text string) {
		t.Helper()
		if _, err := s.Send(ctx, owner, group.ID, MessageRequest{Membership: group.Membership, ClientID: uuid.NewString(), Type: "text", Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	send("before joining")
	inbox, err := s.Invitations(ctx, guest, 0, 1)
	if err != nil || len(inbox.Items) != 1 {
		t.Fatal(inbox, err)
	}
	joined, err := s.DecideInvitation(ctx, guest, inbox.Items[0].ID, "accept")
	if err != nil {
		t.Fatal(err)
	}
	send("before rejoining")
	if err := s.RemoveMember(ctx, guest, group.ID, guest, joined.Membership); err != nil {
		t.Fatal(err)
	}
	inv, err := s.InviteMember(ctx, owner, group.ID, guest, group.Membership)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := s.DecideInvitation(ctx, guest, inv.ID, "accept")
	if err != nil {
		t.Fatal(err)
	}
	send("live")
	history, err := s.History(ctx, guest, group.ID, 0, -1, 10)
	if err != nil || len(history.Items) != 3 {
		t.Fatal(history, err)
	}
	// Dispatch only after rejoining, so all three messages are pending.
	var messages int
	_, err = s.dispatchBatch(ctx, func(device, _ int64, kind string, _ time.Time, data any) {
		if kind != "message.created" {
			return
		}
		payload := data.(map[string]any)
		if device != login.DeviceID || payload["membershipId"] != fresh.Membership || payload["message"].(Message).Seq != 3 {
			t.Fatal("unexpected push", payload)
		}
		messages++
	})
	if err != nil || messages != 1 {
		t.Fatal(messages, err)
	}
}

func TestPendingAfterRestart(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	password := uuid.NewString()
	sender, err := s.CreateUser(ctx, "Café", "sender", password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateUser(ctx, "CAFe\u0301", "duplicate", password); !errors.Is(err, ErrDuplicate) {
		t.Fatal("account normalization", err)
	}
	recipient, err := s.CreateUser(ctx, "recipient", "recipient", password)
	if err != nil {
		t.Fatal(err)
	}
	login, err := s.Login(ctx, "recipient", password, Device{Name: "phone", Type: "mobile"})
	if err != nil {
		t.Fatal(err)
	}
	_, pending, err := s.Direct(ctx, sender, recipient, uuid.NewString())
	if err != nil || pending == nil {
		t.Fatal("missing invitation", err)
	}
	if _, err := s.DecideInvitation(ctx, recipient, pending.ID, "accept"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.dispatchBatch(ctx, func(int64, int64, string, time.Time, any) {}); err != nil {
		t.Fatal(err)
	}
	a, _, err := s.Direct(ctx, sender, recipient, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := s.Direct(ctx, recipient, sender, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	// No dispatcher runs until the database is reopened.
	for _, input := range []struct {
		id     int64
		member string
	}{{sender, a.Membership}, {recipient, b.Membership}, {sender, a.Membership}, {recipient, b.Membership}} {
		if _, err = s.Send(ctx, input.id, a.ID, MessageRequest{Membership: input.member, ClientID: uuid.NewString(), Type: "text", Text: "hello"}); err != nil {
			t.Fatal(err)
		}
	}
	receipt, err := s.MarkRead(ctx, recipient, b.ID, b.Membership, 2)
	if err != nil || receipt.Unread != 1 {
		t.Fatal(receipt, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	s = New(reopened)
	var events int
	notify := func(device, eventID int64, kind string, at time.Time, data any) {
		if device != login.DeviceID || eventID < 1 {
			t.Fatal(device, eventID)
		}
		events++
	}
	if _, err := s.dispatchBatch(ctx, notify); err != nil || events != 5 {
		t.Fatal(events, err)
	}
	if more, err := s.dispatchBatch(ctx, notify); err != nil || more || events != 5 {
		t.Fatal(more, events, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.Send(cancelled, recipient, b.ID, MessageRequest{Membership: b.Membership, ClientID: uuid.NewString(), Type: "text", Text: "cancel"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
