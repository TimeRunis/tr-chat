package event

import (
	"strings"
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

func TestDeleteDirectWithPendingEvents(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	accounts := auth.New(db)
	messages := message.New(db)
	chats := conversation.New(db, messages)
	decisions := invitation.New(db)
	dispatcher := New(db, messages)

	a, err := accounts.CreateUser(ctx, "alice", "alice", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	password := uuid.NewString()
	b, err := accounts.CreateUser(ctx, "bob", "bob", password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Login(ctx, "bob", password, auth.Device{Name: "phone", Type: "mobile"}); err != nil {
		t.Fatal(err)
	}
	connect := func() conversation.Invitation {
		t.Helper()
		_, pending, err := chats.Direct(ctx, a, b, uuid.NewString())
		if err != nil || pending == nil {
			t.Fatal(pending, err)
		}
		joined, err := decisions.DecideInvitation(ctx, b, pending.ID, "accept")
		if err != nil {
			t.Fatal(err)
		}
		return joined
	}
	joined := connect()
	cid := joined.ConversationID
	alice, err := chats.Summary(ctx, a, cid)
	if err != nil {
		t.Fatal(err)
	}
	send := func(id int64, membership string) message.Message {
		t.Helper()
		m, err := messages.Send(ctx, b, id, message.MessageRequest{Membership: membership, ClientID: uuid.NewString(), Type: "text", Text: "test"})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := send(cid, joined.Membership)
	if _, err := messages.Edit(ctx, b, cid, m.ID, message.EditRequest{Membership: joined.Membership, Text: "edited"}); err != nil {
		t.Fatal(err)
	}
	other := send(cid, joined.Membership)
	if _, err := messages.Recall(ctx, b, cid, other.ID, joined.Membership); err != nil {
		t.Fatal(err)
	}
	if _, err := messages.MarkRead(ctx, b, cid, joined.Membership, other.Seq); err != nil {
		t.Fatal(err)
	}

	// Leave a group message and a conversation notification pending. The
	// group ID overlaps a deleted message ID in this fresh database.
	team, err := group.New(db, chats).CreateGroup(ctx, b, uuid.NewString(), "team", nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	groupMessage := send(team.ID, team.Membership)
	before, err := db.Read.Pending(ctx, time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if err := chats.DeleteDirect(ctx, a, cid, alice.Membership); err != nil {
		t.Fatal(err)
	}
	after, err := db.Read.Pending(ctx, time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range after {
		if e.EventType == "read.updated" || strings.HasPrefix(e.EventType, "message.") && e.ResourceID != groupMessage.ID {
			t.Fatal("stale event", e)
		}
	}
	// A dispatcher may already have read the old batch before the commit.
	unexpected := func(_ int64, _ int64, kind string, _ time.Time, _ any) { t.Fatal("obsolete push", kind) }
	skipped := 0
	for _, e := range before {
		if e.EventType == "read.updated" {
			if err := dispatcher.dispatchPersonal(ctx, e, unexpected); err != nil {
				t.Fatal(err)
			}
		}
		if strings.HasPrefix(e.EventType, "message.") && e.ResourceID != groupMessage.ID {
			if err := dispatcher.dispatchMessage(ctx, e, unexpected); err != nil {
				t.Fatal(err)
			}
			skipped++
		}
	}
	if skipped != 4 {
		t.Fatal("unexpected pending message count", skipped)
	}
	fresh := connect()
	for _, e := range after {
		if e.EventType == "conversation.changed" && e.MembershipID.String == joined.Membership {
			if err := dispatcher.dispatchPersonal(ctx, e, unexpected); err != nil {
				t.Fatal(err)
			}
		}
	}
	newMessage := send(cid, fresh.Membership)
	delivered := map[int64]int{}
	_, err = dispatcher.dispatchBatch(ctx, func(_ int64, _ int64, kind string, _ time.Time, data any) {
		if kind == "message.created" {
			delivered[data.(map[string]any)["message"].(message.Message).ID]++
		} else if strings.HasPrefix(kind, "message.") || kind == "read.updated" {
			t.Fatal("unexpected push", kind)
		}
	})
	if err != nil || len(delivered) != 2 || delivered[groupMessage.ID] != 1 || delivered[newMessage.ID] != 1 {
		t.Fatal(delivered, err)
	}
}
