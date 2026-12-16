package media

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"github.com/google/uuid"
)

type retentionDriver struct {
	*countingDeletes
	probes                int
	failProbe, failDelete bool
}

func (d *retentionDriver) Exists(ctx context.Context, ref storage.Ref) (bool, error) {
	d.probes++
	if d.failProbe {
		return false, context.DeadlineExceeded
	}
	return d.Driver.(storage.ExistenceDriver).Exists(ctx, ref)
}

func (d *retentionDriver) Delete(ctx context.Context, ref storage.Ref) error {
	if d.failDelete {
		return context.DeadlineExceeded
	}
	return d.countingDeletes.Delete(ctx, ref)
}

func TestRetentionBatchAndExpiry(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	db, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stores, avatar := avatarFixture(t, dir)
	driver := &retentionDriver{countingDeletes: &countingDeletes{Driver: stores.Default.Driver}}
	stores.Default.Driver = driver
	stores.Targets[stores.Default.ID] = stores.Default
	messages := message.New(db)
	chats := conversation.New(db, messages)
	files := New(db, stores, user.New(db), chats)
	accounts := auth.New(db)
	password := uuid.NewString()
	uid, err := accounts.CreateUser(ctx, "alice", "A", password)
	if err != nil {
		t.Fatal(err)
	}
	session, err := accounts.Login(ctx, "alice", password, auth.Device{Type: "mobile", Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := submitAvatar(ctx, files, session, 0, "", avatar.Bytes()); err != nil {
		t.Fatal(err)
	}
	chat, err := group.New(db, chats).CreateGroup(ctx, uid, uuid.NewString(), "group", nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	send := func() query.Attachment {
		t.Helper()
		req := UploadRequest{ClientID: uuid.NewString(), Membership: chat.Membership, Name: "file.txt", Size: 4}
		up, err := files.BeginFile(ctx, uid, chat.ID, req)
		if err != nil {
			t.Fatal(err)
		}
		ready, err := files.PutFile(ctx, uid, chat.ID, req.ClientID, up.Destination.Ticket, Chunk{Body: strings.NewReader("test"), Length: 4, Total: 4})
		if err != nil {
			t.Fatal(err)
		}
		_, err = messages.Send(ctx, uid, chat.ID, message.MessageRequest{Type: "file", FileID: strconv.FormatInt(ready.ID, 10), Membership: chat.Membership, ClientID: uuid.NewString()})
		if err != nil {
			t.Fatal(err)
		}
		a, err := visibleFile(ctx, db.Read, uid, ready.ID)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	usage := func(size int64) {
		t.Helper()
		got, err := db.Read.StorageUsage(ctx, uid)
		if err != nil || got != int64(avatar.Len())+size {
			t.Fatal(got, size, err)
		}
	}
	run := func(now time.Time, want retentionStats) {
		t.Helper()
		if got, err := files.runRetention(ctx, now); err != nil || got != want {
			t.Fatal(got, want, err)
		}
	}
	first, second, original := send(), send(), send()
	expiry := time.UnixMilli(original.CreatedAt).Add(24 * time.Hour)
	for _, item := range []query.Attachment{first, second} {
		_, ref, err := locateObject(stores, item.StorageConfigID, item.Provider, item.ObjectRef)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, "disk", ref.Key)); err != nil {
			t.Fatal(err)
		}
	}
	last := original
	for range 2 {
		fwd, err := messages.ForwardFile(ctx, uid, chat.ID, message.ForwardRequest{
			SourceFileID: strconv.FormatInt(last.ID, 10), Membership: chat.Membership, ClientID: uuid.NewString(),
		}, files)
		if err != nil {
			t.Fatal(err)
		}
		last, err = visibleFile(ctx, db.Read, uid, fwd.File.ID)
		if err != nil || last.CreatedAt != original.CreatedAt {
			t.Fatal("forward changed the original upload time", err)
		}
	}
	usage(12)
	run(expiry, retentionStats{})
	stores.Retention = storage.RetentionConfig{CheckMissing: true, BatchSize: 1, RunAt: "03:00"}
	driver.failProbe = true
	run(expiry, retentionStats{objects: 3, failed: 3})
	usage(12)
	driver.failProbe = false
	run(expiry, retentionStats{objects: 3, missing: 2})
	usage(4)
	if driver.probes != 6 || driver.calls != 0 {
		t.Fatal("checked forwarded object twice or tried to delete missing files", driver.probes, driver.calls)
	}
	stores.Retention.CheckMissing, stores.Retention.KeepDays = false, 1
	run(expiry.Add(-time.Millisecond), retentionStats{})
	run(expiry, retentionStats{objects: 1, expired: 1})
	run(expiry, retentionStats{})
	if driver.probes != 6 {
		t.Fatal("expiry-only pass contacted storage")
	}
	if _, err := files.Download(ctx, uid, last.ID, false, nil); !errors.Is(err, ErrFileInvalid) {
		t.Fatal(err)
	}
	changes, err := messages.Changes(ctx, uid, chat.ID, 0, 10)
	if err != nil || len(changes.Items) != 5 {
		t.Fatal(changes, err)
	}
	for i, msg := range changes.Items {
		if msg.ChangeSeq != int64(i+1) || !msg.File.IsInvalid || msg.EditedAt != nil {
			t.Fatal(msg)
		}
	}
	for range 2 {
		if more, err := files.cleanOne(ctx); !more || err != nil || driver.calls != 0 {
			t.Fatal(more, err, driver.calls)
		}
	}
	usage(4)
	driver.failDelete = true
	if more, err := files.cleanOne(ctx); !more || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(more, err)
	}
	usage(4)
	// A recall during a retry must not reset the active cleanup lease.
	if _, err := messages.Recall(ctx, uid, chat.ID, changes.Items[4].ID, chat.Membership); err != nil {
		t.Fatal(err)
	}
	driver.failDelete = false
	if more, err := files.cleanOne(ctx); more || err != nil {
		t.Fatal("retry before lease ended", err)
	}
	if more, err := files.cleanOneAt(ctx, time.Now().Add(3*time.Minute)); !more || err != nil || driver.calls != 1 {
		t.Fatal("retry failed", more, err, driver.calls)
	}
	usage(0)
	if entries, err := os.ReadDir(filepath.Join(dir, "disk", "files")); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}
