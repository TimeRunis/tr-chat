package httpapi_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

const (
	groups  = "/api/v1/groups/"
	myJoins = "/api/v1/join-requests"
)

func TestJoinApprovalAndRemarks(t *testing.T) {
	dir := t.TempDir()
	f := start(t, dir)
	_, owner := f.user(t, "owner")
	aid, admin := f.user(t, "admin")
	uid, guest := f.user(t, "guest")
	_, other := f.user(t, "other")
	create := object{"kind": "group", "title": "夜读", "clientRequestId": uuid.NewString(), "memberIds": []string{aid}}
	group := f.request(t, "POST", conversations, owner, create, 200)
	gid, oid := group["groupId"].(string), group["membershipId"].(string)
	if group["conversationId"] != gid || group["joinPolicy"] != "approval" {
		t.Fatal(group)
	}
	create["joinPolicy"] = "approval"
	f.request(t, "POST", conversations, owner, create, 200)
	create["joinPolicy"] = "open"
	f.request(t, "POST", conversations, owner, create, 409)
	base, info := conversations+"/"+gid, groups+gid
	pending, apply := base+"/join-requests", info+"/join"
	inv := f.pending(t, admin)
	if inv["groupId"] != gid {
		t.Fatal(inv)
	}
	amid := f.decide(t, admin, inv, "accept", 200)["membershipId"].(string)
	f.request(t, "GET", info, "", nil, 401)
	found := f.request(t, "GET", info, guest, nil, 200)
	if len(found) != 4 || found["groupId"] != gid || found["title"] != "夜读" || found["joined"] != false || found["joinPolicy"] != "approval" {
		t.Fatal(found)
	}
	f.request(t, "GET", pending, admin, nil, 403)
	f.request(t, "PUT", base+"/join-policy", admin, object{"membershipId": amid, "joinPolicy": "open"}, 403)
	f.request(t, "GET", pending, guest, nil, 404)
	f.request(t, "POST", apply, guest, object{"clientRequestId": "invalid"}, 400)
	f.request(t, "POST", apply, guest, object{"clientRequestId": uuid.NewString(), "message": strings.Repeat("人", 257)}, 400)
	for _, path := range []string{base + "/messages", base + "/members", base + "/files"} {
		f.request(t, "GET", path, guest, nil, 404)
	}
	role := func(value string) {
		f.request(t, "PUT", base+"/members/"+aid+"/role", owner, object{"membershipId": oid, "role": value}, 200)
	}
	role("admin")
	guestWS := f.socket(t, guest)
	req := object{"clientRequestId": uuid.NewString(), "message": " 朋友推荐 "}
	first := f.request(t, "POST", apply, guest, req, 200)
	id := first["joinRequestId"].(string)
	if first["state"] != "pending" || first["membershipId"] != nil || first["groupId"] != gid || first["message"] != "朋友推荐" {
		t.Fatal(first)
	}
	if retry := f.request(t, "POST", apply, guest, req, 200); retry["joinRequestId"] != id {
		t.Fatal(retry)
	}
	if got := f.request(t, "POST", apply, guest, object{"clientRequestId": uuid.NewString()}, 409); got["code"] != "JOIN_REQUEST_PENDING" {
		t.Fatal(got)
	}
	f.request(t, "POST", apply, guest, object{"clientRequestId": req["clientRequestId"], "message": "changed"}, 409)
	if got := f.request(t, "GET", info, guest, nil, 200); got["pendingRequestId"] != id || got["joined"] != false {
		t.Fatal(got)
	}
	if got := f.request(t, "GET", info, other, nil, 200); got["pendingRequestId"] != nil {
		t.Fatal(got)
	}
	if rows := f.request(t, "GET", myJoins, other, nil, 200)["items"].([]any); len(rows) != 0 {
		t.Fatal(rows)
	}
	f.request(t, "GET", base+"/messages", guest, nil, 404)
	item := f.request(t, "GET", pending, admin, nil, 200)["items"].([]any)[0].(object)
	if item["applicantId"] != uid || item["applicantName"] != "guest" || item["message"] != "朋友推荐" {
		t.Fatal(item)
	}
	review := func(token, mid, id, decision, remark string, status int) object {
		t.Helper()
		return f.request(t, "PUT", pending+"/"+id, token, object{"membershipId": mid, "decision": decision, "remark": remark}, status)
	}
	review(guest, amid, id, "approve", "", 403)
	review(admin, oid, id, "approve", "", 403)
	review(admin, amid, id, "bad", "", 400)
	review(admin, amid, id, "reject", "bad\ntext", 400)
	review(admin, amid, id, "reject", strings.Repeat("a", 257), 400)
	role("member")
	review(admin, amid, id, "approve", "", 403)
	role("admin")
	result := review(admin, amid, id, "reject", " 请补充姓名 ", 200)
	if result["state"] != "rejected" || result["remark"] != "请补充姓名" {
		t.Fatal(result)
	}
	notice := read(t, guestWS, "join_request.changed")
	if notice["groupId"] != gid || notice["state"] != "rejected" || notice["joinRequestId"] != id || notice["remark"] != nil {
		t.Fatal(notice)
	}
	review(admin, amid, id, "reject", "请补充姓名", 200)
	review(admin, amid, id, "reject", "替换备注", 409)
	review(owner, oid, id, "approve", "欢迎", 409)
	if retry := f.request(t, "POST", apply, guest, req, 200); retry["state"] != "rejected" || retry["remark"] != "请补充姓名" {
		t.Fatal(retry)
	}
	f.request(t, "GET", base+"/members", guest, nil, 404)
	req = object{"clientRequestId": uuid.NewString(), "message": "小明"}
	second := f.request(t, "POST", apply, guest, req, 200)
	id = second["joinRequestId"].(string)
	for _, text := range []string{"one", "two"} {
		f.request(t, "POST", base+"/messages", owner, object{"membershipId": oid, "clientMessageId": uuid.NewString(), "type": "text", "text": text}, 200)
	}
	f.request(t, "PUT", base+"/history-policy", owner, object{"membershipId": oid, "historyPolicy": object{"mode": "last", "count": 1}}, 200)
	f.close()
	f = start(t, dir)
	if got := f.request(t, "GET", pending, owner, nil, 200)["items"].([]any); len(got) != 1 || got[0].(object)["joinRequestId"] != id {
		t.Fatal(got)
	}
	approved := review(owner, oid, id, "approve", "欢迎", 200)
	if approved["state"] != "approved" || approved["membershipId"] != nil {
		t.Fatal(approved)
	}
	review(owner, oid, id, "approve", "欢迎", 200)
	review(admin, amid, id, "reject", "", 409)
	page := f.request(t, "GET", myJoins+"?limit=1", guest, nil, 200)
	got := page["items"].([]any)[0].(object)
	if got["remark"] != "欢迎" || got["state"] != "approved" || got["title"] != "夜读" || got["membershipId"] == nil || page["hasMore"] != true {
		t.Fatal(page)
	}
	old := f.request(t, "GET", myJoins+"?cursor="+page["nextCursor"].(string), guest, nil, 200)["items"].([]any)
	if len(old) != 1 || old[0].(object)["remark"] != "请补充姓名" {
		t.Fatal(old)
	}
	for _, path := range []string{conversations, "/api/v1/sync/conversations"} {
		summary := f.request(t, "GET", path, guest, nil, 200)["items"].([]any)[0].(object)
		if summary["groupId"] != gid || summary["joinPolicy"] != "approval" || summary["visibleFromSeq"] != "2" || summary["unreadCount"] != "0" || summary["role"] != "member" || summary["membershipId"] != got["membershipId"] {
			t.Fatal(summary)
		}
	}
	checkSequences(t, f.request(t, "GET", base+"/messages", guest, nil, 200), "2")
	f.request(t, "POST", base+"/leave", guest, object{"membershipId": got["membershipId"]}, 200)
	f.request(t, "POST", apply, guest, req, 409)
	review(owner, oid, id, "approve", "欢迎", 200)
	f.request(t, "GET", base+"/members", guest, nil, 404)
	if item := f.request(t, "GET", myJoins, guest, nil, 200)["items"].([]any)[0].(object); item["membershipId"] != nil {
		t.Fatal(item)
	}
}

func TestJoinPolicyInvitationsAndDissolve(t *testing.T) {
	f := start(t, t.TempDir())
	_, owner := f.user(t, "owner")
	aid, admin := f.user(t, "admin")
	uid, guest := f.user(t, "guest")
	_, other := f.user(t, "other")
	req := object{"kind": "group", "title": "公开群", "clientRequestId": uuid.NewString(), "joinPolicy": "bad"}
	f.request(t, "POST", conversations, owner, req, 400)
	req["joinPolicy"] = "open"
	group := f.request(t, "POST", conversations, owner, req, 200)
	gid, oid := group["groupId"].(string), group["membershipId"].(string)
	base, info := conversations+"/"+gid, groups+gid
	pending, apply := base+"/join-requests", info+"/join"
	if got := f.request(t, "GET", info, guest, nil, 200); got["joinPolicy"] != "open" {
		t.Fatal(got)
	}
	join := func(token string) object {
		t.Helper()
		return f.request(t, "POST", apply, token, object{"clientRequestId": uuid.NewString()}, 200)
	}
	joined := join(admin)
	if joined["state"] != "approved" || joined["membershipId"] == nil {
		t.Fatal(joined)
	}
	amid := joined["membershipId"].(string)
	f.request(t, "PUT", base+"/members/"+aid+"/role", owner, object{"membershipId": oid, "role": "admin"}, 200)
	set := func(mode string) {
		t.Helper()
		if g := f.request(t, "PUT", base+"/join-policy", admin, object{"membershipId": amid, "joinPolicy": mode}, 200); g["joinPolicy"] != mode {
			t.Fatal(g)
		}
	}
	set("approval")
	a := join(guest)
	b := join(other)
	page := f.request(t, "GET", pending+"?limit=1", admin, nil, 200)
	if page["hasMore"] != true || page["items"].([]any)[0].(object)["joinRequestId"] != a["joinRequestId"] {
		t.Fatal(page)
	}
	next := f.request(t, "GET", pending+"?cursor="+page["nextCursor"].(string), owner, nil, 200)
	if next["hasMore"] != false || next["items"].([]any)[0].(object)["joinRequestId"] != b["joinRequestId"] {
		t.Fatal(next)
	}
	invite := func() object {
		return f.request(t, "POST", base+"/invitations", owner, object{"membershipId": oid, "userId": uid}, 200)
	}
	mid := f.decide(t, guest, invite(), "accept", 200)["membershipId"]
	checkCancelled := func(token string) {
		t.Helper()
		if got := f.request(t, "GET", myJoins, token, nil, 200)["items"].([]any)[0].(object); got["state"] != "cancelled" {
			t.Fatal(got)
		}
	}
	checkCancelled(guest)
	f.request(t, "POST", base+"/leave", guest, object{"membershipId": mid}, 200)
	previous := invite()
	third := join(guest)
	f.request(t, "PUT", pending+"/"+third["joinRequestId"].(string), owner, object{"membershipId": oid, "decision": "reject"}, 200)
	f.decide(t, guest, previous, "accept", 409)
	set("open")
	checkCancelled(other)
	if got := f.request(t, "GET", info, other, nil, 200); got["joined"] != false || got["pendingRequestId"] != nil {
		t.Fatal(got)
	}
	f.request(t, "PUT", pending+"/"+b["joinRequestId"].(string), owner, object{"membershipId": oid, "decision": "approve"}, 409)
	inv := invite()
	body := object{"clientRequestId": uuid.NewString()}
	first := f.request(t, "POST", apply, guest, body, 200)
	again := f.request(t, "POST", apply, guest, body, 200)
	if again["membershipId"] != first["membershipId"] || again["membershipId"] == mid || again["state"] != "approved" {
		t.Fatal(first, again)
	}
	f.decide(t, guest, inv, "accept", 409)
	f.request(t, "POST", apply, guest, object{"clientRequestId": uuid.NewString()}, 409)
	set("approval")
	join(other)
	f.request(t, "DELETE", base+"?membershipId="+oid, owner, nil, 200)
	checkCancelled(other)
	f.request(t, "GET", info, other, nil, 404)
	f.request(t, "POST", apply, other, object{"clientRequestId": uuid.NewString()}, 404)
	peer := object{"kind": "direct", "peerId": uid, "joinPolicy": "open", "clientRequestId": uuid.NewString()}
	f.request(t, "POST", conversations, owner, peer, 400)
	delete(peer, "joinPolicy")
	direct := f.request(t, "POST", conversations, owner, peer, 200)
	if direct["groupId"] != nil {
		t.Fatal(direct)
	}
	did := direct["conversationId"].(string)
	f.request(t, "GET", groups+did, other, nil, 404)
	f.request(t, "POST", groups+did+"/join", other, object{"clientRequestId": uuid.NewString()}, 404)
}
