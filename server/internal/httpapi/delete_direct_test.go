package httpapi_test

import (
	"database/sql"
	"errors"
	"strconv"
	"testing"

	"github.com/google/uuid"
)

func directEntry(t *testing.T, f *fixture, token, cid string) object {
	t.Helper()
	items := f.request(t, "GET", conversations+"?ids="+cid, token, nil, 200)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected a single direct conversation, got %v", items)
	}
	return items[0].(object)
}

func TestDeleteDirectKeepsPeerReadOnly(t *testing.T) {
	dir := t.TempDir()
	f := withStorage(t, dir, "disk")
	aid, a := f.user(t, "alice")
	bid, b := f.user(t, "bob")
	_, other := f.user(t, "other")
	wa, wb := f.socket(t, a), f.socket(t, b)
	first := object{"kind": "direct", "peerId": bid, "clientRequestId": uuid.NewString()}
	inv := f.request(t, "POST", conversations, a, first, 200)
	cid := inv["conversationId"].(string)
	base := conversations + "/" + cid
	path := base + "/messages"
	del := base + "/direct?membershipId="
	read(t, wb, "invitation.changed")
	f.decide(t, b, inv, "accept", 200)
	read(t, wa, "invitation.changed")
	read(t, wb, "invitation.changed")
	read(t, wa, "conversation.changed")
	read(t, wb, "conversation.changed")
	ma := directEntry(t, f, a, cid)["membershipId"].(string)
	mb := directEntry(t, f, b, cid)["membershipId"].(string)
	f.request(t, "DELETE", base+"/direct", a, nil, 400)
	f.request(t, "DELETE", del+mb, a, nil, 403)
	f.request(t, "DELETE", del+ma, other, nil, 403)
	send := func(token, mid string, status int) object {
		t.Helper()
		return f.request(t, "POST", path, token, object{"membershipId": mid, "clientMessageId": uuid.NewString(), "type": "text", "text": "hello"}, status)
	}
	firstMessage := send(a, ma, 200)
	msg := send(b, mb, 200)
	file := f.upload(t, a, base, ma, uuid.NewString(), "archive", 200)
	fileURL := "/api/v1/files/" + file["fileId"].(string)
	fileMessage := f.request(t, "POST", path, a, object{"membershipId": ma, "type": "file", "fileId": file["fileId"], "clientMessageId": uuid.NewString()}, 200)
	for range 3 {
		read(t, wa, "message.created")
		read(t, wb, "message.created")
	}
	target := path + "/" + msg["messageId"].(string)
	f.request(t, "PATCH", target, b, object{"membershipId": mb, "text": "edited"}, 200)
	read(t, wa, "message.edited")
	read(t, wb, "message.edited")
	f.request(t, "POST", path+"/"+firstMessage["messageId"].(string)+"/recall", a, object{"membershipId": ma}, 200)
	read(t, wa, "message.recalled")
	read(t, wb, "message.recalled")
	f.download(t, b, fileURL+"/content", "archive")
	pending := f.request(t, "POST", base+"/uploads", b, object{"name": "test", "clientUploadId": uuid.NewString(), "membershipId": mb, "size": "2"}, 200)

	if got := f.request(t, "DELETE", del+ma, a, nil, 200); got["active"] != false || got["membershipId"] != ma {
		t.Fatal(got)
	}
	if got := read(t, wa, "conversation.changed"); got["active"] != false || got["membershipId"] != ma {
		t.Fatal(got)
	}
	if got := read(t, wb, "conversation.changed"); len(got) != 4 || got["active"] != true || got["readOnly"] != true || got["membershipId"] != mb || got["conversationId"] != cid {
		t.Fatal(got)
	}
	for _, old := range []object{firstMessage, msg, fileMessage} {
		id, err := strconv.ParseInt(old["messageId"].(string), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.Read.ByID(t.Context(), id); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("message %d still stored: %v", id, err)
		}
	}
	f.sendPart(t, b, pending["uploadUrl"].(string), "", []byte("no"), 403)
	f.request(t, "POST", pending["completeUrl"].(string), b, nil, 403)
	f.close()
	f = withStorage(t, dir, "disk")
	for _, list := range []string{conversations, "/api/v1/sync/conversations"} {
		if rows := f.request(t, "GET", list, a, nil, 200)["items"].([]any); len(rows) != 0 {
			t.Fatal(rows)
		}
		rows := f.request(t, "GET", list, b, nil, 200)["items"].([]any)
		if len(rows) != 1 {
			t.Fatal(rows)
		}
		entry := rows[0].(object)
		if entry["readOnly"] != true || entry["membershipId"] != mb || entry["unreadCount"] != "0" || entry["lastMessage"] != nil ||
			entry["readSeq"] != "3" || entry["latestSeq"] != "3" || entry["visibleFromSeq"] != "4" || entry["latestChangeSeq"] != "2" {
			t.Fatal(entry)
		}
	}
	peer := directEntry(t, f, b, cid)["peer"].(object)
	if peer["userId"] != aid || peer["displayName"] != "alice" || peer["online"] != nil {
		t.Fatal(peer)
	}
	if profile := f.request(t, "GET", "/api/v1/users/"+aid, b, nil, 200); profile["online"] != nil {
		t.Fatal(profile)
	}
	for _, suffix := range []string{"", "?afterSeq=0", "/changes?afterChangeSeq=0"} {
		f.request(t, "GET", path+suffix, a, nil, 404)
		if items := f.request(t, "GET", path+suffix, b, nil, 200)["items"].([]any); len(items) != 0 {
			t.Fatal(items)
		}
	}
	for _, token := range []string{a, b} {
		f.request(t, "GET", fileURL+"/content", token, nil, 404)
		f.request(t, "GET", fileURL+"/thumbnail", token, nil, 404)
	}
	send(a, ma, 403)
	for _, failure := range []object{
		send(b, mb, 403),
		f.request(t, "PATCH", target, b, object{"membershipId": mb, "text": "no"}, 403),
		f.request(t, "POST", target+"/recall", b, object{"membershipId": mb}, 403),
		f.upload(t, b, base, mb, uuid.NewString(), "no", 403),
	} {
		if failure["code"] != "CONVERSATION_READ_ONLY" {
			t.Fatal(failure)
		}
	}
	f.request(t, "POST", conversations, a, first, 409)
	f.decide(t, b, inv, "accept", 409)
	if got := f.request(t, "PUT", base+"/read", b, object{"membershipId": mb, "readSeq": "1"}, 200); got["unreadCount"] != "0" || got["readSeq"] != "3" {
		t.Fatal(got)
	}

	// Either side can request consent again. A late retry of the first
	// deletion must not cancel that request or remove a new membership.
	reinvite := f.request(t, "POST", conversations, b, object{"kind": "direct", "peerId": aid, "clientRequestId": uuid.NewString()}, 200)
	if reinvite["state"] != "pending" || reinvite["conversationId"] != cid {
		t.Fatal(reinvite)
	}
	f.request(t, "DELETE", del+ma, a, nil, 200)
	send(b, mb, 403)
	f.decide(t, a, reinvite, "accept", 200)
	restored := directEntry(t, f, b, cid)
	fresh := directEntry(t, f, a, cid)
	if restored["readOnly"] != false || restored["membershipId"] == mb || restored["readSeq"] != "3" || restored["unreadCount"] != "0" || restored["visibleFromSeq"] != "4" || restored["lastMessage"] != nil {
		t.Fatal(restored)
	}
	if fresh["membershipId"] == ma || fresh["readOnly"] != false || fresh["lastMessage"] != nil || fresh["visibleFromSeq"] != "4" {
		t.Fatal(fresh)
	}
	f.request(t, "DELETE", del+ma, a, nil, 403)
	f.request(t, "DELETE", del+mb, b, nil, 403)
	send(a, ma, 403)
	send(b, mb, 403)
	for _, token := range []string{a, b} {
		f.request(t, "GET", fileURL+"/content", token, nil, 404)
		if items := f.request(t, "GET", path, token, nil, 200)["items"].([]any); len(items) != 0 {
			t.Fatal(items)
		}
	}
	send(b, restored["membershipId"].(string), 200)
	send(a, fresh["membershipId"].(string), 200)
	f.request(t, "DELETE", del+ma, a, nil, 403)
	if got := f.request(t, "PUT", base+"/read", b, object{"membershipId": restored["membershipId"], "readSeq": "4"}, 200); got["unreadCount"] != "1" {
		t.Fatal(got)
	}
	for _, token := range []string{a, b} {
		got := f.request(t, "GET", path, token, nil, 200)["items"].([]any)
		if len(got) != 2 || got[0].(object)["seq"] != "4" || got[1].(object)["seq"] != "5" {
			t.Fatal(got)
		}
	}
}

func TestRemoveReadOnlyDirectAndKeepGroup(t *testing.T) {
	f := start(t, t.TempDir())
	_, a := f.user(t, "alice")
	bid, b := f.user(t, "bob")
	request := func() object {
		t.Helper()
		return f.request(t, "POST", conversations, a, object{"kind": "direct", "peerId": bid, "clientRequestId": uuid.NewString()}, 200)
	}
	inv := request()
	cid := inv["conversationId"].(string)
	mb := f.decide(t, b, inv, "accept", 200)["membershipId"].(string)
	ma := directEntry(t, f, a, cid)["membershipId"].(string)
	group := f.request(t, "POST", conversations, a, object{"kind": "group", "title": "shared", "memberIds": []string{bid}, "clientRequestId": uuid.NewString()}, 200)
	f.decide(t, b, f.pending(t, b), "accept", 200)
	base := conversations + "/" + group["conversationId"].(string)
	f.request(t, "DELETE", base+"/direct?membershipId="+group["membershipId"].(string), a, nil, 403)
	del := conversations + "/" + cid + "/direct?membershipId="
	f.request(t, "DELETE", del+mb, b, nil, 200)
	if data := f.request(t, "GET", "/api/v1/users/"+bid, a, nil, 200); data["online"] != false {
		t.Fatal(data)
	}
	next := request()
	f.request(t, "DELETE", del+ma, a, nil, 200)
	f.decide(t, b, next, "accept", 409)
	for _, token := range []string{a, b} {
		items := f.request(t, "GET", conversations, token, nil, 200)["items"].([]any)
		if len(items) != 1 || items[0].(object)["kind"] != "group" || items[0].(object)["readOnly"] != false {
			t.Fatal(items)
		}
	}
	f.request(t, "POST", base+"/messages", a, object{"membershipId": group["membershipId"], "clientMessageId": uuid.NewString(), "type": "text", "text": "group"}, 200)
	f.decide(t, b, request(), "accept", 200)
	for _, token := range []string{a, b} {
		if entry := directEntry(t, f, token, cid); entry["readOnly"] != false || entry["membershipId"] == ma || entry["membershipId"] == mb {
			t.Fatal(entry)
		}
	}
}
