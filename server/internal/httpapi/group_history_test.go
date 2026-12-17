package httpapi_test

import (
	"slices"
	"testing"

	"github.com/google/uuid"
)

func checkSequences(t *testing.T, page object, want ...string) {
	t.Helper()
	items := page["items"].([]any)
	got := make([]string, len(items))
	for i, item := range items {
		got[i] = item.(object)["seq"].(string)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got sequences %v, want %v", got, want)
	}
}

func TestGroupHistoryPolicy(t *testing.T) {
	dir := t.TempDir()
	f := start(t, dir)
	_, owner := f.user(t, "owner")
	aid, admin := f.user(t, "admin")
	uid, guest := f.user(t, "guest")
	req := object{"kind": "group", "clientRequestId": uuid.NewString(), "title": "共享历史", "memberIds": []string{aid, uid}}
	group := f.request(t, "POST", conversations, owner, req, 200)
	if group["historyPolicy"].(object)["mode"] != "all" {
		t.Fatal(group)
	}
	base := conversations + "/" + group["conversationId"].(string)
	policy := base + "/history-policy"
	oid := group["membershipId"].(string)
	send := func(text string) {
		t.Helper()
		f.request(t, "POST", base+"/messages", owner, object{
			"membershipId": oid, "clientMessageId": uuid.NewString(), "type": "text", "text": text,
		}, 200)
	}
	change := func(token, mid string, scope object, status int) object {
		t.Helper()
		return f.request(t, "PUT", policy, token, object{"membershipId": mid, "historyPolicy": scope}, status)
	}
	all, none, last := object{"mode": "all"}, object{"mode": "none"}, object{"mode": "last", "count": 2}
	req["historyPolicy"] = all
	f.request(t, "POST", conversations, owner, req, 200)
	req["historyPolicy"] = none
	f.request(t, "POST", conversations, owner, req, 409)
	for _, bad := range []object{{}, {"mode": "unknown"}, {"mode": "last"}, {"mode": "last", "count": 0},
		{"mode": "last", "count": -1}, {"mode": "last", "count": 2147483648}, {"mode": "none", "count": 1}, {"mode": "all", "count": 0}} {
		change(owner, oid, bad, 400)
	}
	change(owner, uuid.NewString(), last, 403)
	change(guest, oid, last, 403)
	send("one")
	send("two")
	f.request(t, "GET", base+"/messages", guest, nil, 404)
	mid := f.decide(t, admin, f.pending(t, admin), "accept", 200)["membershipId"].(string)
	summary := func(token string) object {
		t.Helper()
		return f.request(t, "GET", conversations, token, nil, 200)["items"].([]any)[0].(object)
	}
	if item := summary(admin); item["visibleFromSeq"] != "1" || item["readSeq"] != "2" || item["unreadCount"] != "0" || item["lastMessage"].(object)["text"] != "two" {
		t.Fatal(item)
	}
	checkSequences(t, f.request(t, "GET", base+"/messages", admin, nil, 200), "1", "2")
	change(admin, mid, none, 403)
	f.request(t, "PUT", base+"/members/"+aid+"/role", owner, object{"membershipId": oid, "role": "admin"}, 200)
	if err := change(admin, mid, none, 403); err["code"] != "GROUP_FORBIDDEN" {
		t.Fatal(err)
	}
	if got := change(owner, oid, last, 200)["historyPolicy"].(object); got["mode"] != "last" || got["count"] != float64(2) {
		t.Fatal(got)
	}
	send("three")
	send("four")
	f.close()
	f = start(t, dir)
	// The invitation predates the policy change. Both the limit and the latest
	// sequence must come from the acceptance transaction.
	inv := f.pending(t, guest)
	gid := f.decide(t, guest, inv, "accept", 200)["membershipId"].(string)
	sync := f.request(t, "GET", "/api/v1/sync/conversations", guest, nil, 200)["items"].([]any)[0].(object)
	if sync["historyPolicy"].(object)["count"] != float64(2) || sync["visibleFromSeq"] != "3" || sync["readSeq"] != "4" || sync["unreadCount"] != "0" {
		t.Fatal(sync)
	}
	change(owner, oid, none, 200)
	send("five")
	f.decide(t, guest, inv, "accept", 200)
	if item := summary(guest); item["historyPolicy"].(object)["mode"] != "none" || item["visibleFromSeq"] != "3" || item["readSeq"] != "4" || item["unreadCount"] != "1" {
		t.Fatal(item)
	}
	checkSequences(t, f.request(t, "GET", base+"/messages?beforeSeq=5", guest, nil, 200), "3", "4")
	checkSequences(t, f.request(t, "GET", base+"/messages?afterSeq=0", guest, nil, 200), "3", "4", "5")
	checkSequences(t, f.request(t, "GET", base+"/messages?beforeSeq=3", guest, nil, 200))
	checkSequences(t, f.request(t, "GET", base+"/messages", admin, nil, 200), "1", "2", "3", "4", "5")
	f.request(t, "POST", base+"/leave", guest, object{"membershipId": gid}, 200)
	change(owner, oid, object{"mode": "last", "count": 100}, 200)
	inv = f.request(t, "POST", base+"/invitations", owner, object{"membershipId": oid, "userId": uid}, 200)
	f.decide(t, guest, inv, "accept", 200)
	if item := summary(guest); item["membershipId"] == gid || item["visibleFromSeq"] != "1" || item["readSeq"] != "5" || item["unreadCount"] != "0" {
		t.Fatal(item)
	}
	change(owner, oid, all, 200)
	if got := summary(owner)["historyPolicy"].(object); got["mode"] != "all" || len(got) != 1 {
		t.Fatal(got)
	}
}

func TestGroupFileGallery(t *testing.T) {
	f := withStorage(t, t.TempDir(), "disk")
	ownerID, owner := f.user(t, "owner")
	guestID, guest := f.user(t, "guest")
	group := f.request(t, "POST", conversations, owner, object{
		"kind": "group", "clientRequestId": uuid.NewString(), "title": "群文件", "memberIds": []string{guestID},
		"historyPolicy": object{"mode": "last", "count": 4},
	}, 200)
	base := conversations + "/" + group["conversationId"].(string)
	files := base + "/files"
	oid := group["membershipId"].(string)
	sendFile := func(dest, actor, mid, content string) object {
		t.Helper()
		file := f.upload(t, actor, dest, mid, uuid.NewString(), content, 200)
		return f.request(t, "POST", dest+"/messages", actor, object{
			"membershipId": mid, "type": "file", "clientMessageId": uuid.NewString(), "fileId": file["fileId"],
		}, 200)
	}
	const image = "\x89PNG\r\n\x1a\n"
	const video = "\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isommp42"
	f.request(t, "GET", files, "", nil, 401)
	f.request(t, "GET", files, guest, nil, 404)
	checkSequences(t, f.request(t, "GET", files, owner, nil, 200))
	hidden := sendFile(base, owner, oid, image)
	photo := sendFile(base, owner, oid, image)
	sendFile(base, owner, oid, video)
	f.request(t, "POST", base+"/messages", owner, object{
		"membershipId": oid, "clientMessageId": uuid.NewString(), "type": "text", "text": "counts towards history",
	}, 200)
	sendFile(base, owner, oid, "document")
	f.upload(t, owner, base, oid, uuid.NewString(), "unsent", 200)
	other := f.request(t, "POST", conversations, owner, object{"kind": "group", "clientRequestId": uuid.NewString(), "title": "另一群"}, 200)
	sendFile(conversations+"/"+other["conversationId"].(string), owner, other["membershipId"].(string), image)
	f.request(t, "GET", files, guest, nil, 404)
	mid := f.decide(t, guest, f.pending(t, guest), "accept", 200)["membershipId"].(string)
	for _, invalid := range []string{"category=audio", "limit=0", "limit=101", "cursor=-1", "cursor=abc", "cursor=0"} {
		f.request(t, "GET", files+"?"+invalid, guest, nil, 400)
	}
	list := func(query string) object {
		t.Helper()
		return f.request(t, "GET", files+query, guest, nil, 200)
	}
	checkSequences(t, f.request(t, "GET", files, owner, nil, 200), "5", "3", "2", "1")
	page := list("?limit=2")
	checkSequences(t, page, "5", "3")
	if page["hasMore"] != true || page["nextCursor"] != "3" {
		t.Fatal(page)
	}
	sendFile(base, guest, mid, image)
	next := list("?limit=2&cursor=" + page["nextCursor"].(string))
	checkSequences(t, next, "2")
	if next["hasMore"] != false || next["nextCursor"] != nil {
		t.Fatal(next)
	}
	entry := next["items"].([]any)[0].(object)
	if entry["category"] != "image" || entry["messageId"] != photo["messageId"] || entry["senderId"] != ownerID || entry["senderName"] != "owner" ||
		entry["conversationId"] != group["conversationId"] || entry["createdAt"] != photo["createdAt"] || entry["file"].(object)["sha256Source"] != "server" || entry["file"].(object)["isSticker"] != false ||
		entry["file"].(object)["fileId"] != photo["file"].(object)["fileId"] || entry["file"].(object)["mediaType"] != "image/png" {
		t.Fatal(entry)
	}
	checkSequences(t, list("?category=all"), "6", "5", "3", "2")
	checkSequences(t, list("?category=file"), "5")
	checkSequences(t, list("?category=video"), "3")
	images := list("?category=image&limit=1")
	checkSequences(t, images, "6")
	checkSequences(t, list("?category=image&limit=1&cursor="+images["nextCursor"].(string)), "2")
	content := func(msg object) string {
		return "/api/v1/files/" + msg["file"].(object)["fileId"].(string) + "/content"
	}
	f.request(t, "GET", content(hidden), guest, nil, 404)
	f.download(t, guest, content(photo), image)
	f.request(t, "POST", base+"/leave", guest, object{"membershipId": mid}, 200)
	f.request(t, "GET", files, guest, nil, 404)
	f.request(t, "GET", content(photo), guest, nil, 404)
	f.request(t, "PUT", base+"/history-policy", owner, object{"membershipId": oid, "historyPolicy": object{"mode": "none"}}, 200)
	inv := f.request(t, "POST", base+"/invitations", owner, object{"userId": guestID, "membershipId": oid}, 200)
	f.decide(t, guest, inv, "accept", 200)
	checkSequences(t, list(""))
	f.request(t, "GET", content(photo), guest, nil, 404)
	f.request(t, "DELETE", base+"?membershipId="+oid, owner, nil, 200)
	f.request(t, "GET", files, owner, nil, 404)
	f.request(t, "GET", files, guest, nil, 404)
}
