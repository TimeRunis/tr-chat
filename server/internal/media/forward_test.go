package media

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/invitation"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"github.com/google/uuid"
)

type countingDeletes struct {
	storage.Driver
	calls int
}

func (d *countingDeletes) Delete(ctx context.Context, ref storage.Ref) error {
	d.calls++
	return d.Driver.Delete(ctx, ref)
}

func TestForwardCleanupAfterDirectPurgeAndMultipleRecalls(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	db, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stores, _ := avatarFixture(t, dir)
	driver := &countingDeletes{Driver: stores.Default.Driver}
	stores.Default.Driver = driver
	stores.Targets[stores.Default.ID] = stores.Default
	messages := message.New(db)
	chats := conversation.New(db, messages)
	files := New(db, stores, user.New(db), chats)
	accounts := auth.New(db)
	a, err := accounts.CreateUser(ctx, "alice", "A", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	b, err := accounts.CreateUser(ctx, "bob", "B", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	_, inv, err := chats.Direct(ctx, a, b, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	source, err := invitation.New(db).DecideInvitation(ctx, b, inv.ID, "accept")
	if err != nil {
		t.Fatal(err)
	}
	groupChat, err := group.New(db, chats).CreateGroup(ctx, a, uuid.NewString(), "target", nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	in := UploadRequest{ClientID: uuid.NewString(), Membership: source.Membership, Name: "test.txt", Size: 4}
	cid := source.ConversationID
	up, err := files.BeginFile(ctx, b, cid, in)
	if err != nil {
		t.Fatal(err)
	}
	ready, err := files.PutFile(ctx, b, cid, in.ClientID, up.Destination.Ticket, Chunk{Body: strings.NewReader("data"), Length: 4, Total: 4})
	if err != nil {
		t.Fatal(err)
	}
	_, err = messages.Send(ctx, b, cid, message.MessageRequest{
		Type: "file", FileID: strconv.FormatInt(ready.ID, 10), Membership: source.Membership, ClientID: uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	forward := func(id int64) message.Message {
		t.Helper()
		m, err := messages.ForwardFile(ctx, a, groupChat.ID, message.ForwardRequest{
			SourceFileID: strconv.FormatInt(id, 10), Membership: groupChat.Membership, ClientID: uuid.NewString(),
		}, files)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	clean := func(wantDeletes int) {
		t.Helper()
		if more, err := files.cleanOne(ctx); !more || err != nil || driver.calls != wantDeletes {
			t.Fatal("unexpected deletion", more, driver.calls, err)
		}
	}
	checkUsage := func(uid, want int64) {
		t.Helper()
		if used, err := db.Read.StorageUsage(ctx, uid); err != nil || used != want {
			t.Fatal("quota", used, err)
		}
	}

	first := forward(ready.ID)
	if err := chats.DeleteDirect(ctx, b, cid, source.Membership); err != nil {
		t.Fatal(err)
	}
	clean(0)
	checkUsage(b, 0)
	checkUsage(a, 4)
	// Forward again after removal of the original attachment row.
	second := forward(first.File.ID)
	third := forward(second.File.ID)
	checkUsage(a, 4)
	for _, msg := range []message.Message{first, second, third} {
		if _, err := messages.Recall(ctx, a, groupChat.ID, msg.ID, groupChat.Membership); err != nil {
			t.Fatal(err)
		}
		if msg.ID == first.ID {
			clean(0)
			content, err := files.Download(ctx, a, third.File.ID, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(content.Body)
			content.Body.Close()
			if err != nil || string(data) != "data" {
				t.Fatal("lost shared content", err)
			}
		}
	}
	// Both remaining references are pending cleanup. Only the last one deletes the object.
	clean(0)
	checkUsage(a, 4)
	clean(1)
	checkUsage(a, 0)
	if entries, err := os.ReadDir(filepath.Join(dir, "disk", "files")); err != nil || len(entries) != 0 {
		t.Fatal("orphaned object", entries, err)
	}
}
