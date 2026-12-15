package httpapi_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestDirectMessageChanges(t *testing.T) {
	dir := t.TempDir()
	f := start(t, dir)
	alice, a := f.user(t, "alice")
	bob, b := f.user(t, "bob")
	_, other := f.user(t, "outside")
	wa, wb := f.socket(t, a), f.socket(t, b)
	invite := f.request(t, "POST", conversations, a, object{"kind": "direct", "peerId": bob, "clientRequestId": uuid.NewString()}, 200)
	read(t, wb, "invitation.changed")
	f.decide(t, b, invite, "accept", 200)
	read(t, wa, "invitation.changed")
	ma := read(t, wa, "conversation.changed")["membershipId"]
	read(t, wb, "invitation.changed")
	mb := read(t, wb, "conversation.changed")["membershipId"]
	base := conversations + "/" + invite["conversationId"].(string)
	path := base + "/messages"
	req := object{"type": "text", "text": "original", "membershipId": ma, "clientMessageId": uuid.NewString()}
	first := f.request(t, "POST", path, a, req, 200)
	read(t, wa, "message.created")
	read(t, wb, "message.created")
	url := path + "/" + first["messageId"].(string)
	f.request(t, "PATCH", url, b, object{"membershipId": mb, "text": "forged"}, 403)
	f.request(t, "POST", url+"/recall", b, object{"membershipId": mb}, 403)
	f.request(t, "GET", path+"/changes", other, nil, 404)
	f.request(t, "PATCH", url, a, object{"membershipId": uuid.NewString(), "text": "stale"}, 403)
	for _, invalid := range []string{"   ", strings.Repeat("x", 16385)} {
		f.request(t, "PATCH", url, a, object{"membershipId": ma, "text": invalid}, 400)
	}
	edit := object{"membershipId": ma, "text": "corrected", "expectedChangeSeq": "0"}
	updated := f.request(t, "PATCH", url, a, edit, 200)
	if updated["editedAt"] == nil || updated["seq"] != "1" || updated["changeSeq"] != "1" || updated["text"] != "corrected" {
		t.Fatal(updated)
	}
	if event := read(t, wb, "message.edited"); event["membershipId"] != mb || !reflect.DeepEqual(event["message"], updated) {
		t.Fatal(event)
	}
	if !reflect.DeepEqual(f.request(t, "PATCH", url, a, edit, 200), updated) {
		t.Fatal("repeated edit created another revision")
	}
	edit["text"] = "stale change"
	if got := f.request(t, "PATCH", url, a, edit, 409); got["code"] != "MESSAGE_CHANGED" {
		t.Fatal(got)
	}
	summary := func() object {
		return f.request(t, "GET", conversations, b, nil, 200)["items"].([]any)[0].(object)
	}
	if got := summary(); !reflect.DeepEqual(got["lastMessage"], updated) || got["latestChangeSeq"] != "1" || got["unreadCount"] != "1" {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(f.request(t, "POST", path, a, req, 200), updated) {
		t.Fatal("send retry overwrote edited message")
	}
	recalled := f.request(t, "POST", url+"/recall", a, object{"membershipId": ma}, 200)
	if recalled["recalledBy"] != alice || recalled["recalledAt"] == nil || recalled["type"] != "recalled" || recalled["text"] != "" || recalled["editedAt"] != nil || recalled["changeSeq"] != "2" {
		t.Fatal(recalled)
	}
	if got := read(t, wb, "message.recalled"); !reflect.DeepEqual(got["message"], recalled) {
		t.Fatal(got)
	}
	f.request(t, "PATCH", url, a, edit, 409)
	if !reflect.DeepEqual(f.request(t, "POST", url+"/recall", a, object{"membershipId": ma}, 200), recalled) ||
		!reflect.DeepEqual(f.request(t, "POST", path, a, req, 200), recalled) {
		t.Fatal("recall was not idempotent")
	}
	if got := summary(); !reflect.DeepEqual(got["lastMessage"], recalled) || got["unreadCount"] != "0" || got["latestSeq"] != "1" {
		t.Fatal(got)
	}
	f.close()
	f = start(t, dir)
	for _, suffix := range []string{"", "/changes?afterChangeSeq=0", "/changes?afterChangeSeq=1"} {
		items := f.request(t, "GET", path+suffix, b, nil, 200)["items"].([]any)
		if len(items) != 1 || !reflect.DeepEqual(items[0], recalled) {
			t.Fatal(suffix, items)
		}
	}
}

func TestDirectMessagePermissionsIgnoreGroupRoles(t *testing.T) {
	f := start(t, t.TempDir())
	_, owner := f.user(t, "owner")
	peerID, peer := f.user(t, "peer")
	f.request(t, "POST", conversations, owner, object{
		"kind": "group", "title": "shared", "memberIds": []string{peerID}, "clientRequestId": uuid.NewString(),
	}, 200)
	f.decide(t, peer, f.pending(t, peer), "accept", 200)

	direct := object{"kind": "direct", "peerId": peerID, "clientRequestId": uuid.NewString()}
	invite := f.request(t, "POST", conversations, owner, direct, 200)
	peerMembership := f.decide(t, peer, invite, "accept", 200)["membershipId"]
	chat := f.request(t, "POST", conversations, owner, direct, 200)
	ownerMembership := chat["membershipId"]
	path := conversations + "/" + chat["conversationId"].(string) + "/messages"
	check := func(sender, other string, ownID, otherID any) {
		t.Helper()
		sent := f.request(t, "POST", path, sender, object{
			"membershipId": ownID, "type": "text", "text": "original", "clientMessageId": uuid.NewString(),
		}, 200)
		url := path + "/" + sent["messageId"].(string)
		f.request(t, "PATCH", url, other, object{"membershipId": otherID, "text": "forged"}, 403)
		f.request(t, "POST", url+"/recall", other, object{"membershipId": otherID}, 403)
		edited := f.request(t, "PATCH", url, sender, object{"membershipId": ownID, "text": "updated"}, 200)
		recalled := f.request(t, "POST", url+"/recall", sender, object{"membershipId": ownID}, 200)
		if edited["text"] != "updated" || recalled["type"] != "recalled" || recalled["recalledBy"] != sent["senderId"] {
			t.Fatal(edited, recalled)
		}
	}
	check(peer, owner, peerMembership, ownerMembership)
	check(owner, peer, ownerMembership, peerMembership)
}

func TestGroupMessagePermissionsAndSync(t *testing.T) {
	f := start(t, t.TempDir())
	owner, ot := f.user(t, "owner")
	admin, at := f.user(t, "admin")
	member, mt := f.user(t, "member")
	_, guest := f.user(t, "guest")
	g := f.request(t, "POST", conversations, ot, object{"kind": "group", "title": "room", "clientRequestId": uuid.NewString(), "memberIds": []string{admin, member}, "joinPolicy": "open", "historyPolicy": object{"mode": "none"}}, 200)
	cid := g["conversationId"].(string)
	base := conversations + "/" + cid
	messages := base + "/messages"
	oid := g["membershipId"]
	aid := f.decide(t, at, f.pending(t, at), "accept", 200)["membershipId"]
	mid := f.decide(t, mt, f.pending(t, mt), "accept", 200)["membershipId"]
	role := func(value string) {
		f.request(t, "PUT", base+"/members/"+admin+"/role", ot, object{"membershipId": oid, "role": value}, 200)
	}
	role("admin")
	send := func(token string, membership any) string {
		msg := f.request(t, "POST", messages, token, object{"type": "text", "text": "hello", "clientMessageId": uuid.NewString(), "membershipId": membership}, 200)
		return messages + "/" + msg["messageId"].(string)
	}
	a, b, c, d := send(ot, oid), send(at, aid), send(mt, mid), send(mt, mid)
	join := f.request(t, "POST", "/api/v1/groups/"+cid+"/join", guest, object{"clientRequestId": uuid.NewString()}, 200)
	recall := func(url, token string, membership any, status int) object {
		return f.request(t, "POST", url+"/recall", token, object{"membershipId": membership}, status)
	}
	recall(a, at, aid, 403)
	recall(b, mt, mid, 403)
	recall(c, guest, join["membershipId"], 404)
	f.request(t, "PATCH", c, at, object{"membershipId": aid, "text": "forged"}, 403)
	f.request(t, "PATCH", c, ot, object{"membershipId": oid, "text": "forged"}, 403)
	f.request(t, "PATCH", c, mt, object{"membershipId": mid, "text": "new"}, 200)
	if got := recall(c, at, aid, 200); got["recalledBy"] != admin || got["changeSeq"] != "2" {
		t.Fatal(got)
	}
	role("member")
	recall(d, at, aid, 403)
	if got := recall(d, ot, oid, 200); got["recalledBy"] != owner || got["changeSeq"] != "3" {
		t.Fatal(got)
	}
	page := f.request(t, "GET", messages+"/changes?limit=1", mt, nil, 200)
	if page["nextCursor"] != "2" || page["hasMore"] != true || page["items"].([]any)[0].(object)["seq"] != "3" {
		t.Fatal(page)
	}
	page = f.request(t, "GET", messages+"/changes?afterChangeSeq=2&limit=1", mt, nil, 200)
	if page["nextCursor"] != nil || page["hasMore"] != false || page["items"].([]any)[0].(object)["seq"] != "4" {
		t.Fatal(page)
	}
	if got := f.request(t, "GET", messages+"/changes", guest, nil, 200); len(got["items"].([]any)) != 0 {
		t.Fatal("pre-join changes visible", got)
	}
	for _, token := range []string{ot, at, mt} {
		got := f.request(t, "GET", "/api/v1/sync/conversations", token, nil, 200)["items"].([]any)[0].(object)
		want := "1"
		if token == mt {
			want = "2"
		}
		if got["unreadCount"] != want || got["latestSeq"] != "4" || got["latestChangeSeq"] != "3" {
			t.Fatal(got)
		}
	}
	send(mt, mid)
	got := f.request(t, "PUT", base+"/read", at, object{"membershipId": aid, "readSeq": "3"}, 200)
	if got["unreadCount"] != "1" {
		t.Fatal(got)
	}
	recall(b, at, aid, 200)
	role("admin")
	f.request(t, "PUT", base+"/members/"+member+"/role", ot, object{"membershipId": oid, "role": "admin"}, 200)
	adminMessage := send(at, aid)
	recall(adminMessage, mt, mid, 403)
	f.request(t, "PATCH", adminMessage, ot, object{"membershipId": oid, "text": "forged"}, 403)
	if got := recall(adminMessage, ot, oid, 200); got["type"] != "recalled" || got["recalledBy"] != owner || got["senderId"] != admin {
		t.Fatal(got)
	}
	f.request(t, "GET", messages+"/changes?limit=101", ot, nil, 400)
	f.request(t, "GET", messages+"/changes?afterChangeSeq=-1", ot, nil, 400)
}

func TestRecalledAttachmentIsInaccessible(t *testing.T) {
	f := withStorage(t, t.TempDir(), "disk")
	_, ot := f.user(t, "owner")
	member, mt := f.user(t, "member")
	g := f.request(t, "POST", conversations, ot, object{"kind": "group", "title": "room", "clientRequestId": uuid.NewString(), "memberIds": []string{member}}, 200)
	base := conversations + "/" + g["conversationId"].(string)
	mid := f.decide(t, mt, f.pending(t, mt), "accept", 200)["membershipId"].(string)
	u := f.upload(t, mt, base, mid, uuid.NewString(), "document", 200)
	req := object{"type": "file", "fileId": u["fileId"], "membershipId": mid, "clientMessageId": uuid.NewString()}
	msg := f.request(t, "POST", base+"/messages", mt, req, 200)
	url := base + "/messages/" + msg["messageId"].(string)
	file := "/api/v1/files/" + u["fileId"].(string)
	f.download(t, ot, file+"/content", "document")
	f.request(t, "PATCH", url, mt, object{"membershipId": mid, "text": "replace file"}, 409)
	f.request(t, "POST", url+"/recall", ot, object{"membershipId": g["membershipId"]}, 200)
	for _, token := range []string{ot, mt} {
		f.request(t, "GET", file+"/content", token, nil, 404)
		f.request(t, "GET", file+"/thumbnail", token, nil, 404)
		if files := f.request(t, "GET", base+"/files", token, nil, 200); len(files["items"].([]any)) != 0 {
			t.Fatal(files)
		}
		if item := f.request(t, "GET", base+"/messages", token, nil, 200)["items"].([]any)[0].(object); item["type"] != "recalled" || item["file"] != nil {
			t.Fatal(item)
		}
	}
	if got := f.request(t, "POST", base+"/messages", mt, req, 200); got["file"] != nil || got["type"] != "recalled" {
		t.Fatal(got)
	}
}
