package httpapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/google/uuid"
)

type remoteStore struct {
	storage.Driver
	sessions    int
	offset      int64
	expires     time.Time
	gone, ready bool
	typ         string
	width       int
	proxyKey    string
}

func (d *remoteStore) Begin(ctx context.Context, key string) (storage.UploadSession, error) {
	d.sessions++
	d.expires = time.Now().Add(time.Hour).UTC()
	d.gone = false
	d.offset = 0
	return storage.UploadSession{URL: "https://remote.example/upload/" + strconv.Itoa(d.sessions), ExpiresAt: d.expires, ChunkSize: storage.ChunkSize}, nil
}
func (d *remoteStore) Cancel(storage.UploadSession)              {}
func (d *remoteStore) Delete(context.Context, storage.Ref) error { return nil }
func (d *remoteStore) Progress(ctx context.Context, s storage.UploadSession, size int64) (int64, time.Time, error) {
	if d.gone {
		return 0, time.Time{}, storage.ErrSessionGone
	}
	return d.offset, d.expires, nil
}
func (d *remoteStore) Inspect(ctx context.Context, key string, size int64) (storage.Metadata, error) {
	if !d.ready {
		return storage.Metadata{}, storage.ErrPending
	}
	return storage.Metadata{Ref: storage.Ref{Key: key, Item: "item"}, MediaType: d.typ, Width: d.width, Height: 512}, nil
}
func (d *remoteStore) Link(ctx context.Context, ref storage.Ref, size int64) (string, error) {
	if ref.Session != nil || ref.Item != "item" || ref.ProxyID != "" {
		return "", storage.ErrMismatch
	}
	return "https://remote.example/original", nil
}
func (d *remoteStore) ThumbnailLink(ctx context.Context, ref storage.Ref, edge int) (string, error) {
	return "https://remote.example/thumbnail", nil
}
func (d *remoteStore) PutResumable(ctx context.Context, ref storage.Ref, src io.ReaderAt, size int64, save func(storage.UploadSession) error) (storage.Ref, error) {
	if d.proxyKey == "" {
		s, _ := d.Begin(ctx, ref.Key)
		if err := save(s); err != nil {
			return storage.Ref{}, err
		}
		d.proxyKey = ref.Key
		return storage.Ref{}, io.ErrUnexpectedEOF
	}
	if ref.Key != d.proxyKey || ref.Session == nil || ref.Session.URL != "https://remote.example/upload/1" || ref.Offset != size {
		return storage.Ref{}, errors.New("lost proxy progress")
	}
	data, err := io.ReadAll(io.NewSectionReader(src, 0, size))
	if string(data) != "hello" || err != nil {
		return storage.Ref{}, storage.ErrMismatch
	}
	return storage.Ref{Key: ref.Key, Item: "item"}, nil
}

func officeConfig() *storage.Backend {
	return &storage.Backend{Type: "sharepoint", Tenant: "demo", Client: "app", Drive: "files", Secret: "fixture"}
}

func (f *fixture) redirect(t *testing.T, token, path, target string) {
	t.Helper()
	client := *f.srv.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, _ := http.NewRequestWithContext(t.Context(), "GET", f.srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 302 || res.Header.Get("Location") != "https://remote.example/"+target || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatal(res.Status, res.Header)
	}
}

func TestDirectResumeAndExpiry(t *testing.T) {
	dir := t.TempDir()
	d := &remoteStore{typ: "image/gif"}
	cfg := officeConfig()
	cfg.Upload = storage.TransferPolicy{Mode: storage.Auto, DirectThreshold: 8}
	f := withFileBackend(t, dir, "office", "", cfg, d)
	_, token := f.user(t, "owner")
	_, other := f.user(t, "other")
	base, mid := uploadGroup(t, f, token)
	in := object{"membershipId": mid, "clientUploadId": uuid.NewString(), "size": "8", "mediaType": "image/gif", "name": "test.gif", "isAnimated": true}
	begin := func() object { return f.request(t, "POST", base+"/uploads", token, in, 200) }
	in["sha256"] = strings.Repeat("x", 64)
	f.request(t, "POST", base+"/uploads", token, in, 400)
	in["sha256"] = strings.Repeat("AB", 32)
	u := begin()
	in["sha256"] = strings.Repeat("ab", 32)
	if u["sha256"] != in["sha256"] || u["sha256Source"] != "client" {
		t.Fatal(u)
	}
	if u["transferMode"] != "direct" || u["uploadUrl"] != "https://remote.example/upload/1" || u["offset"] != "0" {
		t.Fatal(u)
	}
	complete := u["completeUrl"].(string)
	f.request(t, "POST", complete, other, nil, 404)
	if r := f.request(t, "POST", complete, token, nil, 409); r["code"] != "UPLOAD_PENDING" {
		t.Fatal(r)
	}
	f.close()
	d.offset = 4
	d.expires = d.expires.Add(time.Hour)
	f = withFileBackend(t, dir, "office", "", cfg, d)
	if retry := begin(); retry["offset"] != "4" || retry["uploadUrl"] != u["uploadUrl"] || retry["uploadExpiresAt"] == u["uploadExpiresAt"] || d.sessions != 1 {
		t.Fatal(retry)
	}
	d.gone = true
	if retry := begin(); retry["offset"] != "0" || retry["uploadUrl"] == u["uploadUrl"] || retry["fileId"] != u["fileId"] || d.sessions != 2 {
		t.Fatal(retry)
	}
	d.gone, d.ready = true, true
	if retry := begin(); retry["offset"] != "8" || retry["uploadUrl"] != nil || retry["completeUrl"] != complete || d.sessions != 2 {
		t.Fatal(retry)
	}
	for range 2 {
		if got := f.request(t, "POST", complete, token, nil, 200); got["state"] != "ready" || got["isAnimated"] != true || got["fileId"] != u["fileId"] {
			t.Fatal(got)
		}
	}
	path := "/api/v1/files/" + u["fileId"].(string)
	f.request(t, "GET", path+"/content", token, nil, 404)
	msg := f.request(t, "POST", base+"/messages", token, object{"membershipId": mid, "type": "file", "clientMessageId": uuid.NewString(), "fileId": u["fileId"]}, 200)
	if file := msg["file"].(object); file["sha256"] != in["sha256"] || file["sha256Source"] != "client" || file["isAnimated"] != true || file["isSticker"] != false {
		t.Fatal(file)
	}
	f.request(t, "GET", path+"/content", other, nil, 404)
	f.redirect(t, token, path+"/content", "original")
	f.redirect(t, token, path+"/thumbnail", "thumbnail")
}

type blockedDownload struct{ *remoteStore }

func (d blockedDownload) Link(context.Context, storage.Ref, int64) (string, error) {
	return "", fmt.Errorf("private upstream details: %w", &storage.LinkError{Stage: "content", Status: 403, Reason: "unexpected_status"})
}

func TestDirectVideoLinkFailure(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	driver := blockedDownload{&remoteStore{ready: true, typ: "video/mp4"}}
	f := withFileBackend(t, t.TempDir(), "office", "", officeConfig(), driver)
	_, token := f.user(t, "owner")
	base, mid := uploadGroup(t, f, token)
	u := f.request(t, "POST", base+"/uploads", token, object{
		"clientUploadId": uuid.NewString(), "membershipId": mid, "name": "clip.mp4", "mediaType": "video/mp4", "size": "8",
	}, 200)
	f.request(t, "POST", u["completeUrl"].(string), token, nil, 200)
	id := u["fileId"].(string)
	f.request(t, "POST", base+"/messages", token, object{
		"membershipId": mid, "clientMessageId": uuid.NewString(), "type": "file", "fileId": id,
	}, 200)
	got := f.request(t, "GET", "/api/v1/files/"+id+"/content", token, nil, 503)
	f.close()
	if got["code"] != "STORAGE_UNAVAILABLE" || len(got) != 3 || strings.Contains(fmt.Sprint(got), "private") {
		t.Fatal("unexpected public error")
	}
	for _, field := range []string{"fileId=" + id, "requestId=" + got["requestId"].(string), "stage=content", "upstreamStatus=403", "reason=unexpected_status"} {
		if !strings.Contains(logs.String(), field) {
			t.Fatal("missing download diagnostic", field)
		}
	}
	if strings.Contains(logs.String(), "private") || strings.Contains(logs.String(), token) {
		t.Fatal("sensitive diagnostic")
	}
}

func TestProxyResumePrivateSessionAndDirectDownload(t *testing.T) {
	dir := t.TempDir()
	d := &remoteStore{}
	cfg := officeConfig()
	cfg.Upload = storage.TransferPolicy{Mode: storage.Auto, DirectThreshold: 6}
	f := withFileBackend(t, dir, "office", "", cfg, d)
	_, token := f.user(t, "owner")
	base, mid := uploadGroup(t, f, token)
	in := object{"membershipId": mid, "clientUploadId": uuid.NewString(), "name": "test", "size": "5"}
	u := f.request(t, "POST", base+"/uploads", token, in, 200)
	if u["transferMode"] != "proxy" || !strings.HasPrefix(u["uploadUrl"].(string), base+"/") {
		t.Fatal(u)
	}
	f.sendPart(t, token, u["uploadUrl"].(string), "", []byte("hello"), 503)
	f.close()
	f = withFileBackend(t, dir, "office", "", cfg, d)
	retry := f.request(t, "POST", base+"/uploads", token, in, 200)
	if retry["offset"] != "5" || retry["transferMode"] != "proxy" || retry["uploadUrl"] != u["uploadUrl"] || retry["completeUrl"] != u["completeUrl"] {
		t.Fatal(retry)
	}
	got := f.request(t, "POST", retry["completeUrl"].(string), token, nil, 200)
	if got["state"] != "ready" || d.sessions != 1 {
		t.Fatal(got)
	}
	f.request(t, "POST", base+"/messages", token, object{"membershipId": mid, "type": "file", "clientMessageId": uuid.NewString(), "fileId": u["fileId"]}, 200)
	f.redirect(t, token, "/api/v1/files/"+u["fileId"].(string)+"/content", "original")
}

func TestDirectAvatarValidationAndPermissions(t *testing.T) {
	d := &remoteStore{typ: "image/png", ready: true}
	f := withFileBackend(t, t.TempDir(), "office", "", officeConfig(), d)
	_, owner := f.user(t, "owner")
	aid, admin := f.user(t, "admin")
	begin := func(token, path, mid string) string {
		in := object{"clientUploadId": uuid.NewString(), "size": "100", "mediaType": "image/png", "membershipId": mid}
		return f.request(t, "POST", path+"/uploads", token, in, 200)["completeUrl"].(string)
	}
	complete := begin(owner, myAvatar, "")
	f.request(t, "POST", complete, owner, nil, 409)
	d.width = 512
	path := f.request(t, "POST", complete, owner, nil, 200)["avatarUrl"].(string)
	f.redirect(t, owner, path, "original")
	d.width = 511
	f.request(t, "POST", begin(owner, myAvatar, ""), owner, nil, 422)
	f.redirect(t, owner, path, "original")
	group := f.request(t, "POST", conversations, owner, object{"kind": "group", "title": "group", "clientRequestId": uuid.NewString(), "memberIds": []string{aid}}, 200)
	base := conversations + "/" + group["conversationId"].(string)
	mid := f.decide(t, admin, f.pending(t, admin), "accept", 200)["membershipId"].(string)
	role := func(value string) {
		f.request(t, "PUT", base+"/members/"+aid+"/role", owner, object{"membershipId": group["membershipId"], "role": value}, 200)
	}
	role("admin")
	d.width = 512
	complete = begin(admin, base+"/avatar", mid)
	role("member")
	f.request(t, "POST", complete, admin, nil, 403)
	f.request(t, "GET", base+"/avatar", owner, nil, 404)
}

type avatarRangeStore struct {
	*remoteStore
	header []byte
	reads  int
	err    error
}

func (d *avatarRangeStore) OpenRange(_ context.Context, ref storage.Ref, size, start, length int64) (io.ReadCloser, error) {
	d.reads++
	if ref.Item != "item" || !strings.HasSuffix(ref.Key, ".webp") || size != 554 || start != 0 || length != 64 {
		return nil, errors.New("unexpected avatar range")
	}
	if d.err != nil {
		return nil, d.err
	}
	return io.NopCloser(bytes.NewReader(d.header)), nil
}

func TestDirectWebPAvatarRecovery(t *testing.T) {
	// First 64 bytes of a 512x512 VP8 image. Only the header is available.
	header, err := base64.StdEncoding.DecodeString("UklGRiICAABXRUJQVlA4IBYCAACQOgCdASoAAgACPmEwlkikIyIhIAgAgAwJaW7hd2Ee3AAAFZu14uTkPfbJyA==")
	if err != nil {
		t.Fatal(err)
	}
	d := &avatarRangeStore{remoteStore: &remoteStore{typ: "image/webp", ready: true}, header: header}
	f := withFileBackend(t, t.TempDir(), "office", "", officeConfig(), d)
	uid, owner := f.user(t, "owner")
	group, mid := uploadGroup(t, f, owner)
	for _, target := range []struct{ base, membership, field, value string }{
		{myAvatar, "", "userId", uid},
		{group + "/avatar", mid, "membershipId", mid},
	} {
		in := object{"clientUploadId": uuid.NewString(), "size": "554", "mediaType": "image/webp", "membershipId": target.membership}
		begin := func() object { return f.request(t, "POST", target.base+"/uploads", owner, in, 200) }
		d.width = 0
		reads, sessions := d.reads, d.sessions
		complete := begin()["completeUrl"].(string)
		result := f.request(t, "POST", complete, owner, nil, 200)
		if result["avatarUrl"] == nil || result[target.field] != target.value {
			t.Fatal(result)
		}
		// A lost response makes the client repeat the initial POST.
		retry := begin()
		if retry["state"] != "current" || retry["avatarUrl"] != result["avatarUrl"] || retry[target.field] != target.value || retry["uploadUrl"] != nil {
			t.Fatal(retry)
		}
		if again := f.request(t, "POST", complete, owner, nil, 200); again["avatarUrl"] != result["avatarUrl"] || d.reads != reads+1 || d.sessions != sessions+1 {
			t.Fatal("replayed avatar caused a new transfer")
		}
		d.header[26] = 1 // 513 pixels wide
		in["clientUploadId"] = uuid.NewString()
		if got := f.request(t, "POST", begin()["completeUrl"].(string), owner, nil, 422); got["code"] != "AVATAR_DIMENSIONS_INVALID" {
			t.Fatal(got)
		}
		d.header[26] = 0
		f.redirect(t, owner, result["avatarUrl"].(string), "original")
	}

	in := object{"clientUploadId": uuid.NewString(), "size": "554", "mediaType": "image/webp"}
	complete := f.request(t, "POST", myAvatar+"/uploads", owner, in, 200)["completeUrl"].(string)
	d.err = io.ErrUnexpectedEOF
	f.request(t, "POST", complete, owner, nil, 503)
	d.err = nil
	d.typ = "application/octet-stream"
	f.request(t, "POST", complete, owner, nil, 200)
	d.width, d.typ = 512, "image/webp"
	d.err = errors.New("metadata already sufficient")
	in["clientUploadId"] = uuid.NewString()
	complete = f.request(t, "POST", myAvatar+"/uploads", owner, in, 200)["completeUrl"].(string)
	f.request(t, "POST", complete, owner, nil, 200)
}
