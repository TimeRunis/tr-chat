package chat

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

	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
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
	if err := png.Encode(&input, image.NewGray(image.Rect(0, 0, 64, 64))); err != nil {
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
	svc := New(db)
	stores, input := avatarFixture(t, dir)
	password := uuid.NewString()
	uid, err := svc.CreateUser(ctx, "alice", "Alice", password)
	if err != nil {
		t.Fatal(err)
	}
	login := func() Session {
		t.Helper()
		s, err := svc.Login(ctx, "alice", password, Device{Type: "tablet", Name: "test"})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	original := login()
	upload := func(s Session) (User, error) {
		return svc.UploadAvatar(ctx, stores, s, bytes.NewReader(input.Bytes()), int64(input.Len()))
	}
	first, err := upload(original)
	if err != nil || first.AvatarURL == "" {
		t.Fatal(first, err)
	}
	actual := stores.Default.Driver
	stores.Default.Driver = failedUpload{actual}
	if _, err := upload(original); !errors.Is(err, ErrStorage) {
		t.Fatal(err)
	}
	paused := &pausedStorage{actual, make(chan struct{}), make(chan struct{})}
	stores.Default.Driver = paused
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
	if err := <-done; !errors.Is(err, ErrExpired) {
		t.Fatal("stale session published an avatar", err)
	}
	if _, err := svc.DeleteAvatar(ctx, original); !errors.Is(err, ErrExpired) {
		t.Fatal(err)
	}
	current, err := svc.Profile(ctx, uid)
	if err != nil || current.AvatarURL != first.AvatarURL {
		t.Fatal(current, err)
	}
	stores.Default.Driver = actual
	if _, err := svc.DeleteAvatar(ctx, replacement); err != nil {
		t.Fatal(err)
	}
	if more, err := svc.cleanAvatar(ctx, stores); !more || err != nil {
		t.Fatal(more, err)
	}
	if more, err := svc.cleanAvatar(ctx, stores); more || err != nil {
		t.Fatal("cleanup claimed an unexpired upload", err)
	}
	if objects, err := os.ReadDir(filepath.Join(dir, "disk", "avatars", "1")); err != nil || len(objects) != 1 || objects[0].IsDir() {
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
	svc := New(db)
	stores, input := avatarFixture(t, dir)
	login := func(name string) Session {
		t.Helper()
		password := uuid.NewString()
		if _, err := svc.CreateUser(ctx, name, name, password); err != nil {
			t.Fatal(err)
		}
		session, err := svc.Login(ctx, name, password, Device{Type: "mobile", Name: "test"})
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	owner, admin := login("owner"), login("admin")
	group, err := svc.CreateGroup(ctx, owner.ID, uuid.NewString(), "test", nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := svc.InviteMember(ctx, owner.ID, group.ID, admin.ID, group.Membership)
	if err != nil {
		t.Fatal(err)
	}
	joined, err := svc.DecideInvitation(ctx, admin.ID, inv.ID, "accept")
	if err != nil {
		t.Fatal(err)
	}
	setRole := func(role string) error {
		_, err := svc.SetRole(ctx, owner.ID, group.ID, admin.ID, group.Membership, role)
		return err
	}
	if err := setRole(Admin); err != nil {
		t.Fatal(err)
	}
	upload := func(session Session, membership string) (Summary, error) {
		return svc.UploadGroupAvatar(ctx, stores, session, group.ID, membership, bytes.NewReader(input.Bytes()), int64(input.Len()))
	}
	first, err := upload(owner, group.Membership)
	if err != nil || first.AvatarURL == "" {
		t.Fatal(first, err)
	}
	paused := &pausedStorage{stores.Default.Driver, make(chan struct{}), make(chan struct{})}
	stores.Default.Driver = paused
	done := make(chan error, 1)
	go func() { _, err := upload(admin, joined.Membership); done <- err }()
	select {
	case <-paused.started:
	case err := <-done:
		t.Fatal("upload did not reach the storage backend", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	err = setRole(Member)
	close(paused.proceed)
	if uploadErr := <-done; err != nil || !errors.Is(uploadErr, ErrForbidden) {
		t.Fatal("demotion and publication", err, uploadErr)
	}
	current, err := svc.summary(ctx, owner.ID, group.ID)
	if err != nil || current.AvatarURL != first.AvatarURL {
		t.Fatal("group avatar changed after demotion", current, err)
	}
}
