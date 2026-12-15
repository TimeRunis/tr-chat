package httpapi_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

const myAvatar = "/api/v1/users/me/avatar"

func (f *fixture) sendAvatar(t *testing.T, token string, data []byte, want int) object {
	t.Helper()
	return f.putAvatar(t, token, myAvatar, "", data, want)
}

func (f *fixture) putAvatar(t *testing.T, token, path, membership string, data []byte, want int) object {
	t.Helper()
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	if membership != "" {
		if err := writer.WriteField("membershipId", membership); err != nil {
			t.Fatal(err)
		}
	}
	part, err := writer.CreateFormFile("file", "test.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), "PUT", f.srv.URL+path, &form)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	res, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out object
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode != want {
		t.Fatal(res.Status, err, out)
	}
	if want == 200 {
		return out["data"].(object)
	}
	return out
}

func (f *fixture) readAvatar(t *testing.T, token, path string, side int) image.Image {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", f.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := png.Decode(res.Body)
	if err != nil || res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" || res.Header.Get("Cache-Control") != "no-store" || data.Bounds().Size() != image.Pt(side, side) {
		t.Fatal("unexpected avatar", res.Status, err)
	}
	return data
}

func TestGroupAvatarLifecycle(t *testing.T) {
	dir := t.TempDir()
	f := withStorage(t, dir, "disk")
	_, owner := f.user(t, "owner")
	aid, admin := f.user(t, "admin")
	uid, member := f.user(t, "member")
	group := f.request(t, "POST", conversations, owner, object{"kind": "group", "clientRequestId": uuid.NewString(), "title": "group", "memberIds": []string{aid, uid}}, 200)
	cid := group["conversationId"].(string)
	base := conversations + "/" + cid
	endpoint := base + "/avatar"
	oid := group["membershipId"].(string)
	var src bytes.Buffer
	if err := png.Encode(&src, image.NewGray(image.Rect(0, 0, 64, 48))); err != nil {
		t.Fatal(err)
	}
	personal := f.sendAvatar(t, owner, src.Bytes(), 200)["avatarUrl"].(string)
	f.request(t, "GET", endpoint, owner, nil, 404)
	f.putAvatar(t, owner, endpoint, "", src.Bytes(), 400)
	initial := f.putAvatar(t, owner, endpoint, oid, src.Bytes(), 200)["avatarUrl"].(string)
	if !strings.HasPrefix(initial, endpoint+"?v=") {
		t.Fatal(initial)
	}
	f.request(t, "GET", initial, member, nil, 404)
	f.request(t, "GET", initial, "", nil, 401)
	mid := f.decide(t, member, f.pending(t, member), "accept", 200)["membershipId"].(string)
	adminMid := f.decide(t, admin, f.pending(t, admin), "accept", 200)["membershipId"].(string)
	f.readAvatar(t, member, initial, 48)
	f.putAvatar(t, member, endpoint, mid, src.Bytes(), 403)
	f.request(t, "DELETE", endpoint+"?membershipId="+mid, member, nil, 403)
	f.putAvatar(t, owner, endpoint, mid, src.Bytes(), 403)
	f.putAvatar(t, admin, endpoint, adminMid, src.Bytes(), 403)
	role := func(value string) {
		f.request(t, "PUT", base+"/members/"+aid+"/role", owner, object{"membershipId": oid, "role": value}, 200)
	}
	role("admin")
	f.putAvatar(t, admin, endpoint, adminMid, []byte("broken"), 415)
	f.readAvatar(t, admin, initial, 48)
	watch := f.socket(t, member)
	settings := f.putAvatar(t, admin, endpoint, adminMid, src.Bytes(), 200)
	if settings["latestSeq"] != "0" || settings["role"] != "admin" {
		t.Fatal(settings)
	}
	next := settings["avatarUrl"].(string)
	if change := read(t, watch, "conversation.changed"); change["conversationId"] != cid || change["active"] != true {
		t.Fatal(change)
	}
	f.request(t, "GET", initial, member, nil, 404)
	f.readAvatar(t, member, next, 48)
	f.readAvatar(t, owner, personal, 48)
	f.request(t, "GET", "/api/v1/users/"+aid+"/avatar", member, nil, 404)
	checkSequences(t, f.request(t, "GET", base+"/files", owner, nil, 200))
	f.close()
	f = withStorage(t, dir, "next")
	f.readAvatar(t, member, next, 48)
	check := func(want any) {
		t.Helper()
		for _, p := range []string{conversations, "/api/v1/sync/conversations"} {
			item := f.request(t, "GET", p, member, nil, 200)["items"].([]any)[0].(object)
			if item["avatarUrl"] != want || item["unreadCount"] != "0" {
				t.Fatal(item)
			}
		}
	}
	check(next)
	role("member")
	f.request(t, "DELETE", endpoint+"?membershipId="+adminMid, admin, nil, 403)
	role("admin")
	f.request(t, "DELETE", endpoint+"?membershipId="+adminMid, admin, nil, 200)
	check(nil)
	f.request(t, "GET", next, owner, nil, 404)
	final := f.putAvatar(t, admin, endpoint, adminMid, src.Bytes(), 200)["avatarUrl"].(string)
	f.request(t, "POST", base+"/leave", member, object{"membershipId": mid}, 200)
	f.request(t, "GET", final, member, nil, 404)
	f.request(t, "DELETE", base+"?membershipId="+oid, owner, nil, 200)
	f.request(t, "GET", final, owner, nil, 404)
	f.readAvatar(t, admin, personal, 48)
}

func TestAvatarLifecycle(t *testing.T) {
	dir := t.TempDir()
	f := withStorage(t, dir, "disk")
	id, alice := f.user(t, "alice")
	peer, bob := f.user(t, "bob")
	url := "/api/v1/users/" + id + "/avatar"
	f.request(t, "GET", url, alice, nil, 404)
	f.request(t, "PUT", myAvatar, "", nil, 401)
	f.request(t, "PUT", myAvatar, alice, object{"file": "wrong"}, 400)
	f.request(t, "DELETE", url, bob, nil, 405)
	var src bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 320, 160))
	for y := range 160 {
		for x := 80; x < 240; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	if err := png.Encode(&src, img); err != nil {
		t.Fatal(err)
	}
	self := f.socket(t, alice)
	first := f.sendAvatar(t, alice, src.Bytes(), 200)
	path := first["avatarUrl"].(string)
	if first["userId"] != id || first["displayName"] != "alice" || !strings.HasPrefix(path, url+"?v=") {
		t.Fatal(first)
	}
	if read(t, self, "profile.changed")["userId"] != id {
		t.Fatal("missing profile refresh")
	}
	f.request(t, "GET", path, "", nil, 401)
	f.request(t, "GET", url+"?v=0", bob, nil, 400)
	if _, _, _, a := f.readAvatar(t, bob, path, 120).At(0, 0).RGBA(); a != 65535 {
		t.Fatal("expected a centered crop")
	}
	f.request(t, "GET", "/api/v1/users/"+peer+"/avatar", bob, nil, 404)
	f.sendAvatar(t, alice, []byte("plain text"), 415)
	f.sendAvatar(t, alice, src.Bytes()[:40], 415)
	f.sendAvatar(t, alice, make([]byte, 65537), 413)
	var tooMany bytes.Buffer
	if err := png.Encode(&tooMany, image.NewGray(image.Rect(0, 0, 1001, 1000))); err != nil {
		t.Fatal(err)
	}
	f.sendAvatar(t, alice, tooMany.Bytes(), 413)
	f.readAvatar(t, alice, path, 120)
	if got := f.request(t, "PATCH", "/api/v1/users/me", alice, object{"displayName": "alice2"}, 200); got["avatarUrl"] != path {
		t.Fatal(got)
	}
	read(t, self, "profile.changed")
	group := f.request(t, "POST", conversations, alice, object{"kind": "group", "title": "test", "clientRequestId": uuid.NewString(), "memberIds": []string{peer}}, 200)
	base := conversations + "/" + group["conversationId"].(string)
	inv := f.pending(t, bob)
	if inv["inviterAvatarUrl"] != path {
		t.Fatal(inv)
	}
	f.decide(t, bob, inv, "accept", 200)
	checkSequences(t, f.request(t, "GET", base+"/files", bob, nil, 200))
	direct := f.request(t, "POST", conversations, alice, object{"kind": "direct", "peerId": peer, "clientRequestId": uuid.NewString()}, 200)
	f.decide(t, bob, direct, "accept", 200)
	f.close()
	f = withStorage(t, dir, "next")
	f.readAvatar(t, bob, path, 120)
	check := func(avatar any) {
		t.Helper()
		actual := []any{
			f.request(t, "GET", sessionPath, alice, nil, 200)["avatarUrl"],
			f.request(t, "GET", "/api/v1/users?account=alice", bob, nil, 200)["avatarUrl"],
			f.request(t, "GET", base+"/members", bob, nil, 200)["items"].([]any)[0].(object)["avatarUrl"],
			f.request(t, "GET", conversations+"?ids="+direct["conversationId"].(string), bob, nil, 200)["items"].([]any)[0].(object)["peer"].(object)["avatarUrl"],
		}
		for _, got := range actual {
			if got != avatar {
				t.Fatal(actual, avatar)
			}
		}
	}
	check(path)
	watch := f.socket(t, bob)
	var next bytes.Buffer
	if err := jpeg.Encode(&next, image.NewGray(image.Rect(0, 0, 40, 80)), nil); err != nil {
		t.Fatal(err)
	}
	version := f.sendAvatar(t, alice, next.Bytes(), 200)["avatarUrl"].(string)
	if version == path {
		t.Fatal("expected a fresh URL")
	}
	// Both the group roster and direct peer profile must refresh.
	changed := map[any]bool{}
	for range 2 {
		changed[read(t, watch, "conversation.changed")["conversationId"]] = true
	}
	if !changed[group["conversationId"]] || !changed[direct["conversationId"]] {
		t.Fatal(changed)
	}
	f.request(t, "GET", path, bob, nil, 404)
	f.readAvatar(t, bob, version, 40)
	f.readAvatar(t, bob, url, 40)
	check(version)
	for range 2 {
		f.request(t, "DELETE", myAvatar, alice, nil, 200)
	}
	check(nil)
	f.request(t, "GET", version, bob, nil, 404)
	f.request(t, "GET", url, bob, nil, 404)
}
