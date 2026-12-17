package httpapi_test

import (
	"testing"

	"github.com/google/uuid"
)

const conversations = "/api/v1/conversations"

const inbox = "/api/v1/invitations"

func (f *fixture) decide(t *testing.T, token string, inv object, decision string, status int) object {
	t.Helper()
	return f.request(t, "PUT", inbox+"/"+inv["invitationId"].(string), token, object{"decision": decision}, status)
}
func (f *fixture) pending(t *testing.T, token string) object {
	t.Helper()
	items := f.request(t, "GET", inbox, token, nil, 200)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected one invitation, got %v", items)
	}
	return items[0].(object)
}

func TestGroupLifecycle(t *testing.T) {
	dir := t.TempDir()
	f := start(t, dir)
	member, mt := f.user(t, "member")
	admin, at := f.user(t, "admin")
	owner, ot := f.user(t, "owner")
	outsider, xt := f.user(t, "outside")
	adminWS := f.socket(t, at)
	req := object{"kind": "group", "clientRequestId": uuid.NewString(), "title": " 仲夏夜 ", "memberIds": []string{admin, member, member, owner}, "historyPolicy": object{"mode": "none"}}
	created := f.request(t, "POST", conversations, ot, req, 200)
	cid := created["conversationId"].(string)
	oid := created["membershipId"].(string)
	if created["role"] != "owner" || created["title"] != "仲夏夜" || created["kind"] != "group" {
		t.Fatal(created)
	}
	base := conversations + "/" + cid
	members := base + "/members"
	messages := base + "/messages"
	read(t, adminWS, "invitation.changed")
	f.decide(t, mt, f.pending(t, mt), "accept", 200)
	f.decide(t, at, f.pending(t, at), "accept", 200)
	read(t, adminWS, "invitation.changed")
	change := read(t, adminWS, "conversation.changed")
	if change["conversationId"] != cid || change["active"] != true {
		t.Fatal(change)
	}
	aid := change["membershipId"].(string)

	summary := func(token string) object {
		page := f.request(t, "GET", conversations, token, nil, 200)
		items := page["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("expected exactly one conversation: %v", page)
		}
		return items[0].(object)
	}
	mid := summary(mt)["membershipId"].(string)
	roster := f.request(t, "GET", members, mt, nil, 200)["items"].([]any)
	if len(roster) != 3 || roster[0].(object)["userId"] != owner || roster[1].(object)["userId"] != member || roster[2].(object)["userId"] != admin {
		t.Fatal(roster)
	}
	f.request(t, "GET", members, xt, nil, 404)
	f.request(t, "GET", messages, xt, nil, 404)
	f.request(t, "PATCH", base, xt, object{"membershipId": oid, "title": "test"}, 403)
	setRole := func(token, actor, target, role string, status int) object {
		t.Helper()
		return f.request(t, "PUT", members+"/"+target+"/role", token, object{"membershipId": actor, "role": role}, status)
	}
	remove := func(token, actor, target string, status int) {
		t.Helper()
		f.request(t, "DELETE", members+"/"+target+"?membershipId="+actor, token, nil, status)
	}
	add := func(token, actor, target string, status int) object {
		t.Helper()
		return f.request(t, "POST", base+"/invitations", token, object{"membershipId": actor, "userId": target}, status)
	}
	rename := func(token, actor string, status int) {
		t.Helper()
		f.request(t, "PATCH", base, token, object{"membershipId": actor, "title": "新群名"}, status)
	}
	send := func(token, actor, text string, status int) object {
		t.Helper()
		return f.request(t, "POST", messages, token, object{"clientMessageId": uuid.NewString(), "membershipId": actor, "type": "text", "text": text}, status)
	}
	// Only the owner may change roles, set history visibility or dissolve the group.
	setRole(mt, mid, member, "admin", 403)
	setRole(ot, oid, owner, "member", 403)
	setRole(ot, oid, admin, "owner", 400)
	f.request(t, "POST", base+"/leave", ot, object{"membershipId": oid}, 403)
	add(mt, mid, outsider, 403)
	remove(mt, mid, admin, 403)
	rename(mt, mid, 403)
	if got := setRole(ot, oid, admin, "admin", 200); got["role"] != "admin" || got["membershipId"] != aid {
		t.Fatal(got)
	}
	read(t, adminWS, "conversation.changed")
	roster = f.request(t, "GET", members, mt, nil, 200)["items"].([]any)
	if len(roster) != 3 || roster[0].(object)["userId"] != owner || roster[1].(object)["userId"] != admin || roster[2].(object)["userId"] != member {
		t.Fatal("expected owner, admin, member", roster)
	}
	setRole(at, aid, member, "admin", 403)
	setRole(at, aid, admin, "member", 403)
	f.request(t, "DELETE", base+"?membershipId="+aid, at, nil, 403)
	remove(at, aid, owner, 403)
	remove(ot, oid, admin, 403)
	rename(at, aid, 200)
	read(t, adminWS, "conversation.changed")
	if got := summary(at); got["role"] != "admin" || got["title"] != "新群名" {
		t.Fatal(got)
	}
	// Retrying the original creation does not revert edits or re-add members.
	req["memberIds"] = []string{member, admin}
	if got := f.request(t, "POST", conversations, ot, req, 200); got["conversationId"] != cid || got["title"] != "新群名" {
		t.Fatal(got)
	}
	req["title"] = "different"
	f.request(t, "POST", conversations, ot, req, 409)
	req["title"] = "仲夏夜"

	post := send(mt, mid, "旧消息", 200)
	if got := read(t, adminWS, "message.created"); got["membershipId"] != aid || got["message"].(object)["messageId"] != post["messageId"] {
		t.Fatal(got)
	}
	if got := summary(ot); got["unreadCount"] != "1" || got["lastMessage"].(object)["text"] != "旧消息" {
		t.Fatal(got)
	}
	if got := summary(mt); got["unreadCount"] != "0" {
		t.Fatal(got)
	}
	f.request(t, "PUT", base+"/read", at, object{"membershipId": aid, "readSeq": "1"}, 200)
	read(t, adminWS, "read.updated")
	xws := f.socket(t, xt)
	accept := func(inv object) string {
		read(t, xws, "invitation.changed")
		result := f.decide(t, xt, inv, "accept", 200)
		read(t, xws, "invitation.changed")
		return result["membershipId"].(string)
	}
	xid := accept(add(at, aid, outsider, 200))
	if got := read(t, xws, "conversation.changed"); got["membershipId"] != xid || got["active"] != true {
		t.Fatal(got)
	}
	if got := summary(xt); got["lastMessage"] != nil || got["visibleFromSeq"] != "2" || got["unreadCount"] != "0" {
		t.Fatal(got)
	}
	if items := f.request(t, "GET", messages+"?afterSeq=0", xt, nil, 200)["items"].([]any); len(items) != 0 {
		t.Fatal(items)
	}
	send(xt, xid, "新消息", 200)
	read(t, xws, "message.created")
	remove(at, aid, outsider, 200)
	if got := read(t, xws, "conversation.changed"); got["active"] != false || got["membershipId"] != xid || len(got) != 3 {
		t.Fatal(got)
	}
	send(xt, xid, "退出后", 403)
	f.request(t, "GET", messages, xt, nil, 404)
	send(mt, mid, "群内可见", 200)
	fresh := accept(add(ot, oid, outsider, 200))
	if fresh == xid {
		t.Fatal("reused membership id")
	}
	if got := read(t, xws, "conversation.changed"); got["membershipId"] != fresh || got["active"] != true {
		t.Fatal(got)
	}
	send(xt, xid, "旧身份", 403)
	if got := summary(xt); got["visibleFromSeq"] != "4" || got["lastMessage"] != nil || got["readSeq"] != "3" || got["unreadCount"] != "0" {
		t.Fatal(got)
	}
	if items := f.request(t, "GET", messages, xt, nil, 200)["items"].([]any); len(items) != 0 {
		t.Fatal(items)
	}
	f.request(t, "POST", base+"/leave", xt, object{"membershipId": fresh}, 200)
	setRole(ot, oid, member, "admin", 200)
	remove(at, aid, member, 403)
	setRole(ot, oid, admin, "member", 200)
	rename(at, aid, 403)
	add(at, aid, outsider, 403)
	f.request(t, "POST", base+"/leave", at, object{"membershipId": aid}, 200)
	if got := f.decide(t, at, add(ot, oid, admin, 200), "accept", 200); got["state"] != "accepted" || got["membershipId"] == aid {
		t.Fatal(got)
	}
	f.close()
	f = start(t, dir)
	if got := summary(mt); got["role"] != "admin" || got["latestSeq"] != "3" {
		t.Fatal(got)
	}
	f.request(t, "DELETE", base+"?membershipId="+oid, ot, nil, 200)
	for _, token := range []string{ot, at, mt, xt} {
		f.request(t, "GET", messages, token, nil, 404)
		f.request(t, "GET", members, token, nil, 404)
		for _, p := range []string{conversations, "/api/v1/sync/conversations"} {
			if got := f.request(t, "GET", p, token, nil, 200)["items"].([]any); len(got) != 0 {
				t.Fatal(got)
			}
		}
	}
	send(ot, oid, "不可再发", 403)
	add(ot, oid, outsider, 403)
	f.request(t, "POST", conversations, ot, req, 404)
}

func TestGroupsAreIsolatedFromDirects(t *testing.T) {
	f := start(t, t.TempDir())
	_, token := f.user(t, "creator")
	peer, peerToken := f.user(t, "peer")
	id := uuid.NewString()
	req := object{"kind": "group", "clientRequestId": id, "title": "测试", "memberIds": []string{peer, "9999"}}
	f.request(t, "POST", conversations, token, req, 404)
	if got := f.request(t, "GET", conversations, token, nil, 200)["items"].([]any); len(got) != 0 {
		t.Fatal("partial group creation", got)
	}
	f.request(t, "POST", conversations, token, object{"kind": "direct", "peerId": peer, "clientRequestId": id, "historyPolicy": object{"mode": "all"}}, 400)
	direct := f.request(t, "POST", conversations, token, object{"kind": "direct", "peerId": peer, "clientRequestId": id}, 200)
	f.decide(t, peerToken, direct, "accept", 200)
	direct = f.request(t, "GET", conversations, token, nil, 200)["items"].([]any)[0].(object)
	req["memberIds"] = []string{peer}
	f.request(t, "POST", conversations, token, req, 409)
	path := conversations + "/" + direct["conversationId"].(string)
	if _, exists := direct["historyPolicy"]; exists {
		t.Fatal("direct conversation has group settings", direct)
	}
	f.request(t, "PUT", path+"/history-policy", token, object{"membershipId": direct["membershipId"], "historyPolicy": object{"mode": "all"}}, 403)
	f.request(t, "GET", path+"/members", token, nil, 404)
	f.request(t, "DELETE", path+"?membershipId="+direct["membershipId"].(string), token, nil, 403)
	f.request(t, "PUT", path+"/members/"+peer+"/role", token, object{"membershipId": direct["membershipId"], "role": "admin"}, 403)
	if got := f.request(t, "GET", conversations, token, nil, 200)["items"].([]any); len(got) != 1 || got[0].(object)["title"] != "peer" {
		t.Fatal(got)
	}
}
