package httpapi_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestDirectRequiresExplicitDecision(t *testing.T) {
	dir := t.TempDir()
	f := start(t, dir)
	aid, a := f.user(t, "alice")
	bid, b := f.user(t, "bob")
	_, other := f.user(t, "other")
	request := object{"kind": "direct", "peerId": bid, "clientRequestId": uuid.NewString()}
	inv := f.request(t, "POST", conversations, a, request, 200)
	cid := inv["conversationId"].(string)
	rev := f.request(t, "POST", conversations, b, object{"kind": "direct", "peerId": aid, "clientRequestId": uuid.NewString()}, 200)
	if rev["invitationId"] != inv["invitationId"] || rev["inviteeId"] != bid || rev["state"] != "pending" {
		t.Fatal(rev)
	}
	for _, token := range []string{a, b} {
		if items := f.request(t, "GET", conversations, token, nil, 200)["items"].([]any); len(items) != 0 {
			t.Fatal(items)
		}
		f.request(t, "GET", conversations+"/"+cid+"/messages", token, nil, 404)
		f.request(t, "POST", conversations+"/"+cid+"/messages", token, object{"membershipId": uuid.NewString(), "clientMessageId": uuid.NewString(), "type": "text", "text": "early"}, 403)
	}
	f.decide(t, a, inv, "accept", 404)
	f.decide(t, other, inv, "accept", 404)
	f.close()
	f = start(t, dir)
	pending := f.pending(t, b)
	if pending["inviterId"] != aid || pending["kind"] != "direct" {
		t.Fatal(pending)
	}
	f.decide(t, b, inv, "decline", 200)
	f.decide(t, b, inv, "accept", 409)
	if got := f.request(t, "POST", conversations, a, request, 200); got["state"] != "declined" {
		t.Fatal(got)
	}
	request["clientRequestId"] = uuid.NewString()
	next := f.request(t, "POST", conversations, a, request, 200)
	first := f.decide(t, b, next, "accept", 200)
	if again := f.decide(t, b, next, "accept", 200); again["membershipId"] != first["membershipId"] {
		t.Fatal(again)
	}
	f.decide(t, b, next, "decline", 409)
	for _, token := range []string{a, b} {
		if items := f.request(t, "GET", conversations, token, nil, 200)["items"].([]any); len(items) != 1 {
			t.Fatal(items)
		}
	}
	for _, bad := range []string{" ", "x\ny", strings.Repeat("人", 86)} {
		f.request(t, "PATCH", "/api/v1/users/me", a, object{"displayName": bad}, 400)
	}
	f.request(t, "PATCH", "/api/v1/users/me", a, object{"displayName": "other", "userId": bid}, 400)
	if got := f.request(t, "PATCH", "/api/v1/users/me", a, object{"displayName": " 小林 "}, 200); got["displayName"] != "小林" || got["userId"] != aid {
		t.Fatal(got)
	}
	if got := f.request(t, "GET", "/api/v1/session", a, nil, 200); got["displayName"] != "小林" {
		t.Fatal(got)
	}
	if got := f.request(t, "GET", conversations, b, nil, 200)["items"].([]any)[0].(object); got["title"] != "小林" {
		t.Fatal(got)
	}
}

func TestInvitationRevocation(t *testing.T) {
	f := start(t, t.TempDir())
	_, owner := f.user(t, "owner")
	adminID, admin := f.user(t, "admin")
	targetID, target := f.user(t, "target")
	group := f.request(t, "POST", conversations, owner, object{"kind": "group", "title": "Team", "memberIds": []string{adminID}, "clientRequestId": uuid.NewString()}, 200)
	base := conversations + "/" + group["conversationId"].(string)
	oid := group["membershipId"]
	f.request(t, "GET", base+"/members", admin, nil, 404)
	f.request(t, "POST", base+"/members", owner, object{"userId": targetID, "membershipId": oid}, 405)
	joined := f.decide(t, admin, f.pending(t, admin), "accept", 200)
	role := func(value string) {
		f.request(t, "PUT", base+"/members/"+adminID+"/role", owner, object{"membershipId": oid, "role": value}, 200)
	}
	role("admin")
	request := object{"userId": targetID, "membershipId": joined["membershipId"]}
	inv := f.request(t, "POST", base+"/invitations", admin, request, 200)
	if got := f.request(t, "POST", base+"/invitations", admin, request, 200); got["invitationId"] != inv["invitationId"] {
		t.Fatal(got)
	}
	role("member")
	f.decide(t, target, inv, "accept", 409)
	role("admin")
	second := f.request(t, "POST", base+"/invitations", admin, request, 200)
	f.request(t, "POST", base+"/leave", admin, object{"membershipId": joined["membershipId"]}, 200)
	f.decide(t, target, second, "accept", 409)
	f.decide(t, admin, joined, "accept", 409)
	f.request(t, "GET", base+"/members", admin, nil, 404)
	request["membershipId"] = oid
	third := f.request(t, "POST", base+"/invitations", owner, request, 200)
	f.request(t, "DELETE", base+"?membershipId="+oid.(string), owner, nil, 200)
	f.decide(t, target, third, "accept", 409)
	if got := f.request(t, "GET", inbox, target, nil, 200)["items"].([]any); len(got) != 0 {
		t.Fatal(got)
	}
}
