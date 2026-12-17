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
	"strconv"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"github.com/google/uuid"
)

// Interleave a second save after the copy but before the first publication.
type stickerDriver struct {
	*retentionDriver
	afterPut func()
}

func (d *stickerDriver) Put(ctx context.Context, key string, src io.ReaderAt, size int64) (storage.Ref, error) {
	ref, err := d.Driver.Put(ctx, key, src, size)
	if err == nil && d.afterPut != nil {
		fn := d.afterPut
		d.afterPut = nil
		fn()
	}
	return ref, err
}

func TestStickerPublicationAndCleanup(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	db, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stores, img := avatarFixture(t, dir)
	stores.Stickers.MaxCount = 1
	driver := &stickerDriver{retentionDriver: &retentionDriver{countingDeletes: &countingDeletes{Driver: stores.Default.Driver}}}
	stores.Default.Driver = driver
	stores.Targets[stores.Default.ID] = stores.Default
	messages := message.New(db)
	chats := conversation.New(db, messages)
	files := New(db, stores, user.New(db), chats)
	uid, err := auth.New(db).CreateUser(ctx, "alice", "A", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	chat, err := group.New(db, chats).CreateGroup(ctx, uid, uuid.NewString(), "group", nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	send := func(data []byte) int64 {
		t.Helper()
		size := int64(len(data))
		req := UploadRequest{ClientID: uuid.NewString(), Membership: chat.Membership, Name: "image.png", Size: size, MediaType: "image/png"}
		up, err := files.BeginFile(ctx, uid, chat.ID, req)
		if err != nil {
			t.Fatal(err)
		}
		ready, err := files.PutFile(ctx, uid, chat.ID, req.ClientID, up.Destination.Ticket, Chunk{Body: bytes.NewReader(data), Length: size, Total: size})
		if err != nil {
			t.Fatal(err)
		}
		_, err = messages.Send(ctx, uid, chat.ID, message.MessageRequest{Type: "file", FileID: strconv.FormatInt(ready.ID, 10), Membership: chat.Membership, ClientID: uuid.NewString()})
		if err != nil {
			t.Fatal(err)
		}
		return ready.ID
	}
	src := send(img.Bytes())
	var small bytes.Buffer
	if err := png.Encode(&small, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	other := send(small.Bytes())
	save := func() Sticker {
		t.Helper()
		item, err := files.SaveSticker(ctx, uid, src)
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	copies := func(want int) {
		t.Helper()
		items, err := os.ReadDir(filepath.Join(dir, "disk", "stickers"))
		if err != nil || len(items) != want {
			t.Fatal(items, err)
		}
	}
	var first Sticker
	driver.afterPut = func() { first = save() }
	if duplicate := save(); first.ID == 0 || duplicate != first {
		t.Fatal(first, duplicate)
	}
	if _, err := files.SaveSticker(ctx, uid, other); !errors.Is(err, ErrStickerLimit) {
		t.Fatal("exceeded limit", err)
	}
	now := time.Now()
	if ok, err := files.cleanSticker(ctx, now); !ok || err != nil {
		t.Fatal("abandoned copy", ok, err)
	}
	copies(1)
	if n, err := files.RemoveStickers(ctx, uid, []int64{first.ID}); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	driver.failDelete = true
	if ok, err := files.cleanSticker(ctx, now); !ok || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("expected storage failure", ok, err)
	}
	driver.failDelete = false
	// A replacement must never share an object with a pending deletion.
	driver.afterPut = func() { first = save() }
	if _, err := files.SaveSticker(ctx, uid, other); !errors.Is(err, ErrStickerLimit) {
		t.Fatal("two saves filled the last slot", err)
	}
	if ok, err := files.cleanSticker(ctx, now); !ok || err != nil {
		t.Fatal("quota loser", ok, err)
	}
	copies(2)
	if ok, err := files.cleanSticker(ctx, now); ok || err != nil {
		t.Fatal("retried too early", ok, err)
	}
	if ok, err := files.cleanSticker(ctx, now.Add(time.Hour)); !ok || err != nil {
		t.Fatal("retry", ok, err)
	}
	if ok, err := files.cleanSticker(ctx, now.AddDate(10, 0, 0)); ok || err != nil {
		t.Fatal("active favorite expired", ok, err)
	}
	copies(1)
	got, err := files.DownloadSticker(ctx, uid, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(got.Body)
	got.Body.Close()
	if err != nil || !bytes.Equal(data, img.Bytes()) {
		t.Fatal("lost replacement", err)
	}
	original, err := files.Download(ctx, uid, src, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer original.Body.Close()
	if data, err := io.ReadAll(original.Body); err != nil || !bytes.Equal(data, img.Bytes()) {
		t.Fatal("sticker cleanup affected original", err)
	}

	sent, err := messages.Send(ctx, uid, chat.ID, message.MessageRequest{
		Type: "sticker", StickerID: strconv.FormatInt(first.ID, 10), Membership: chat.Membership, ClientID: uuid.NewString(),
	})
	if err != nil || !sent.File.IsSticker {
		t.Fatal(sent, err)
	}
	remove := func() {
		t.Helper()
		if n, err := files.RemoveStickers(ctx, uid, []int64{first.ID}); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	remove()
	stores.Retention = storage.RetentionConfig{KeepDays: 1, BatchSize: 100}
	if _, err := files.runRetention(ctx, now.AddDate(0, 0, 40)); err != nil {
		t.Fatal(err)
	}
	if ok, err := files.cleanSticker(ctx, now.AddDate(0, 0, 29)); ok || err != nil {
		t.Fatal("expired too soon", ok, err)
	}
	first, err = files.SaveSticker(ctx, uid, sent.File.ID)
	if err != nil {
		t.Fatal("re-collect from message", err)
	}
	if ok, err := files.cleanSticker(ctx, now.AddDate(0, 0, 31)); ok || err != nil {
		t.Fatal("lost restored favorite", ok, err)
	}
	remove()
	if ok, err := files.cleanSticker(ctx, now.AddDate(0, 0, 31)); !ok || err != nil {
		t.Fatal("not expired", ok, err)
	}
	copies(0)
	if _, err := files.Download(ctx, uid, sent.File.ID, false, nil); !errors.Is(err, ErrFileInvalid) {
		t.Fatal(err)
	}
	page, err := messages.History(ctx, uid, chat.ID, 0, sent.Seq-1, 10)
	if err != nil || len(page.Items) != 1 || !page.Items[0].File.IsInvalid || !page.Items[0].File.IsSticker || page.Items[0].ChangeSeq <= sent.ChangeSeq {
		t.Fatal(page, err)
	}
}
