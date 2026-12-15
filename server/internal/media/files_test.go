package media

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/invitation"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"github.com/google/uuid"
)

type pausedStorage struct {
	storage.Driver
	started, proceed chan struct{}
}

func (p pausedStorage) Put(ctx context.Context, key string, r io.ReaderAt, size int64) (storage.Ref, error) {
	close(p.started)
	select {
	case <-ctx.Done():
		return storage.Ref{}, ctx.Err()
	case <-p.proceed:
	}
	return p.Driver.Put(ctx, key, r, size)
}

func TestCleanupAndMembershipChangeDuringUpload(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	db, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	accounts := auth.New(db)
	messages := message.New(db)
	users := user.New(db)
	conversations := conversation.New(db, messages)
	groups := group.New(db, conversations)
	invitations := invitation.New(db)

	stores, err := storage.New(storage.Config{
		Default: "local", MaxBytes: 100, UserQuotaBytes: 200, ReadyTTL: "1h", Timeout: "1m", MaxTransfers: 2,
		Avatars:  storage.AvatarConfig{MaxBytes: 100, MaxPixels: 1000, MaxEdge: 32, MaxConcurrent: 1},
		Paths:    storage.PathConfig{GroupAvatar: "group-avatars/{conversationId}", TimeZone: "UTC", Avatar: "avatars", Image: "images", Video: "videos", File: "files/{conversationId}"},
		Backends: map[string]storage.Backend{"local": {Type: "local", Directory: "disk"}},
	}, dir)
	if err != nil {
		t.Fatal(err)
	}

	files := New(db, stores, users, conversations)
	owner, err := accounts.CreateUser(ctx, "owner", "a", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	uid, err := accounts.CreateUser(ctx, "guest", "b", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	team, err := groups.CreateGroup(ctx, owner, uuid.NewString(), "test", []int64{uid}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := conversations.Invitations(ctx, uid, 0, 10)
	if err != nil || len(inbox.Items) != 1 {
		t.Fatal(inbox, err)
	}
	joined, err := invitations.DecideInvitation(ctx, uid, inbox.Items[0].ID, "accept")
	if err != nil {
		t.Fatal(err)
	}
	in := UploadRequest{Membership: joined.Membership, Name: "x", MediaType: "text/plain", Size: 4, ClientID: uuid.NewString()}
	uploadFile := func() (Upload, error) {
		u, err := files.BeginFile(ctx, uid, team.ID, in)
		if err != nil {
			return Upload{}, err
		}
		return files.PutFile(ctx, uid, team.ID, in.ClientID, u.Destination.Ticket, Chunk{Body: strings.NewReader("data"), Length: 4, Total: 4})
	}
	stores.TTL = time.Millisecond
	ready, err := uploadFile()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := messages.Send(ctx, uid, team.ID, message.MessageRequest{Membership: in.Membership, ClientID: uuid.NewString(), Type: "file", FileID: strconv.FormatInt(ready.ID, 10)}); !errors.Is(err, message.ErrFile) {
		t.Fatal("expired file accepted", err)
	}
	if more, err := files.cleanOne(ctx); err != nil || !more {
		t.Fatal(more, err)
	}
	status, err := files.UploadStatus(ctx, uid, team.ID, in.ClientID, in.Membership)
	if err != nil || status.State != "deleted" {
		t.Fatal("expected deleted", status, err)
	}
	stores.TTL = time.Hour
	in.ClientID = uuid.NewString()
	upload, err := uploadFile()
	if err != nil {
		t.Fatal(err)
	}
	sent, err := messages.Send(ctx, uid, team.ID, message.MessageRequest{
		Membership: in.Membership, ClientID: uuid.NewString(), Type: "file", FileID: strconv.FormatInt(upload.ID, 10),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = messages.Recall(ctx, uid, team.ID, sent.ID, in.Membership); err != nil {
		t.Fatal(err)
	}
	if more, err := files.cleanOne(ctx); err != nil || !more {
		t.Fatal("recall did not schedule deletion", more, err)
	}
	if err := messages.PopulateFiles(ctx, []*message.Message{&sent}); err != nil || sent.File != nil || sent.Type != "recalled" {
		t.Fatal("stale file reference after recall", err)
	}
	if used, err := db.Read.StorageUsage(ctx, uid); err != nil || used != 0 {
		t.Fatal("quota not released", used, err)
	}
	paused := pausedStorage{stores.Default.Driver, make(chan struct{}), make(chan struct{})}
	stores.Default.Driver = paused
	stores.Targets[stores.Default.ID] = stores.Default
	in.ClientID = uuid.NewString()
	done := make(chan error, 1)
	go func() { _, err := uploadFile(); done <- err }()
	select {
	case <-paused.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	retry, err := files.BeginFile(ctx, uid, team.ID, in)
	if err != nil || retry.State != "uploading" {
		t.Fatal("expected one upload", retry, err)
	}
	if err := groups.RemoveMember(ctx, uid, team.ID, uid, in.Membership); err != nil {
		t.Fatal(err)
	}
	close(paused.proceed)
	if err := <-done; !errors.Is(err, core.ErrMember) {
		t.Fatal("stale upload published", err)
	}
	if more, err := files.cleanOne(ctx); err != nil || !more {
		t.Fatal(more, err)
	}
	if files, err := os.ReadDir(filepath.Join(dir, "disk", "files", strconv.FormatInt(team.ID, 10))); err != nil || len(files) != 0 {
		t.Fatal("leaked files", files, err)
	}
}
