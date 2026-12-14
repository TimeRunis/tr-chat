package chat

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/google/uuid"
)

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
	login, err := s.Login(ctx, "recipient", password, "mobile")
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
