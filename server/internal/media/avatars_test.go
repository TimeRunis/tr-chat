package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/group/role"
	"github.com/TimeRunis/tr-chat/server/internal/invitation"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"github.com/google/uuid"
)

type failedUpload struct{ storage.Driver }

func (failedUpload) Put(context.Context, string, io.ReaderAt, int64) (storage.Ref, error) {
	return storage.Ref{}, errors.New("storage unavailable")
}

func avatarFixture(t *testing.T, dir string) (*storage.Stores, *bytes.Buffer) {
	t.Helper()
	cfg := storage.Config{
		Default: "local", MaxBytes: 65536, UserQuotaBytes: 65536, MaxTransfers: 2, Timeout: "1m", ReadyTTL: "1h",
		Avatars:  storage.AvatarConfig{MaxBytes: 4096, MaxEdge: 64, MaxPixels: 4096, MaxConcurrent: 1},
		Paths:    storage.PathConfig{GroupAvatar: "group-avatars/{conversationId}", TimeZone: "UTC", Avatar: "avatars/{userId}", Image: "images", Video: "videos", File: "files"},
		Backends: map[string]storage.Backend{"local": {Type: "local", Directory: "disk"}},
	}
	stores, err := storage.New(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	var input bytes.Buffer
	if err := png.Encode(&input, image.NewGray(image.Rect(0, 0, 512, 512))); err != nil {
		t.Fatal(err)
	}
	return stores, &input
}

func TestAvatarPublicationAndCleanup(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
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

	stores, input := avatarFixture(t, dir)
	files := New(db, stores, users, conversations)

	password := uuid.NewString()
	uid, err := accounts.CreateUser(ctx, "alice", "Alice", password)
	if err != nil {
		t.Fatal(err)
	}
	login := func() auth.Session {
		t.Helper()
		s, err := accounts.Login(ctx, "alice", password, auth.Device{Type: "tablet", Name: "test"})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	original := login()
	upload := func(s auth.Session) (user.User, error) {
		if err := submitAvatar(ctx, files, s, 0, "", input.Bytes()); err != nil {
			return user.User{}, err
		}
		return users.Profile(ctx, s.ID)
	}
	first, err := upload(original)
	if err != nil || first.AvatarURL == "" {
		t.Fatal(first, err)
	}
	actual := stores.Default.Driver
	stores.Default.Driver = failedUpload{actual}
	stores.Targets[stores.Default.ID] = stores.Default
	if _, err := upload(original); !errors.Is(err, ErrStorage) {
		t.Fatal(err)
	}
	paused := &pausedStorage{actual, make(chan struct{}), make(chan struct{})}
	stores.Default.Driver = paused
	stores.Targets[stores.Default.ID] = stores.Default
	done := make(chan error, 1)
	go func() { _, err := upload(original); done <- err }()
	select {
	case <-paused.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	replacement := login()
	if replacement.AvatarURL != first.AvatarURL {
		t.Fatal("failed upload changed avatar")
	}
	close(paused.proceed)
	if err := <-done; !errors.Is(err, auth.ErrExpired) {
		t.Fatal("stale session published an avatar", err)
	}
	if _, err := files.DeleteAvatar(ctx, original); !errors.Is(err, auth.ErrExpired) {
		t.Fatal(err)
	}
	current, err := users.Profile(ctx, uid)
	if err != nil || current.AvatarURL != first.AvatarURL {
		t.Fatal(current, err)
	}
	stores.Default.Driver = actual
	stores.Targets[stores.Default.ID] = stores.Default
	if _, err := files.DeleteAvatar(ctx, replacement); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if more, err := files.cleanAvatar(ctx); !more || err != nil {
			t.Fatal(more, err)
		}
	}
	if more, err := files.cleanAvatar(ctx); more || err != nil {
		t.Fatal("cleanup claimed an unexpired upload", err)
	}
	if objects, err := os.ReadDir(filepath.Join(dir, "disk", "avatars", "1")); err != nil || len(objects) != 0 {
		t.Fatal(objects, err)
	}
	stores.Quota = 1
	if _, err := upload(replacement); !errors.Is(err, ErrQuota) {
		t.Fatal("avatar quota", err)
	}
}

func TestDemotedAdminCannotPublishGroupAvatar(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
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

	stores, input := avatarFixture(t, dir)
	files := New(db, stores, users, conversations)

	login := func(name string) auth.Session {
		t.Helper()
		password := uuid.NewString()
		if _, err := accounts.CreateUser(ctx, name, name, password); err != nil {
			t.Fatal(err)
		}
		session, err := accounts.Login(ctx, name, password, auth.Device{Type: "mobile", Name: "test"})
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	owner, admin := login("owner"), login("admin")
	team, err := groups.CreateGroup(ctx, owner.ID, uuid.NewString(), "test", nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := groups.InviteMember(ctx, owner.ID, team.ID, admin.ID, team.Membership)
	if err != nil {
		t.Fatal(err)
	}
	joined, err := invitations.DecideInvitation(ctx, admin.ID, inv.ID, "accept")
	if err != nil {
		t.Fatal(err)
	}
	setRole := func(role string) error {
		_, err := groups.SetRole(ctx, owner.ID, team.ID, admin.ID, team.Membership, role)
		return err
	}
	if err := setRole(role.Admin); err != nil {
		t.Fatal(err)
	}
	upload := func(session auth.Session, membership string) (conversation.Summary, error) {
		if err := submitAvatar(ctx, files, session, team.ID, membership, input.Bytes()); err != nil {
			return conversation.Summary{}, err
		}
		return conversations.Summary(ctx, session.ID, team.ID)
	}
	first, err := upload(owner, team.Membership)
	if err != nil || first.AvatarURL == "" {
		t.Fatal(first, err)
	}
	paused := &pausedStorage{stores.Default.Driver, make(chan struct{}), make(chan struct{})}
	stores.Default.Driver = paused
	stores.Targets[stores.Default.ID] = stores.Default
	done := make(chan error, 1)
	go func() { _, err := upload(admin, joined.Membership); done <- err }()
	select {
	case <-paused.started:
	case err := <-done:
		t.Fatal("upload did not reach the storage backend", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	err = setRole(role.Member)
	close(paused.proceed)
	if uploadErr := <-done; err != nil || !errors.Is(uploadErr, group.ErrForbidden) {
		t.Fatal("demotion and publication", err, uploadErr)
	}
	current, err := conversations.Summary(ctx, owner.ID, team.ID)
	if err != nil || current.AvatarURL != first.AvatarURL {
		t.Fatal("group avatar changed after demotion", current, err)
	}
}
func submitAvatar(ctx context.Context, files *Service, s auth.Session, cid int64, mid string, data []byte) error {
	in := UploadRequest{ClientID: uuid.NewString(), Membership: mid, MediaType: "image/png", Size: int64(len(data))}
	u, err := files.BeginAvatar(ctx, s, cid, in)
	if err != nil {
		return err
	}
	_, err = files.PutAvatar(ctx, s, cid, in.ClientID, u.Destination.Ticket, Chunk{Length: in.Size, Total: in.Size, Body: bytes.NewReader(data)})
	return err
}
