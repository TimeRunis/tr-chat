package media

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/invitation"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"github.com/google/uuid"
)

func TestDeleteDirectCleansFilesAndUploadReservations(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	accounts := auth.New(db)
	a, err := accounts.CreateUser(ctx, "alice", "alice", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	b, err := accounts.CreateUser(ctx, "bob", "bob", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	messages := message.New(db)
	chats := conversation.New(db, messages)
	connect := func() conversation.Invitation {
		t.Helper()
		_, inv, err := chats.Direct(ctx, a, b, uuid.NewString())
		if err != nil || inv == nil {
			t.Fatal(inv, err)
		}
		joined, err := invitation.New(db).DecideInvitation(ctx, b, inv.ID, "accept")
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
	stores, _ := avatarFixture(t, dir)
	files := New(db, stores, user.New(db), chats)
	var ids []string
	upload := func(content string) Upload {
		t.Helper()
		in := UploadRequest{Membership: joined.Membership, Name: "private.txt", Size: 4, ClientID: uuid.NewString()}
		ids = append(ids, in.ClientID)
		u, err := files.BeginFile(ctx, b, cid, in)
		if err != nil {
			t.Fatal(err)
		}
		if content == "" {
			return u
		}
		next, err := files.PutFile(ctx, b, cid, in.ClientID, u.Destination.Ticket, Chunk{Body: strings.NewReader(content), Length: int64(len(content)), Total: in.Size})
		if err != nil {
			t.Fatal(err)
		}
		return next
	}

	bound := upload("sent")
	sent, err := messages.Send(ctx, b, cid, message.MessageRequest{
		Membership: joined.Membership, ClientID: uuid.NewString(), Type: "file", FileID: strconv.FormatInt(bound.ID, 10),
	})
	if err != nil {
		t.Fatal(err)
	}
	upload("idle")
	part := upload("ab")
	remote := &extendingRemote{expiry: time.Now().Add(time.Hour)}
	stores.Default = storage.Target{ID: "remote", Kind: "sharepoint", Upload: storage.TransferPolicy{Mode: storage.Direct}, Driver: remote}
	stores.Targets["remote"] = stores.Default
	upload("")
	if err := chats.DeleteDirect(ctx, a, cid, alice.Membership); err != nil {
		t.Fatal(err)
	}
	if err := messages.PopulateFiles(ctx, []*message.Message{&sent}); !errors.Is(err, core.ErrNotFound) {
		t.Fatal("stale attachment after deletion", err)
	}
	for _, id := range ids {
		file, err := db.Read.FindUpload(ctx, query.FindUploadParams{UploaderID: b, ClientUploadID: id})
		if err != nil || file.State != "deleting" || file.OriginalName != "" || file.Sha256.Valid {
			t.Fatal("missing cleanup reservation or retained file details", err)
		}
	}
	// Cleanup may finish only after the pair have renewed their friendship.
	connect()
	for range ids {
		if more, err := files.cleanOne(ctx); err != nil || !more {
			t.Fatal("missing cleanup", more, err)
		}
	}
	if !remote.deleted {
		t.Fatal("remote upload was extended instead of cancelled")
	}
	if _, err := os.Stat(files.partPath(part.Destination.Ticket)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial upload remains", err)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "disk", "files")); err != nil || len(entries) != 0 {
		t.Fatal("local objects remain", entries, err)
	}
	if used, err := db.Read.StorageUsage(ctx, b); err != nil || used != 0 {
		t.Fatal("quota not released", used, err)
	}
	for _, id := range ids {
		if _, err := db.Read.FindUpload(ctx, query.FindUploadParams{UploaderID: b, ClientUploadID: id}); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("old file record remains", err)
		}
	}
}
