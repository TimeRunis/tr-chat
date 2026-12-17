package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/google/uuid"
)

const stickers = "/api/v1/stickers"

func stickerGIF(t *testing.T, n int) string {
	t.Helper()
	var b bytes.Buffer
	g := new(gif.GIF)
	for i := 0; i < n; i++ {
		frame := image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.Black, color.White})
		frame.Pix[0] = uint8(i % 2)
		g.Image = append(g.Image, frame)
		g.Delay = append(g.Delay, 10)
	}
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestStickerSizeLimit(t *testing.T) {
	f := withTransferLimit(t, t.TempDir(), "disk", "", nil, 3<<20)
	_, token := f.user(t, "alice")
	base, mid := uploadGroup(t, f, token)
	img := stickerGIF(t, 1)
	img += strings.Repeat("\x00", (1<<20)-len(img))
	save := func(data string, want int) object {
		t.Helper()
		m := f.sendAttachment(t, token, base, mid, data)
		return f.request(t, "POST", stickers, token, object{"sourceFileId": m["file"].(object)["fileId"]}, want)
	}
	if item := save(img, 200); item["size"] != "1048576" {
		t.Fatal(item)
	}
	if res := save(img+"x", 413); res["code"] != "STICKER_TOO_LARGE" {
		t.Fatal(res)
	}
}

func TestStickerMessages(t *testing.T) {
	f := withStorage(t, t.TempDir(), "disk")
	_, a := f.user(t, "alice")
	_, b := f.user(t, "bob")
	base, mid := uploadGroup(t, f, a)
	other, otherMid := uploadGroup(t, f, b)
	body := stickerGIF(t, 1)
	original := f.sendAttachment(t, a, base, mid, body)["file"].(object)
	if original["isSticker"] != false {
		t.Fatal(original)
	}
	id := f.request(t, "POST", stickers, a, object{"sourceFileId": original["fileId"]}, 200)["stickerId"].(string)
	send := func(membership string) object {
		return object{"type": "sticker", "membershipId": membership, "stickerId": id, "clientMessageId": uuid.NewString()}
	}
	f.request(t, "POST", other+"/messages", b, send(otherMid), 404)
	conflict := send(mid)
	conflict["fileId"] = original["fileId"]
	f.request(t, "POST", base+"/messages", a, conflict, 400)
	ws := f.socket(t, a)
	req := send(mid)
	msg := f.request(t, "POST", base+"/messages", a, req, 200)
	file := msg["file"].(object)
	if msg["type"] != "file" || file["isSticker"] != true || file["isAnimated"] != false || file["fileId"] == original["fileId"] || file["stickerId"] != nil {
		t.Fatal(msg)
	}
	if event := read(t, ws, "message.created")["message"]; !reflect.DeepEqual(event, msg) {
		t.Fatal(event)
	}
	last := f.request(t, "GET", conversations, a, nil, 200)["items"].([]any)[0].(object)["lastMessage"].(object)
	if !reflect.DeepEqual(last["file"], file) {
		t.Fatal(last)
	}
	history := f.request(t, "GET", base+"/messages?afterSeq=1", a, nil, 200)["items"].([]any)
	if len(history) != 1 || !reflect.DeepEqual(history[0], msg) {
		t.Fatal(history)
	}
	f.request(t, "DELETE", stickers+"/"+id, a, nil, 200)
	if retry := f.request(t, "POST", base+"/messages", a, req, 200); !reflect.DeepEqual(retry, msg) {
		t.Fatal(retry)
	}
	f.request(t, "POST", base+"/messages", a, send(mid), 404)
	fileID := file["fileId"].(string)
	f.download(t, a, "/api/v1/files/"+fileID+"/content", body)
	forward := f.request(t, "POST", base+"/messages/forward", a, forwardBody(mid, fileID), 200)
	if forward["file"].(object)["isSticker"] != true {
		t.Fatal(forward)
	}
	f.request(t, "POST", stickers, a, object{"sourceFileId": fileID}, 200)
	f.request(t, "POST", base+"/messages/"+msg["messageId"].(string)+"/recall", a, object{"membershipId": mid}, 200)
	f.download(t, a, "/api/v1/files/"+forward["file"].(object)["fileId"].(string)+"/content", body)
}

func TestStickerFavoritesAndRemoval(t *testing.T) {
	dir := t.TempDir()
	f := withStorage(t, dir, "disk")
	_, a := f.user(t, "alice")
	bid, b := f.user(t, "bob")
	base, mid := uploadGroup(t, f, a)
	body := stickerGIF(t, 2)
	m := f.sendAttachment(t, a, base, mid, body)
	src := object{"sourceFileId": m["file"].(object)["fileId"]}
	f.request(t, "POST", stickers, b, src, 404)
	f.request(t, "POST", stickers, a, object{"sourceFileId": "0"}, 400)
	bad := f.sendAttachment(t, a, base, mid, "not an image")
	if v := f.request(t, "POST", stickers, a, object{"sourceFileId": bad["file"].(object)["fileId"]}, 415); v["code"] != "STICKER_FORMAT" {
		t.Fatal(v)
	}
	first := f.request(t, "POST", stickers, a, src, 200)
	if first["isAnimated"] != true || first["mediaType"] != "image/gif" || first["size"] != strconv.Itoa(len(body)) {
		t.Fatal(first)
	}
	same := f.sendAttachment(t, a, base, mid, body)
	if got := f.request(t, "POST", stickers, a, object{"sourceFileId": same["file"].(object)["fileId"]}, 200); !reflect.DeepEqual(got, first) {
		t.Fatal("duplicate", got)
	}
	inv := f.request(t, "POST", base+"/invitations", a, object{"membershipId": mid, "userId": bid}, 200)
	f.decide(t, b, inv, "accept", 200)
	other := f.request(t, "POST", stickers, b, src, 200)
	aliceID, bobID := first["stickerId"].(string), other["stickerId"].(string)
	path := stickers + "/" + bobID + "/content"
	f.request(t, "GET", path, a, nil, 404)
	if contents, err := os.ReadDir(filepath.Join(dir, "disk", "stickers")); err != nil || len(contents) != 1 {
		t.Fatal("expected one separate sticker copy", contents, err)
	}
	if uid, err := strconv.ParseInt(bid, 10, 64); err != nil {
		t.Fatal(err)
	} else if used, err := f.db.Read.StorageUsage(t.Context(), uid); err != nil || used != 0 {
		t.Fatal("charged chat quota", used, err)
	}

	secondSrc := f.sendAttachment(t, a, base, mid, stickerGIF(t, 1))
	second := f.request(t, "POST", stickers, a, object{"sourceFileId": secondSrc["file"].(object)["fileId"]}, 200)
	list := f.request(t, "GET", stickers+"?limit=1", a, nil, 200)
	if list["count"] != float64(2) || list["maxCount"] != float64(100) || list["maxBytes"] != "1048576" || !reflect.DeepEqual(list["items"].([]any)[0], second) {
		t.Fatal(list)
	}
	next := f.request(t, "GET", stickers+"?limit=1&cursor="+list["nextCursor"].(string), a, nil, 200)
	if !reflect.DeepEqual(next["items"].([]any)[0], first) {
		t.Fatal(next)
	}
	batch := stickers + "/batch-delete"
	f.request(t, "POST", batch, a, object{"stickerIds": []string{aliceID, "bad"}}, 400)
	f.request(t, "POST", batch, a, object{"stickerIds": []string{}}, 400)
	del := object{"stickerIds": []string{aliceID, aliceID, bobID, second["stickerId"].(string)}}
	for _, want := range []float64{2, 0} {
		if got := f.request(t, "POST", batch, a, del, 200); got["removed"] != want {
			t.Fatal(got)
		}
	}
	f.request(t, "GET", stickers+"/"+aliceID+"/content", a, nil, 404)
	f.request(t, "POST", base+"/messages/"+m["messageId"].(string)+"/recall", a, object{"membershipId": mid}, 200)
	f.request(t, "POST", stickers, b, src, 404)
	f.close()
	f = withStorage(t, dir, "next")
	req, _ := http.NewRequestWithContext(t.Context(), "GET", f.srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+b)
	resp, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || err != nil || string(got) != body || resp.Header.Get("Content-Type") != "image/gif" {
		t.Fatal(resp.Status, err)
	}
	f.request(t, "DELETE", stickers+"/"+bobID, b, nil, 200)
	f.request(t, "GET", path, b, nil, 404)
	// A restart runs the normal cleanup worker without waiting a minute.
	f.close()
	f = withStorage(t, dir, "next")
	f.request(t, "GET", stickers, b, nil, 200)
	waitForStickerCleanup(t, filepath.Join(dir, "disk", "stickers"))
}

func waitForStickerCleanup(t *testing.T, dir string) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for {
		items, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) == 0 {
			return
		}
		if time.Now().After(end) {
			t.Fatal("uncollected sticker", items)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type stickerRemote struct {
	*remoteStore
	data string
	key  string
}

func (d *stickerRemote) Open(ctx context.Context, ref storage.Ref, size int64) (io.ReadCloser, error) {
	if ref.Item != "item" {
		return nil, storage.ErrMismatch
	}
	return io.NopCloser(strings.NewReader(d.data)), nil
}
func (d *stickerRemote) Put(ctx context.Context, key string, src io.ReaderAt, size int64) (storage.Ref, error) {
	data, err := io.ReadAll(io.NewSectionReader(src, 0, size))
	if err != nil || string(data) != d.data || !strings.HasPrefix(key, "stickers/") || !strings.HasSuffix(key, ".gif") {
		return storage.Ref{}, storage.ErrMismatch
	}
	d.key = key
	return storage.Ref{Key: key, Item: "sticker-copy"}, nil
}
func (d *stickerRemote) Link(ctx context.Context, ref storage.Ref, size int64) (string, error) {
	if ref.Item != "sticker-copy" || ref.Key != d.key {
		return "", storage.ErrMismatch
	}
	return "https://remote.example/sticker", nil
}

func TestStickerDirectSharePoint(t *testing.T) {
	d := &stickerRemote{remoteStore: &remoteStore{typ: "image/gif", ready: true}, data: stickerGIF(t, 2)}
	f := withFileBackend(t, t.TempDir(), "office", "", officeConfig(), d)
	_, token := f.user(t, "alice")
	base, mid := uploadGroup(t, f, token)
	u := f.request(t, "POST", base+"/uploads", token, object{"membershipId": mid, "clientUploadId": uuid.NewString(), "name": "a.gif", "mediaType": "image/gif", "size": strconv.Itoa(len(d.data))}, 200)
	f.request(t, "POST", u["completeUrl"].(string), token, nil, 200)
	original := f.request(t, "POST", base+"/messages", token, object{"membershipId": mid, "clientMessageId": uuid.NewString(), "type": "file", "fileId": u["fileId"]}, 200)
	if original["file"].(object)["sha256"] != nil {
		t.Fatal(original)
	}
	item := f.request(t, "POST", stickers, token, object{"sourceFileId": u["fileId"]}, 200)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(d.data)))
	if item["isAnimated"] != true || item["sha256"] != digest {
		t.Fatal(item)
	}
	file := f.request(t, "GET", base+"/messages", token, nil, 200)["items"].([]any)[0].(object)["file"].(object)
	if file["sha256"] != digest || file["sha256Source"] != "server" {
		t.Fatal(file)
	}
	f.redirect(t, token, stickers+"/"+item["stickerId"].(string)+"/content", "sticker")
}
