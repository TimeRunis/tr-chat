package httpapi_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/TimeRunis/tr-chat/server/internal/app"
	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/google/uuid"
)

func withStorage(t *testing.T, dir, backend string) *fixture {
	return withThumbnails(t, dir, backend, "")
}

func withThumbnails(t *testing.T, dir, backend, ffmpeg string) *fixture {
	return withFileBackend(t, dir, backend, ffmpeg, nil)
}

func withFileBackend(t *testing.T, dir, backend, ffmpeg string, office *storage.Backend, drivers ...storage.Driver) *fixture {
	t.Helper()
	return withTransferLimit(t, dir, backend, ffmpeg, office, 131072, drivers...)
}

func withTransferLimit(t *testing.T, dir, backend, ffmpeg string, office *storage.Backend, limit storage.Size, drivers ...storage.Driver) *fixture {
	t.Helper()
	db, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := storage.Config{Default: backend, MaxBytes: limit, UserQuotaBytes: limit, MaxTransfers: 3, ReadyTTL: "1h", Timeout: "1m", Backends: map[string]storage.Backend{"disk": {Type: "local", Directory: "disk"}, "next": {Type: "local", Directory: "other"}}}
	cfg.Avatars = storage.AvatarConfig{MaxBytes: 65536, MaxPixels: 1000000, MaxEdge: 120, MaxConcurrent: 1}
	cfg.Paths = storage.PathConfig{GroupAvatar: "group-avatars/{conversationId}", TimeZone: "Asia/Shanghai", Avatar: "avatars", Image: "images/{year}/{month}/{day}", Video: "videos/{date}", File: "files/{conversationId}/{userId}"}
	cfg.Thumbnails = storage.ThumbnailConfig{Enabled: true, MaxEdge: 120, MaxBytes: 1 << 20, CacheBytes: 2 << 20, MaxConcurrent: 1, Timeout: "5s", FFmpegPath: ffmpeg, JPEGQScale: 4, MaxPixels: 1000000}
	if office != nil {
		cfg.Backends["office"] = *office
	}
	stores, err := storage.New(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(drivers) > 0 {
		stores.Default.Driver = drivers[0]
		stores.Targets[stores.Default.ID] = stores.Default
	}
	api := app.New(db, auth.RegistrationInvite, stores)
	f := &fixture{db, api, httptest.NewServer(api)}
	t.Cleanup(f.close)
	return f
}
func (f *fixture) upload(t *testing.T, token, base, mid, id, content string, want int) object {
	t.Helper()
	in := object{"name": "计划.txt", "clientUploadId": id, "membershipId": mid, "size": strconv.Itoa(len(content)), "mediaType": http.DetectContentType([]byte(content))}
	result := f.request(t, "POST", base+"/uploads", token, in, want)
	if want != 200 || result["state"] != "uploading" {
		return result
	}
	return f.sendPart(t, token, result["uploadUrl"].(string), "", []byte(content), 200)
}

func (f *fixture) sendPart(t *testing.T, token, path, span string, body []byte, want int) object {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "PUT", f.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if span != "" {
		req.Header.Set("Content-Range", span)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out object
	if err = json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != want {
		t.Fatalf("part HTTP %d: %v %v", resp.StatusCode, out, err)
	}
	if want == 200 || want == 202 {
		return out["data"].(object)
	}
	return out
}
func (f *fixture) download(t *testing.T, token, path, content string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), "GET", f.srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 || string(data) != content || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment;") {
		t.Fatal("incorrect download", resp.Status, err)
	}
}

func TestOfficeConfigDoesNotBlockChatOrLocalFiles(t *testing.T) {
	dir := t.TempDir()
	office := &storage.Backend{Type: "sharepoint", Tenant: "tenant", Client: "client", Drive: "drive"}
	f := withFileBackend(t, dir, "disk", "", office)
	_, token := f.user(t, "tester")
	group := f.request(t, "POST", conversations, token, object{"kind": "group", "title": "room", "clientRequestId": uuid.NewString()}, 200)
	base := conversations + "/" + group["conversationId"].(string)
	mid := group["membershipId"].(string)
	file := f.upload(t, token, base, mid, uuid.NewString(), "original", 200)
	f.request(t, "POST", base+"/messages", token, object{
		"membershipId": mid, "type": "file", "fileId": file["fileId"], "clientMessageId": uuid.NewString(),
	}, 200)
	f.close()

	f = withFileBackend(t, dir, "office", "", office)
	f.request(t, "GET", "/healthz", "", nil, 200)
	f.request(t, "POST", base+"/messages", token, object{
		"membershipId": mid, "type": "text", "text": "still online", "clientMessageId": uuid.NewString(),
	}, 200)
	f.download(t, token, "/api/v1/files/"+file["fileId"].(string)+"/content", "original")
	if got := f.upload(t, token, base, mid, uuid.NewString(), "no fallback", 503); got["code"] != "STORAGE_UNAVAILABLE" {
		t.Fatal(got)
	}
	f.sendAvatar(t, token, []byte("unavailable"), 503)
	f.putAvatar(t, token, base+"/avatar", mid, []byte("unavailable"), 503)
}

func TestAttachments(t *testing.T) {
	dir := t.TempDir()
	f := withStorage(t, dir, "disk")
	_, owner := f.user(t, "owner")
	memberID, member := f.user(t, "member")
	_, outsider := f.user(t, "outsider")
	group := f.request(t, "POST", conversations, owner, object{"kind": "group", "clientRequestId": uuid.NewString(), "title": "Group", "memberIds": []string{memberID}, "historyPolicy": object{"mode": "none"}}, 200)
	base := conversations + "/" + group["conversationId"].(string)
	oid := group["membershipId"].(string)
	id := uuid.NewString()
	payload := strings.Repeat("x", 70000)
	f.upload(t, member, base, oid, id, payload, 403)
	mid := f.decide(t, member, f.pending(t, member), "accept", 200)["membershipId"].(string)
	f.upload(t, owner, base, mid, id, payload, 403)
	f.upload(t, owner, base, oid, id, strings.Repeat("x", 131073), 413)
	u := f.upload(t, owner, base, oid, id, payload, 200)
	fileID := u["fileId"].(string)
	if u["state"] != "ready" || u["size"] != "70000" || u["expiresAt"] == nil || u["name"] != "计划.txt" {
		t.Fatal(u)
	}
	if again := f.upload(t, owner, base, oid, id, payload, 200); again["fileId"] != fileID {
		t.Fatal(again)
	}
	f.upload(t, owner, base, oid, id, "changed", 409)
	f.upload(t, owner, base, oid, uuid.NewString(), payload, 413)
	status := base + "/uploads/" + id + "?membershipId="
	f.request(t, "GET", status+mid, member, nil, 404)
	path := "/api/v1/files/" + fileID + "/content"
	f.request(t, "GET", path, owner, nil, 404)
	req := object{"membershipId": mid, "type": "file", "fileId": fileID, "clientMessageId": uuid.NewString()}
	f.request(t, "POST", base+"/messages", member, req, 409)
	req["membershipId"] = oid
	req["text"] = "not allowed"
	f.request(t, "POST", base+"/messages", owner, req, 400)
	delete(req, "text")
	socket := f.socket(t, member)
	msg := f.request(t, "POST", base+"/messages", owner, req, 200)
	if file := msg["file"].(object); msg["seq"] != "1" || file["fileId"] != fileID || file["isAnimated"] != false || file["isSticker"] != false || file["sha256Source"] != "server" {
		t.Fatal(msg)
	}
	if again := f.request(t, "POST", base+"/messages", owner, req, 200); again["messageId"] != msg["messageId"] {
		t.Fatal(again)
	}
	if got := read(t, socket, "message.created")["message"].(object); got["file"].(object)["name"] != "计划.txt" {
		t.Fatal(got)
	}
	req["clientMessageId"] = uuid.NewString()
	f.request(t, "POST", base+"/messages", owner, req, 409)
	if got := f.request(t, "GET", status+oid, owner, nil, 200); got["state"] != "bound" || got["expiresAt"] != nil {
		t.Fatal(got)
	}
	f.download(t, member, path, payload)
	f.request(t, "GET", "/api/v1/files/"+fileID+"/thumbnail", member, nil, 404)
	f.request(t, "GET", path, outsider, nil, 404)
	f.close()
	f = withStorage(t, dir, "next")
	f.download(t, member, path, payload)
	last := f.request(t, "GET", conversations, member, nil, 200)["items"].([]any)[0].(object)["lastMessage"].(object)
	history := f.request(t, "GET", base+"/messages", member, nil, 200)["items"].([]any)[0].(object)
	for _, m := range []object{last, history} {
		if m["type"] != "file" || m["file"].(object)["fileId"] != fileID {
			t.Fatal(m)
		}
	}
	f.request(t, "POST", base+"/leave", member, object{"membershipId": mid}, 200)
	f.request(t, "GET", path, member, nil, 404)
	invitation := f.request(t, "POST", base+"/invitations", owner, object{"userId": memberID, "membershipId": oid}, 200)
	f.decide(t, member, invitation, "accept", 200)
	f.request(t, "GET", path, member, nil, 404)
	f.request(t, "POST", base+"/leave", member, object{"membershipId": mid}, 403)
	f.download(t, owner, path, payload)
}

func TestMediaMessages(t *testing.T) {
	f := withStorage(t, t.TempDir(), "disk")
	_, a := f.user(t, "sender")
	bid, b := f.user(t, "receiver")
	inv := f.request(t, "POST", conversations, a, object{"kind": "direct", "peerId": bid, "clientRequestId": uuid.NewString()}, 200)
	base := conversations + "/" + inv["conversationId"].(string)
	f.upload(t, a, base, uuid.NewString(), uuid.NewString(), "early", 403)
	f.decide(t, b, inv, "accept", 200)
	f.request(t, "GET", base+"/files", b, nil, 404)
	mid := f.request(t, "GET", conversations, a, nil, 200)["items"].([]any)[0].(object)["membershipId"].(string)
	// MIME detection uses the bytes even if the client supplied a .txt name.
	for mime, body := range map[string]string{
		"image/png": "\x89PNG\r\n\x1a\n",
		"video/mp4": "\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isommp42",
	} {
		u := f.upload(t, a, base, mid, uuid.NewString(), body, 200)
		if u["mediaType"] != mime {
			t.Fatal("unexpected detected type", u)
		}
		sent := f.request(t, "POST", base+"/messages", a, object{"membershipId": mid, "type": "file", "fileId": u["fileId"], "clientMessageId": uuid.NewString()}, 200)
		if sent["file"].(object)["mediaType"] != mime {
			t.Fatal(sent)
		}
		f.download(t, b, "/api/v1/files/"+u["fileId"].(string)+"/content", body)
		f.request(t, "GET", "/api/v1/files/"+u["fileId"].(string)+"/thumbnail", b, nil, 404)
	}
}

func TestThumbnailVisibilityAndConfiguration(t *testing.T) {
	dir := t.TempDir()
	f := withStorage(t, dir, "disk")
	_, owner := f.user(t, "owner")
	uid, member := f.user(t, "member")
	_, outsider := f.user(t, "stranger")
	group := f.request(t, "POST", conversations, owner, object{"kind": "group", "clientRequestId": uuid.NewString(), "title": "media", "memberIds": []string{uid}, "historyPolicy": object{"mode": "none"}}, 200)
	base := conversations + "/" + group["conversationId"].(string)
	oid := group["membershipId"].(string)
	mid := f.decide(t, member, f.pending(t, member), "accept", 200)["membershipId"].(string)
	var src bytes.Buffer
	if err := png.Encode(&src, image.NewRGBA(image.Rect(0, 0, 320, 160))); err != nil {
		t.Fatal(err)
	}
	upload := f.upload(t, owner, base, oid, uuid.NewString(), src.String(), 200)
	file := "/api/v1/files/" + upload["fileId"].(string)
	path := file + "/thumbnail"
	f.request(t, "GET", path, "", nil, 401)
	f.request(t, "GET", "/api/v1/files/0/thumbnail", owner, nil, 400)
	f.request(t, "GET", path, owner, nil, 404)
	f.request(t, "POST", base+"/messages", owner, object{"membershipId": oid, "type": "file", "fileId": upload["fileId"], "clientMessageId": uuid.NewString()}, 200)
	// A valid image and ffmpeg on PATH must not enable generation by themselves.
	f.request(t, "GET", path, member, nil, 404)
	f.download(t, member, file+"/content", src.String())
	f.close()
	t.Run("explicit FFmpeg path and previously uploaded media", func(t *testing.T) {
		exe, err := exec.LookPath("ffmpeg")
		if err != nil {
			t.Skip("optional ffmpeg integration")
		}
		f := withThumbnails(t, dir, "next", exe)
		get := func(token string) []byte {
			t.Helper()
			req, _ := http.NewRequestWithContext(t.Context(), "GET", f.srv.URL+path, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			res, err := f.srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			data, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/jpeg" || res.ContentLength != int64(len(data)) || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Content-Disposition") != "inline" {
				t.Fatal(res.Status, err, res.Header)
			}
			img, err := jpeg.Decode(bytes.NewReader(data))
			if err != nil || img.Bounds().Size() != image.Pt(120, 60) {
				t.Fatal("invalid thumbnail", err)
			}
			return data
		}
		first := get(member)
		f.request(t, "GET", path, outsider, nil, 404)
		f.request(t, "POST", base+"/leave", member, object{"membershipId": mid}, 200)
		f.request(t, "GET", path, member, nil, 404)
		inv := f.request(t, "POST", base+"/invitations", owner, object{"userId": uid, "membershipId": oid}, 200)
		rejoined := f.decide(t, member, inv, "accept", 200)
		f.request(t, "GET", path, member, nil, 404)
		f.request(t, "PUT", base+"/history-policy", owner, object{"membershipId": oid, "historyPolicy": object{"mode": "all"}}, 200)
		f.request(t, "GET", path, member, nil, 404)
		f.request(t, "POST", base+"/leave", member, object{"membershipId": rejoined["membershipId"]}, 200)
		inv = f.request(t, "POST", base+"/invitations", owner, object{"userId": uid, "membershipId": oid}, 200)
		f.decide(t, member, inv, "accept", 200)
		if !bytes.Equal(first, get(member)) {
			t.Fatal("visible history missing its thumbnail")
		}
		if !bytes.Equal(first, get(owner)) {
			t.Fatal("thumbnail changed")
		}
		f.download(t, owner, file+"/content", src.String())
	})
}
