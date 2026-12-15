package chat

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

	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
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
	s := New(db)
	stores, err := storage.New(storage.Config{
		Default: "local", MaxBytes: 100, UserQuotaBytes: 200, ReadyTTL: "1h", Timeout: "1m", MaxTransfers: 2,
		Avatars:  storage.AvatarConfig{MaxBytes: 100, MaxPixels: 1000, MaxEdge: 32, MaxConcurrent: 1},
		Paths:    storage.PathConfig{GroupAvatar: "group-avatars/{conversationId}", TimeZone: "UTC", Avatar: "avatars", Image: "images", Video: "videos", File: "files/{conversationId}"},
		Backends: map[string]storage.Backend{"local": {Type: "local", Directory: "disk"}},
	}, dir)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := s.CreateUser(ctx, "owner", "a", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	uid, err := s.CreateUser(ctx, "guest", "b", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	group, err := s.CreateGroup(ctx, owner, uuid.NewString(), "test", []int64{uid}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := s.Invitations(ctx, uid, 0, 10)
	if err != nil || len(inbox.Items) != 1 {
		t.Fatal(inbox, err)
	}
	joined, err := s.DecideInvitation(ctx, uid, inbox.Items[0].ID, "accept")
	if err != nil {
		t.Fatal(err)
	}
	in := IncomingFile{Membership: joined.Membership, Name: "x", MediaType: "text/plain", Checksum: digest("data"), Size: 4, Source: strings.NewReader("data"), ClientID: uuid.NewString()}
	stores.TTL = time.Millisecond
	ready, err := s.Upload(ctx, stores, uid, group.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := s.Send(ctx, uid, group.ID, MessageRequest{Membership: in.Membership, ClientID: uuid.NewString(), Type: "file", FileID: strconv.FormatInt(ready.ID, 10)}); !errors.Is(err, ErrFile) {
		t.Fatal("expired file accepted", err)
	}
	if more, err := s.cleanOne(ctx, stores); err != nil || !more {
		t.Fatal(more, err)
	}
	status, err := s.UploadStatus(ctx, uid, group.ID, in.ClientID, in.Membership)
	if err != nil || status.State != "deleted" {
		t.Fatal("expected deleted", status, err)
	}
	paused := pausedStorage{stores.Default.Driver, make(chan struct{}), make(chan struct{})}
	stores.Default.Driver = paused
	in.ClientID = uuid.NewString()
	done := make(chan error, 1)
	go func() { _, err := s.Upload(ctx, stores, uid, group.ID, in); done <- err }()
	select {
	case <-paused.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	retry, err := s.Upload(ctx, stores, uid, group.ID, in)
	if err != nil || retry.State != "uploading" {
		t.Fatal("expected one upload", retry, err)
	}
	if err := s.RemoveMember(ctx, uid, group.ID, uid, in.Membership); err != nil {
		t.Fatal(err)
	}
	close(paused.proceed)
	if err := <-done; !errors.Is(err, ErrMember) {
		t.Fatal("stale upload published", err)
	}
	if more, err := s.cleanOne(ctx, stores); err != nil || !more {
		t.Fatal(more, err)
	}
	if files, err := os.ReadDir(filepath.Join(dir, "disk", "files", strconv.FormatInt(group.ID, 10))); err != nil || len(files) != 0 {
		t.Fatal("leaked files", files, err)
	}
}
