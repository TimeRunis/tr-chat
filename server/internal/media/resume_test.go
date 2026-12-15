package media

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"github.com/google/uuid"
)

type extendingRemote struct {
	storage.DirectDriver
	expiry  time.Time
	deleted bool
}

func (d *extendingRemote) Begin(ctx context.Context, key string) (storage.UploadSession, error) {
	return storage.UploadSession{URL: "https://remote.example/session", ExpiresAt: d.expiry, ChunkSize: storage.ChunkSize}, nil
}
func (d *extendingRemote) Progress(ctx context.Context, session storage.UploadSession, size int64) (int64, time.Time, error) {
	return 2, d.expiry, nil
}
func (d *extendingRemote) Delete(ctx context.Context, ref storage.Ref) error {
	d.deleted = true
	return nil
}

func TestResumeCleanupAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	db, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	accounts := auth.New(db)
	uid, err := accounts.CreateUser(ctx, "owner", "owner", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	chats := conversation.New(db, message.New(db))
	team, err := group.New(db, chats).CreateGroup(ctx, uid, uuid.NewString(), "group", nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	stores, _ := avatarFixture(t, dir)
	files := New(db, stores, user.New(db), chats)
	in := UploadRequest{Membership: team.Membership, Name: "test", Size: 5, ClientID: uuid.NewString()}
	begin := func() Upload {
		t.Helper()
		u, err := files.BeginFile(ctx, uid, team.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	u := begin()
	ticket := u.Destination.Ticket
	put := func(body io.Reader) error {
		_, err := files.PutFile(ctx, uid, team.ID, in.ClientID, ticket, Chunk{Start: 0, Length: 3, Total: 5, Body: body})
		return err
	}
	if err := put(strings.NewReader("ab")); !errors.Is(err, core.ErrInvalid) || begin().Destination.Offset != 0 {
		t.Fatal("partial fragment acknowledged", err)
	}
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	done := make(chan error, 1)
	go func() { done <- put(r) }()
	if _, err = w.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	if err := put(strings.NewReader("bad")); !errors.Is(err, store.ErrBusy) {
		t.Fatal("concurrent fragment accepted", err)
	}
	if _, err = w.Write([]byte("bc")); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || begin().Destination.Offset != 3 {
		t.Fatal(err)
	}
	orphan := files.partPath(uuid.NewString())
	if err = os.WriteFile(orphan, []byte("orphan"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = files.cleanOrphanParts(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("orphan remains", err)
	}
	if data, err := os.ReadFile(files.partPath(ticket)); err != nil || string(data) != "abc" {
		t.Fatal("active fragment lost", err)
	}

	// Accelerate expiry only for this test, without slowing down the suite.
	stores.ResumeTTL = 100 * time.Millisecond
	if _, err = files.PutFile(ctx, uid, team.ID, in.ClientID, ticket, Chunk{Start: 3, Length: 1, Total: 5, Body: strings.NewReader("d")}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	if _, err = files.CompleteFile(ctx, uid, team.ID, in.ClientID); !errors.Is(err, message.ErrFile) {
		t.Fatal(err)
	}
	if ok, err := files.cleanOne(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err = os.Stat(files.partPath(ticket)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if used, err := db.Read.StorageUsage(ctx, uid); err != nil || used != 0 {
		t.Fatal("expired quota", used, err)
	}

	// A direct client can extend its session without contacting the chat server.
	d := &extendingRemote{expiry: time.Now().Add(50 * time.Millisecond)}
	stores.Default.Kind = "sharepoint"
	stores.Default.Upload.Mode = storage.Direct
	stores.Default.Driver = d
	stores.Targets[stores.Default.ID] = stores.Default
	in.ClientID = uuid.NewString()
	direct := begin()
	d.expiry = time.Now().Add(time.Hour)
	time.Sleep(170 * time.Millisecond)
	if ok, err := files.cleanOne(ctx); err != nil || !ok || d.deleted {
		t.Fatal("active session deleted", ok, err)
	}
	if retry := begin(); retry.ID != direct.ID || retry.Destination.Offset != 2 || !retry.Destination.ExpiresAt.Equal(d.expiry) {
		t.Fatal(retry)
	}
}
