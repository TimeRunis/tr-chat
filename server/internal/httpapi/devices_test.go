package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/coder/websocket"
	"github.com/google/uuid"
)

const sessionPath = "/api/v1/session"

func waitForDisconnect(t *testing.T, c *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			if ctx.Err() != nil {
				t.Fatal("socket still active after login was replaced")
			}
			return
		}
	}
}

func TestDeviceTypesAndWebTabs(t *testing.T) {
	dir := t.TempDir()
	f := start(t, dir)
	password := uuid.NewString()
	if _, err := auth.New(f.db).CreateUser(t.Context(), "alice", "alice", password); err != nil {
		t.Fatal(err)
	}
	login := func(kind, version string) string {
		t.Helper()
		data := f.request(t, "POST", sessionPath, "", object{"account": "alice", "password": password, "deviceName": "same", "deviceType": kind, "clientVersion": version}, 200)
		if data["deviceType"] != kind || data["clientVersion"] != version || data["deviceSessionId"] == nil || data["replacedId"] != nil {
			t.Fatal("incorrect session fields")
		}
		return data["token"].(string)
	}
	for _, kind := range []string{"", "watch", "Mobile"} {
		f.request(t, "POST", sessionPath, "", object{"account": "alice", "password": password, "deviceName": "desktop", "deviceType": kind}, 400)
	}
	mobile := login("mobile", "1.0")
	desktop := login("desktop", "1.0")
	tablet := login("tablet", "1.0")
	ws := f.socket(t, mobile)
	_, other := f.user(t, "other")
	// A web login always uses cookies and cannot evict a native session.
	webLogin := func(kind string, want int) *http.Cookie {
		t.Helper()
		body, _ := json.Marshal(object{"account": "alice", "password": password, "deviceType": kind, "deviceName": "tabs", "clientVersion": "2.1"})
		req := httptest.NewRequest("POST", "https://chat.example"+sessionPath, bytes.NewReader(body))
		req.Header.Set("Origin", "https://chat.example")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.api.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatal(w.Code)
		}
		if want != 200 {
			return nil
		}
		var data struct{ Data auth.Session }
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || data.Data.DeviceType != "web" || data.Data.Token != "" || len(w.Result().Cookies()) != 1 {
			t.Fatal("bad browser session", err)
		}
		return w.Result().Cookies()[0]
	}
	webLogin("mobile", 400)
	cookie := webLogin("", 200)
	tab := func() *websocket.Conn {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.srv.URL, "http")+"/ws/v1", &websocket.DialOptions{HTTPHeader: http.Header{
			"Cookie": {cookie.Name + "=" + cookie.Value}, "Origin": {"https://" + strings.TrimPrefix(f.srv.URL, "http://")},
		}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		read(t, c, "session.ready")
		return c
	}
	tab1, tab2 := tab(), tab()
	f.request(t, "POST", sessionPath, "", object{"account": "alice", "password": "incorrect", "deviceName": "phone", "deviceType": "mobile"}, 401)
	f.request(t, "GET", sessionPath, mobile, nil, 200)
	current := login("mobile", "2.0")
	waitForDisconnect(t, ws)
	f.request(t, "GET", sessionPath, mobile, nil, 401)
	f.request(t, "GET", sessionPath, other, nil, 200)
	if live := f.request(t, "GET", sessionPath, current, nil, 200)["online"]; live != true {
		t.Fatal("web tabs should still be online")
	}
	webLogin("web", 200)
	waitForDisconnect(t, tab1)
	waitForDisconnect(t, tab2)
	old := httptest.NewRequest("GET", "https://chat.example"+sessionPath, nil)
	old.AddCookie(cookie)
	w := httptest.NewRecorder()
	f.api.ServeHTTP(w, old)
	if w.Code != 401 {
		t.Fatal("old web cookie accepted", w.Code)
	}
	if live := f.request(t, "GET", sessionPath, current, nil, 200)["online"]; live != false {
		t.Fatal("stale presence")
	}
	f.close()
	f = start(t, dir)
	f.request(t, "GET", sessionPath, mobile, nil, 401)
	for token, kind := range map[string]string{current: "mobile", desktop: "desktop", tablet: "tablet"} {
		if got := f.request(t, "GET", sessionPath, token, nil, 200); got["deviceType"] != kind || got["online"] != false || got["clientVersion"] == nil {
			t.Fatal("device state lost after restart", kind)
		}
	}
}

func TestPresenceAcrossDevicesAndGroups(t *testing.T) {
	f := start(t, t.TempDir())
	password := uuid.NewString()
	if _, err := auth.New(f.db).CreateUser(t.Context(), "alice", "alice", password); err != nil {
		t.Fatal(err)
	}
	login := func(kind string) object {
		t.Helper()
		return f.request(t, "POST", sessionPath, "", object{"account": "alice", "password": password, "deviceName": kind, "deviceType": kind}, 200)
	}
	first := login("mobile")
	userID := first["userId"].(string)
	mobile := first["token"].(string)
	desktop := login("desktop")["token"].(string)
	_, bob := f.user(t, "bob")
	_, stranger := f.user(t, "stranger")
	watcher := f.socket(t, bob)
	group := f.request(t, "POST", conversations, bob, object{"kind": "group", "clientRequestId": uuid.NewString(), "title": "team", "memberIds": []string{userID}}, 200)
	base := conversations + "/" + group["conversationId"].(string)
	read(t, watcher, "conversation.changed")
	current := func(token string) object {
		t.Helper()
		return f.request(t, "GET", "/api/v1/users/"+userID, token, nil, 200)
	}
	if _, ok := current(bob)["online"]; ok {
		t.Fatal("pending invitation granted presence")
	}
	joined := f.decide(t, mobile, f.pending(t, mobile), "accept", 200)
	read(t, watcher, "invitation.changed")
	read(t, watcher, "conversation.changed")
	check := func(online bool) {
		t.Helper()
		if current(bob)["online"] != online {
			t.Fatal("unexpected profile presence")
		}
		rows := f.request(t, "GET", base+"/members", bob, nil, 200)["items"].([]any)
		if len(rows) != 2 || rows[0].(object)["role"] != "owner" || rows[0].(object)["online"] != true ||
			rows[1].(object)["userId"] != userID || rows[1].(object)["online"] != online {
			t.Fatal("incorrect roster", rows)
		}
		if _, ok := current(stranger)["online"]; ok {
			t.Fatal("unrelated account can see presence")
		}
	}
	update := func(online bool) {
		t.Helper()
		ev := read(t, watcher, "presence.changed")
		if ev["userId"] != userID || ev["online"] != online || len(ev) != 2 {
			t.Fatal(ev)
		}
		check(online)
	}
	check(false)
	phone := f.socket(t, mobile)
	update(true)
	pc := f.socket(t, desktop)
	second := f.socket(t, desktop)
	if err := second.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatal(err)
	}
	f.request(t, "DELETE", sessionPath, mobile, nil, 200)
	waitForDisconnect(t, phone)
	check(true)
	if err := pc.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatal(err)
	}
	update(false)
	f.socket(t, desktop)
	update(true)
	f.request(t, "POST", base+"/leave", desktop, object{"membershipId": joined["membershipId"]}, 200)
	read(t, watcher, "conversation.changed")
	if _, ok := current(bob)["online"]; ok {
		t.Fatal("former group member can see presence")
	}
	f.request(t, "DELETE", sessionPath, desktop, nil, 200)
	// A following event acts as a barrier: no offline update should precede it.
	f.request(t, "PATCH", "/api/v1/users/me", bob, object{"displayName": "new name"}, 200)
	read(t, watcher, "profile.changed")
}

func TestDirectPeerProfile(t *testing.T) {
	f := start(t, t.TempDir())
	_, alice := f.user(t, "alice")
	bid, bob := f.user(t, "bob")
	f.socket(t, bob)
	request := object{"kind": "direct", "peerId": bid, "clientRequestId": uuid.NewString()}
	inv := f.request(t, "POST", conversations, alice, request, 200)
	if _, ok := f.request(t, "GET", "/api/v1/users?account=bob", alice, nil, 200)["online"]; ok {
		t.Fatal("unconfirmed direct")
	}
	f.decide(t, bob, inv, "accept", 200)
	peer := f.request(t, "POST", conversations, alice, request, 200)["peer"].(object)
	if peer["online"] != true || peer["userId"] != bid || peer["displayName"] != "bob" {
		t.Fatal(peer)
	}
	if f.request(t, "GET", "/api/v1/users?account=bob", alice, nil, 200)["online"] != true {
		t.Fatal("missing online status")
	}
	f.request(t, "DELETE", sessionPath, bob, nil, 200)
	peer = f.request(t, "GET", conversations, alice, nil, 200)["items"].([]any)[0].(object)["peer"].(object)
	if peer["online"] != false {
		t.Fatal(peer)
	}
}
