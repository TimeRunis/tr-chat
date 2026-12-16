package httpapi_test

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func forwardBody(mid, fileID string) object {
	return object{"membershipId": mid, "clientMessageId": uuid.NewString(), "sourceFileId": fileID}
}

func (f *fixture) sendAttachment(t *testing.T, token, base, mid, body string) object {
	t.Helper()
	u := f.upload(t, token, base, mid, uuid.NewString(), body, 200)
	return f.request(t, "POST", base+"/messages", token, object{
		"membershipId": mid, "clientMessageId": uuid.NewString(), "type": "file", "fileId": u["fileId"],
	}, 200)
}

func TestForwardDirectAttachmentsToGroup(t *testing.T) {
	dir := t.TempDir()
	f := withStorage(t, dir, "disk")
	_, a := f.user(t, "alice")
	bid, b := f.user(t, "bob")
	cid, c := f.user(t, "carol")
	inv := f.request(t, "POST", conversations, a, object{"kind": "direct", "peerId": bid, "clientRequestId": uuid.NewString()}, 200)
	f.decide(t, b, inv, "accept", 200)
	directID := inv["conversationId"].(string)
	direct := conversations + "/" + directID
	ma := directEntry(t, f, a, directID)["membershipId"].(string)
	mb := directEntry(t, f, b, directID)["membershipId"].(string)
	group, mid := uploadGroup(t, f, b)
	ws := f.socket(t, c)
	inv = f.request(t, "POST", group+"/invitations", b, object{"membershipId": mid, "userId": cid}, 200)
	read(t, ws, "invitation.changed")
	f.decide(t, c, inv, "accept", 200)
	read(t, ws, "invitation.changed")
	read(t, ws, "conversation.changed")

	path := group + "/messages/forward"
	var last, req object
	for i, tc := range []struct{ category, data string }{
		{"file", "document"},
		{"image", "\x89PNG\r\n\x1a\n"},
		{"video", "\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isommp42"},
	} {
		original := f.sendAttachment(t, a, direct, ma, tc.data)
		src := original["file"].(object)
		srcID := src["fileId"].(string)
		req = forwardBody(mid, srcID)
		last = f.request(t, "POST", path, b, req, 200)
		dst := last["file"].(object)
		dstID := dst["fileId"].(string)
		if dstID == srcID || last["messageId"] == original["messageId"] || last["senderId"] != bid ||
			last["type"] != "file" || last["seq"] != strconv.Itoa(i+1) || last["sourceFileId"] != nil {
			t.Fatal(last)
		}
		src["fileId"] = dstID
		if !reflect.DeepEqual(src, dst) || !reflect.DeepEqual(read(t, ws, "message.created")["message"], last) {
			t.Fatal("forward metadata or event mismatch", src, dst)
		}
		if retry := f.request(t, "POST", path, b, req, 200); !reflect.DeepEqual(last, retry) {
			t.Fatal("duplicate forward", retry)
		}
		f.request(t, "GET", "/api/v1/files/"+srcID+"/content", c, nil, 404)
		f.request(t, "GET", "/api/v1/files/"+dstID+"/content", a, nil, 404)
		f.download(t, c, "/api/v1/files/"+dstID+"/content", tc.data)
		items := f.request(t, "GET", group+"/files?category="+tc.category, c, nil, 200)["items"].([]any)
		if len(items) != 1 || !reflect.DeepEqual(items[0].(object)["file"], dst) || items[0].(object)["senderId"] != bid {
			t.Fatal(items)
		}
	}
	entry := f.request(t, "GET", conversations, c, nil, 200)["items"].([]any)[0].(object)
	if entry["unreadCount"] != "3" || !reflect.DeepEqual(entry["lastMessage"], last) {
		t.Fatal(entry)
	}
	// A forward back to the private chat uses a new message and the target membership.
	destID := last["file"].(object)["fileId"].(string)
	f.request(t, "POST", direct+"/messages/forward", b, forwardBody(mb, destID), 200)
	f.request(t, "DELETE", direct+"/direct?membershipId="+ma, a, nil, 200)
	if err := f.request(t, "POST", direct+"/messages/forward", b, forwardBody(mb, destID), 403); err["code"] != "CONVERSATION_READ_ONLY" {
		t.Fatal(err)
	}
	f.close()
	f = withStorage(t, dir, "next")
	if retry := f.request(t, "POST", path, b, req, 200); !reflect.DeepEqual(last, retry) {
		t.Fatal("lost retry after original was deleted", retry)
	}
	f.request(t, "POST", path, b, forwardBody(mid, req["sourceFileId"].(string)), 404)
	page := f.request(t, "GET", group+"/messages?afterSeq=0", c, nil, 200)
	checkSequences(t, page, "1", "2", "3")
	f.download(t, c, "/api/v1/files/"+destID+"/content", "\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isommp42")
}

func TestForwardRequiresVisibleSourceAndWritableTarget(t *testing.T) {
	f := withStorage(t, t.TempDir(), "disk")
	_, a := f.user(t, "alice")
	bid, b := f.user(t, "bob")
	from, ma := uploadGroup(t, f, a)
	to, mb := uploadGroup(t, f, b)
	path := to + "/messages/forward"
	f.request(t, "PUT", from+"/history-policy", a, object{"membershipId": ma, "historyPolicy": object{"mode": "none"}}, 200)
	hidden := f.sendAttachment(t, a, from, ma, "old")["file"].(object)["fileId"].(string)
	f.request(t, "POST", path, b, forwardBody(mb, hidden), 404)
	inv := f.request(t, "POST", from+"/invitations", a, object{"membershipId": ma, "userId": bid}, 200)
	joined := f.decide(t, b, inv, "accept", 200)
	f.request(t, "POST", path, b, forwardBody(mb, hidden), 404)
	pending := f.upload(t, a, from, ma, uuid.NewString(), "unsent", 200)
	f.request(t, "POST", path, b, forwardBody(mb, pending["fileId"].(string)), 404)
	msg := f.sendAttachment(t, a, from, ma, "new")
	id := msg["file"].(object)["fileId"].(string)
	for _, bad := range []string{"", "0", "01", "-1", "9223372036854775808"} {
		f.request(t, "POST", path, b, forwardBody(mb, bad), 400)
	}
	f.request(t, "POST", path, b, forwardBody(uuid.NewString(), id), 403)
	f.request(t, "POST", path, a, forwardBody(mb, id), 403)
	req := forwardBody(mb, id)
	out := f.request(t, "POST", path, b, req, 200)
	// A normal send with the same file and request IDs is a different operation.
	f.request(t, "POST", to+"/messages", b, object{"membershipId": mb, "clientMessageId": req["clientMessageId"], "type": "file", "fileId": id}, 409)
	req["sourceFileId"] = hidden
	f.request(t, "POST", path, b, req, 409)
	f.request(t, "POST", from+"/leave", b, object{"membershipId": joined["membershipId"]}, 200)
	f.request(t, "POST", path, b, forwardBody(mb, id), 404)
	f.request(t, "POST", from+"/messages/"+msg["messageId"].(string)+"/recall", a, object{"membershipId": ma}, 200)
	f.request(t, "POST", from+"/messages/forward", a, forwardBody(ma, id), 404)
	f.download(t, b, "/api/v1/files/"+out["file"].(object)["fileId"].(string)+"/content", "new")
}

func TestForwardQuotaRollbackAndDeduplication(t *testing.T) {
	f := withStorage(t, t.TempDir(), "disk")
	_, a := f.user(t, "alice")
	bid, b := f.user(t, "bob")
	group, mid := uploadGroup(t, f, a)
	inv := f.request(t, "POST", group+"/invitations", a, object{"membershipId": mid, "userId": bid}, 200)
	f.decide(t, b, inv, "accept", 200)
	file := f.sendAttachment(t, a, group, mid, strings.Repeat("x", 70000))["file"].(object)["fileId"].(string)
	target, mb := uploadGroup(t, f, b)
	path := target + "/messages/forward"
	bob, _ := strconv.ParseInt(bid, 10, 64)
	checkUsage := func(want int64) {
		t.Helper()
		if got, err := f.db.Read.StorageUsage(t.Context(), bob); err != nil || got != want {
			t.Fatal("quota", got, want, err)
		}
	}
	checkUsage(0)
	for range 2 {
		f.request(t, "POST", path, b, forwardBody(mb, file), 200)
		checkUsage(70000)
	}
	f.upload(t, b, target, mb, uuid.NewString(), "reserved", 200)
	other := f.sendAttachment(t, a, group, mid, strings.Repeat("y", 61072))["file"].(object)["fileId"].(string)
	if err := f.request(t, "POST", path, b, forwardBody(mb, other), 413); err["code"] != "FILE_QUOTA" {
		t.Fatal(err)
	}
	checkUsage(70008)
	checkSequences(t, f.request(t, "GET", target+"/messages", b, nil, 200), "1", "2")
}

func TestForwardSharePointAnimation(t *testing.T) {
	driver := &remoteStore{typ: "image/gif", ready: true}
	f := withFileBackend(t, t.TempDir(), "office", "", officeConfig(), driver)
	_, token := f.user(t, "owner")
	source, mid := uploadGroup(t, f, token)
	target, dest := uploadGroup(t, f, token)
	u := f.request(t, "POST", source+"/uploads", token, object{
		"membershipId": mid, "clientUploadId": uuid.NewString(), "name": "image.gif",
		"mediaType": "image/gif", "size": "8", "isAnimated": true,
	}, 200)
	f.request(t, "POST", u["completeUrl"].(string), token, nil, 200)
	original := f.request(t, "POST", source+"/messages", token, object{
		"membershipId": mid, "clientMessageId": uuid.NewString(), "type": "file", "fileId": u["fileId"],
	}, 200)
	file := f.request(t, "POST", target+"/messages/forward", token, forwardBody(dest, u["fileId"].(string)), 200)["file"].(object)
	if driver.sessions != 1 || file["isAnimated"] != true || file["mediaType"] != "image/gif" || file["fileId"] == u["fileId"] {
		t.Fatal(file, driver.sessions)
	}
	f.request(t, "POST", source+"/messages/"+original["messageId"].(string)+"/recall", token, object{"membershipId": mid}, 200)
	f.request(t, "GET", "/api/v1/files/"+u["fileId"].(string)+"/thumbnail", token, nil, 404)
	path := "/api/v1/files/" + file["fileId"].(string)
	f.redirect(t, token, path+"/content", "original")
	f.redirect(t, token, path+"/thumbnail", "thumbnail")
}
