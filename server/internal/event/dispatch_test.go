package event

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/invitation"
	"github.com/TimeRunis/tr-chat/server/internal/message"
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
	accounts := auth.New(db)
	messages := message.New(db)
	conversations := conversation.New(db, messages)
	groups := group.New(db, conversations)
	invitations := invitation.New(db)
	dispatcher := New(db, messages)

	password := uuid.NewString()
	owner, err := accounts.CreateUser(ctx, "owner", "owner", password)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := accounts.CreateUser(ctx, "guest", "guest", password)
	if err != nil {
		t.Fatal(err)
	}
	login, err := accounts.Login(ctx, "guest", password, auth.Device{Name: "phone", Type: "mobile"})
	if err != nil {
		t.Fatal(err)
	}
	team, err := groups.CreateGroup(ctx, owner, uuid.NewString(), "test", []int64{guest}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	send := func(text string) message.Message {
		t.Helper()
		sent, err := messages.Send(ctx, owner, team.ID, message.MessageRequest{Membership: team.Membership, ClientID: uuid.NewString(), Type: "text", Text: text})
		if err != nil {
			t.Fatal(err)
		}
		return sent
	}
	first := send("before joining")
	inbox, err := conversations.Invitations(ctx, guest, 0, 1)
	if err != nil || len(inbox.Items) != 1 {
		t.Fatal(inbox, err)
	}
	joined, err := invitations.DecideInvitation(ctx, guest, inbox.Items[0].ID, "accept")
	if err != nil {
		t.Fatal(err)
	}
	send("before rejoining")
	if err := groups.RemoveMember(ctx, guest, team.ID, guest, joined.Membership); err != nil {
		t.Fatal(err)
	}
	inv, err := groups.InviteMember(ctx, owner, team.ID, guest, team.Membership)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := invitations.DecideInvitation(ctx, guest, inv.ID, "accept")
	if err != nil {
		t.Fatal(err)
	}
	send("live")
	if _, err := messages.Edit(ctx, owner, team.ID, first.ID, message.EditRequest{Membership: team.Membership, Text: "updated history"}); err != nil {
		t.Fatal(err)
	}
	history, err := messages.History(ctx, guest, team.ID, 0, -1, 10)
	if err != nil || len(history.Items) != 3 {
		t.Fatal(history, err)
	}
	// Dispatch only after rejoining, so all three messages are pending.
	var delivered, edited, recalled int
	removed := send("never deliver")
	if _, err := messages.Recall(ctx, owner, team.ID, removed.ID, team.Membership); err != nil {
		t.Fatal(err)
	}
	_, err = dispatcher.dispatchBatch(ctx, func(device, _ int64, kind string, _ time.Time, data any) {
		switch kind {
		case "message.edited":
			msg := data.(map[string]any)["message"].(message.Message)
			if msg.ID != first.ID || msg.Text != "updated history" {
				t.Fatal(msg)
			}
			edited++
			return
		case "message.recalled":
			msg := data.(map[string]any)["message"].(message.Message)
			if msg.ID != removed.ID || msg.Text != "" || msg.Type != "recalled" {
				t.Fatal(msg)
			}
			recalled++
			return
		case "message.created":
		default:
			return
		}
		payload := data.(map[string]any)
		if device != login.DeviceID || payload["membershipId"] != fresh.Membership || payload["message"].(message.Message).Seq != 3 {
			t.Fatal("unexpected push", payload)
		}
		delivered++
	})
	if err != nil || delivered != 1 || edited != 1 || recalled != 1 {
		t.Fatal(delivered, edited, recalled, err)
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
	accounts := auth.New(db)
	messages := message.New(db)
	conversations := conversation.New(db, messages)
	invitations := invitation.New(db)
	dispatcher := New(db, messages)

	password := uuid.NewString()
	sender, err := accounts.CreateUser(ctx, "Café", "sender", password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = accounts.CreateUser(ctx, "CAFe\u0301", "duplicate", password); !errors.Is(err, auth.ErrDuplicate) {
		t.Fatal("account normalization", err)
	}
	recipient, err := accounts.CreateUser(ctx, "recipient", "recipient", password)
	if err != nil {
		t.Fatal(err)
	}
	login, err := accounts.Login(ctx, "recipient", password, auth.Device{Name: "phone", Type: "mobile"})
	if err != nil {
		t.Fatal(err)
	}
	_, pending, err := conversations.Direct(ctx, sender, recipient, uuid.NewString())
	if err != nil || pending == nil {
		t.Fatal("missing invitation", err)
	}
	if _, err := invitations.DecideInvitation(ctx, recipient, pending.ID, "accept"); err != nil {
		t.Fatal(err)
	}
	if _, err := dispatcher.dispatchBatch(ctx, func(int64, int64, string, time.Time, any) {}); err != nil {
		t.Fatal(err)
	}
	a, _, err := conversations.Direct(ctx, sender, recipient, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := conversations.Direct(ctx, recipient, sender, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	// No dispatcher runs until the database is reopened.
	for _, input := range []struct {
		id     int64
		member string
	}{{sender, a.Membership}, {recipient, b.Membership}, {sender, a.Membership}, {recipient, b.Membership}} {
		if _, err = messages.Send(ctx, input.id, a.ID, message.MessageRequest{Membership: input.member, ClientID: uuid.NewString(), Type: "text", Text: "hello"}); err != nil {
			t.Fatal(err)
		}
	}
	receipt, err := messages.MarkRead(ctx, recipient, b.ID, b.Membership, 2)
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
	messages = message.New(reopened)
	dispatcher = New(reopened, messages)
	var events int
	notify := func(device, eventID int64, kind string, at time.Time, data any) {
		if device != login.DeviceID || eventID < 1 {
			t.Fatal(device, eventID)
		}
		events++
	}
	if _, err := dispatcher.dispatchBatch(ctx, notify); err != nil || events != 5 {
		t.Fatal(events, err)
	}
	if more, err := dispatcher.dispatchBatch(ctx, notify); err != nil || more || events != 5 {
		t.Fatal(more, events, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := messages.Send(cancelled, recipient, b.ID, message.MessageRequest{Membership: b.Membership, ClientID: uuid.NewString(), Type: "text", Text: "cancel"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
