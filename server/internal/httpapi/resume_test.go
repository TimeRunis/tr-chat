package httpapi_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func uploadGroup(t *testing.T, f *fixture, token string) (string, string) {
	t.Helper()
	group := f.request(t, "POST", conversations, token, object{"kind": "group", "clientRequestId": uuid.NewString(), "title": "files"}, 200)
	return conversations + "/" + group["conversationId"].(string), group["membershipId"].(string)
}

func TestLargeUploadResumeAndReassemble(t *testing.T) {
	const total = 12 << 20
	dir := t.TempDir()
	start := func() *fixture { return withTransferLimit(t, dir, "disk", "", nil, total) }
	f := start()
	_, token := f.user(t, "owner")
	base, mid := uploadGroup(t, f, token)
	data := bytes.Repeat([]byte("0123456789abcdef"), total/16)
	data[total-1] = 0xFF
	in := object{"membershipId": mid, "name": "large.bin", "size": strconv.Itoa(total), "clientUploadId": uuid.NewString()}
	begin := func() object { return f.request(t, "POST", base+"/uploads", token, in, 200) }
	task := begin()
	n, err := strconv.Atoi(task["chunkSize"].(string))
	if err != nil || n != 10<<20 {
		t.Fatal(task, err)
	}
	url := task["uploadUrl"].(string)
	f.sendPart(t, token, url, fmt.Sprintf("bytes 0-%d/%d", n-1, total), data[:n], 202)
	f.close()
	f = start()
	if retry := begin(); retry["offset"] != strconv.Itoa(n) || retry["fileId"] != task["fileId"] {
		t.Fatal(retry)
	}
	f.sendPart(t, token, url, fmt.Sprintf("bytes %d-%d/%d", n, total-1, total), data[n:], 200)
	f.request(t, "POST", base+"/messages", token, object{"membershipId": mid, "type": "file", "clientMessageId": uuid.NewString(), "fileId": task["fileId"]}, 200)
	hash := sha256.New()
	url = f.srv.URL + "/api/v1/files/" + task["fileId"].(string) + "/content"
	for _, span := range []string{"bytes=0-9999999", "bytes=10000000-"} {
		req, _ := http.NewRequestWithContext(t.Context(), "GET", url, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Range", span)
		resp, err := f.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(hash, resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 206 {
			t.Fatal(resp.Status, err)
		}
	}
	want := sha256.Sum256(data)
	if !bytes.Equal(want[:], hash.Sum(nil)) {
		t.Fatal("downloaded bytes differ after upload and download resume")
	}
}

func TestUploadResumeAfterRestartAndDownloadRanges(t *testing.T) {
	dir := t.TempDir()
	f := withStorage(t, dir, "disk")
	_, user := f.user(t, "owner")
	_, other := f.user(t, "other")
	base, mid := uploadGroup(t, f, user)
	in := object{"name": "test", "size": "8", "membershipId": mid, "clientUploadId": uuid.NewString()}
	begin := func() object { return f.request(t, "POST", base+"/uploads", user, in, 200) }
	first := begin()
	url := first["uploadUrl"].(string)
	complete := first["completeUrl"].(string)
	if first["offset"] != "0" || first["transferMode"] != "proxy" || first["method"] != "PUT" || first["uploadExpiresAt"] == nil || !strings.HasPrefix(url, base+"/uploads/") {
		t.Fatal(first)
	}
	f.sendPart(t, other, url, "bytes 0-2/8", []byte("abc"), 404)
	f.sendPart(t, user, url+"1", "bytes 0-2/8", []byte("abc"), 409)
	for _, s := range []string{"bytes 0-3/8", "bytes 0-2/9", "bytes 8-10/8", "bytes -1-1/8", "bytes 0-2/*", ""} {
		f.sendPart(t, user, url, s, []byte("abc"), 400)
	}
	if got := f.sendPart(t, user, url, "bytes 0-2/8", []byte("abc"), 202); got["offset"] != "3" {
		t.Fatal(got)
	}
	if got := f.request(t, "POST", complete, user, nil, 409); got["code"] != "UPLOAD_PENDING" {
		t.Fatal(got)
	}
	f.sendPart(t, user, url, "bytes 0-2/8", []byte("xyz"), 409)
	f.sendPart(t, user, url, "bytes 4-5/8", []byte("xx"), 409)
	f.close()
	// Simulate a crash after writing bytes but before recording their offset.
	parts, err := filepath.Glob(filepath.Join(dir, "uploads", "*.part"))
	if err != nil || len(parts) != 1 {
		t.Fatal(parts, err)
	}
	if err = os.WriteFile(parts[0], []byte("abcBAD-TAIL"), 0600); err != nil {
		t.Fatal(err)
	}
	f = withStorage(t, dir, "disk")
	if again := begin(); again["uploadUrl"] != url || again["offset"] != "3" || again["fileId"] != first["fileId"] {
		t.Fatal(again)
	}
	if got := f.sendPart(t, user, url, "bytes 3-7/8", []byte("defgh"), 200); got["state"] != "ready" || got["uploadUrl"] != nil {
		t.Fatal(got)
	}
	if _, err = os.Stat(parts[0]); !os.IsNotExist(err) {
		t.Fatal("spool was not removed", err)
	}
	if got := begin(); got["state"] != "ready" || got["uploadUrl"] != nil {
		t.Fatal(got)
	}
	f.request(t, "POST", complete, user, nil, 200)
	f.sendPart(t, user, url, "bytes 3-7/8", []byte("xxxxx"), 409)
	file := first["fileId"].(string)
	path := "/api/v1/files/" + file + "/content"
	f.request(t, "GET", path, user, nil, 404)
	f.request(t, "POST", base+"/messages", user, object{"membershipId": mid, "type": "file", "fileId": file, "clientMessageId": uuid.NewString()}, 200)
	f.download(t, user, path, "abcdefgh")
	for _, tc := range []struct {
		span, validator, content, cr string
		status                       int
	}{
		{"bytes=3-", "", "defgh", "bytes 3-7/8", 206},
		{"bytes=1-2", `"file-` + file + `"`, "bc", "bytes 1-2/8", 206},
		{"bytes=-3", "", "fgh", "bytes 5-7/8", 206},
		{"bytes=6-99", "", "gh", "bytes 6-7/8", 206},
		{"bytes=3-", `"old"`, "abcdefgh", "", 200},
		{"bytes=8-", "", "", "bytes */8", 416},
		{"bytes=0-0,2-3", "", "", "bytes */8", 416},
	} {
		req, _ := http.NewRequestWithContext(t.Context(), "GET", f.srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+user)
		req.Header.Set("Range", tc.span)
		req.Header.Set("If-Range", tc.validator)
		res, err := f.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != tc.status || res.Header.Get("Content-Range") != tc.cr || tc.status != 416 && (string(data) != tc.content || res.Header.Get("Accept-Ranges") != "bytes" || res.Header.Get("ETag") == "") {
			t.Fatal(tc, res.Status, res.Header, string(data), err)
		}
	}
}

func TestAvatarResume(t *testing.T) {
	dir := t.TempDir()
	f := withStorage(t, dir, "disk")
	_, token := f.user(t, "tester")
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 512, 512))); err != nil {
		t.Fatal(err)
	}
	total := strconv.Itoa(buf.Len())
	in := object{"clientUploadId": uuid.NewString(), "mediaType": "image/png", "size": total}
	begin := func() object { return f.request(t, "POST", myAvatar+"/uploads", token, in, 200) }
	addr := begin()
	url := addr["uploadUrl"].(string)
	f.sendPart(t, token, url, "bytes 0-39/"+total, buf.Bytes()[:40], 202)
	f.close()
	f = withStorage(t, dir, "disk")
	if u := begin(); u["offset"] != "40" || u["uploadUrl"] != url {
		t.Fatal(u)
	}
	profile := f.sendPart(t, token, url, "bytes 40-"+strconv.Itoa(buf.Len()-1)+"/"+total, buf.Bytes()[40:], 200)
	path := profile["avatarUrl"].(string)
	if got := begin(); got["state"] != "current" || got["avatarUrl"] != path || got["userId"] != profile["userId"] || got["uploadUrl"] != nil {
		t.Fatal(got)
	}
	if got := f.request(t, "POST", addr["completeUrl"].(string), token, nil, 200); got["avatarUrl"] != path {
		t.Fatal(got)
	}
	for _, sz := range []image.Point{{511, 512}, {513, 512}, {512, 513}, {511, 511}} {
		var wrong bytes.Buffer
		if err := png.Encode(&wrong, image.NewGray(image.Rectangle{Max: sz})); err != nil {
			t.Fatal(err)
		}
		if got := f.sendAvatar(t, token, wrong.Bytes(), 422); got["code"] != "AVATAR_DIMENSIONS_INVALID" {
			t.Fatal(got)
		}
	}
	f.readAvatar(t, token, path, buf.Bytes())
}

func TestAnimationThroughMessageAndGallery(t *testing.T) {
	f := withStorage(t, t.TempDir(), "disk")
	_, token := f.user(t, "tester")
	ws := f.socket(t, token)
	base, mid := uploadGroup(t, f, token)
	read(t, ws, "conversation.changed")
	data, err := base64.StdEncoding.DecodeString("R0lGODlhAgACAIEAAP8AAAAAAAAAAAAAACH5BAAUAAAALAAAAAACAAIAAAgGAAEIBBAQACH5BAAUAAAALAAAAAACAAIAgQAA/wAAAAAAAAAAAAgGAAEIBBAQADs=")
	if err != nil {
		t.Fatal(err)
	}
	u := f.upload(t, token, base, mid, uuid.NewString(), string(data), 200)
	sent := f.request(t, "POST", base+"/messages", token, object{"membershipId": mid, "type": "file", "fileId": u["fileId"], "clientMessageId": uuid.NewString()}, 200)
	pushed := read(t, ws, "message.created")["message"].(object)
	first := func(path string) object {
		return f.request(t, "GET", path, token, nil, 200)["items"].([]any)[0].(object)
	}
	for _, m := range []object{sent, pushed, first(base + "/files?category=image"), first(base + "/messages"), first(conversations)["lastMessage"].(object)} {
		file := m["file"].(object)
		if file["mediaType"] != "image/gif" || file["isAnimated"] != true || file["isSticker"] != false ||
			file["sha256"] != fmt.Sprintf("%x", sha256.Sum256(data)) || file["sha256Source"] != "server" {
			t.Fatal(file)
		}
	}
}
