package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/app"
	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/invitation"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
)

type fixture struct {
	db  *store.DB
	api *app.App
	srv *httptest.Server
}

func start(t *testing.T, dir string) *fixture {
	t.Helper()
	return startWithMode(t, dir, auth.RegistrationInvite)
}
func startWithMode(t *testing.T, dir string, mode auth.RegistrationMode) *fixture {
	t.Helper()
	db, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	api := app.New(db, mode, nil)
	f := &fixture{db, api, httptest.NewServer(api)}
	t.Cleanup(f.close)
	return f
}
func (f *fixture) close() {
	if f.db == nil {
		return
	}
	f.srv.Close()
	f.api.Close()
	f.db.Close()
	f.db = nil
}

type object = map[string]any

func (f *fixture) request(t *testing.T, method, path, token string, body any, status int) object {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.NewRequestWithContext(t.Context(), method, f.srv.URL+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set("Content-Type", "application/json")
	resp, err := f.srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var v object
	if err = json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != status || v["requestId"] == nil || v["requestId"] != resp.Header.Get("X-Request-ID") {
		t.Fatalf("%s %s: status=%d code=%v", method, path, resp.StatusCode, v["code"])
	}
	if status == 200 {
		return v["data"].(object)
	}
	return v
}

func (f *fixture) user(t *testing.T, account string) (string, string) {
	t.Helper()
	password := uuid.NewString()
	if _, err := auth.New(f.db).CreateUser(t.Context(), account, account, password); err != nil {
		t.Fatal(err)
	}
	s := f.request(t, "POST", "/api/v1/session", "", object{"account": strings.ToUpper(account), "password": password, "deviceName": "test", "deviceType": "mobile"}, 200)
	return s["userId"].(string), s["token"].(string)
}
func (f *fixture) socket(t *testing.T, token string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.srv.URL, "http")+"/ws/v1", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	read(t, c, "session.ready")
	return c
}

func read(t *testing.T, c *websocket.Conn, kind string) object {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var v object
	if err := wsjson.Read(ctx, c, &v); err != nil {
		t.Fatal(err)
	}
	if v["type"] != kind || v["version"] != float64(1) || v["eventId"] == nil {
		t.Fatalf("unexpected event %v", v)
	}
	return v["data"].(object)
}

func TestDirectChatAndRestart(t *testing.T) {
	dir := t.TempDir()
	f := start(t, dir)
	f.request(t, "GET", "/healthz", "", nil, 200)
	f.request(t, "GET", "/api/v1/session", "", nil, 401)
	aid, a := f.user(t, "alice")
	bid, b := f.user(t, "bob")
	_, other := f.user(t, "other")
	if user := f.request(t, "GET", "/api/v1/users?account=bob", a, nil, 200); user["userId"] != bid {
		t.Fatal(user)
	}
	direct := func(token, peer string) object {
		return f.request(t, "POST", "/api/v1/conversations", token, object{"kind": "direct", "peerId": peer, "clientRequestId": uuid.NewString()}, 200)
	}
	wa, wb := f.socket(t, a), f.socket(t, b)
	pending := direct(a, bid)
	if pending["state"] != "pending" || pending["membershipId"] != nil {
		t.Fatal(pending)
	}
	read(t, wb, "invitation.changed")
	f.decide(t, b, pending, "accept", 200)
	for _, conn := range []*websocket.Conn{wa, wb} {
		read(t, conn, "invitation.changed")
		read(t, conn, "conversation.changed")
	}
	ca, cb := direct(a, bid), direct(b, aid)
	if ca["conversationId"] != cb["conversationId"] || ca["membershipId"] == cb["membershipId"] {
		t.Fatal(ca, cb)
	}
	path := "/api/v1/conversations/" + ca["conversationId"].(string) + "/messages"

	req := object{"membershipId": ca["membershipId"], "type": "text", "text": "你好 👋", "clientMessageId": uuid.NewString()}
	first := f.request(t, "POST", path, a, req, 200)
	if first["seq"] != "1" || first["senderId"] != aid {
		t.Fatal(first)
	}
	for conn, member := range map[*websocket.Conn]any{wa: ca["membershipId"], wb: cb["membershipId"]} {
		event := read(t, conn, "message.created")
		if event["membershipId"] != member || event["message"].(object)["text"] != req["text"] {
			t.Fatal(event)
		}
	}
	if f.request(t, "POST", path, a, req, 200)["messageId"] != first["messageId"] {
		t.Fatal("duplicate message")
	}
	f.request(t, "GET", path, other, nil, 404)
	f.request(t, "POST", path, other, req, 403)
	f.request(t, "POST", path, b, req, 403)
	req["text"] = "different"
	f.request(t, "POST", path, a, req, 409)
	for i := 2; i <= 4; i++ {
		req["clientMessageId"] = uuid.NewString()
		req["text"] = fmt.Sprint(i)
		if got := f.request(t, "POST", path, a, req, 200); got["seq"] != fmt.Sprint(i) {
			t.Fatal(got)
		}
	}
	list := f.request(t, "GET", "/api/v1/conversations", b, nil, 200)["items"].([]any)[0].(object)
	if list["unreadCount"] != "4" || list["lastMessage"].(object)["seq"] != "4" || list["title"] != "alice" {
		t.Fatal(list)
	}
	syncPage := f.request(t, "GET", "/api/v1/sync/conversations", a, nil, 200)
	if syncPage["items"].([]any)[0].(object)["unreadCount"] != "0" {
		t.Fatal(syncPage)
	}
	for i := 2; i <= 4; i++ {
		if got := read(t, wb, "message.created")["message"].(object)["seq"]; got != fmt.Sprint(i) {
			t.Fatal(got)
		}
	}
	readPath := strings.TrimSuffix(path, "messages") + "read"
	for _, seq := range []string{"3", "2"} {
		state := f.request(t, "PUT", readPath, b, object{"membershipId": cb["membershipId"], "readSeq": seq}, 200)
		if state["readSeq"] != "3" || state["unreadCount"] != "1" {
			t.Fatal(state)
		}
	}
	if got := read(t, wb, "read.updated"); got["readSeq"] != "3" {
		t.Fatal(got)
	}
	f.request(t, "PUT", readPath, b, object{"membershipId": cb["membershipId"], "readSeq": "5"}, 400)
	filter := f.request(t, "GET", "/api/v1/conversations?ids="+cb["conversationId"].(string)+",9999", b, nil, 200)
	if len(filter["items"].([]any)) != 1 {
		t.Fatal(filter)
	}
	f.close()
	f = start(t, dir)
	f.request(t, "GET", path+"?afterSeq=2&beforeSeq=4", b, nil, 400)
	for _, tc := range []struct {
		suffix, first, last string
		next                any
	}{
		{"?limit=2", "3", "4", "3"},
		{"?beforeSeq=3&limit=2", "1", "2", nil},
		{"?afterSeq=1&limit=2", "2", "3", "3"},
	} {
		page := f.request(t, "GET", path+tc.suffix, b, nil, 200)
		items := page["items"].([]any)
		if len(items) != 2 || items[0].(object)["seq"] != tc.first || items[1].(object)["seq"] != tc.last || page["nextCursor"] != tc.next {
			t.Fatal(page)
		}
	}
	if f.request(t, "POST", path, a, req, 200)["seq"] != "4" {
		t.Fatal("lost idempotency after restart")
	}
	if got := f.request(t, "GET", "/api/v1/sync/conversations", b, nil, 200)["items"].([]any)[0].(object); got["readSeq"] != "3" {
		t.Fatal(got)
	}
	ws := f.socket(t, b)
	f.request(t, "DELETE", "/api/v1/session", b, nil, 200)
	f.request(t, "GET", path, b, nil, 401)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for {
		if _, _, err := ws.Read(ctx); err != nil {
			if ctx.Err() != nil {
				t.Fatal("logout did not close socket")
			}
			break
		}
	}
}

func TestConcurrentRetry(t *testing.T) {
	f := start(t, t.TempDir())
	svc := auth.New(f.db)
	messages := message.New(f.db)
	conversations := conversation.New(f.db, messages)
	user, err := svc.CreateUser(t.Context(), "aa", "A", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	peer, err := svc.CreateUser(t.Context(), "bb", "B", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	_, inv, err := conversations.Direct(t.Context(), user, peer, uuid.NewString())
	if err != nil || inv == nil {
		t.Fatal("missing invitation", err)
	}
	if _, err = invitation.New(f.db).DecideInvitation(t.Context(), peer, inv.ID, "accept"); err != nil {
		t.Fatal(err)
	}
	c, _, err := conversations.Direct(t.Context(), user, peer, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 12 {
		req := message.MessageRequest{ClientID: uuid.NewString(), Membership: c.Membership, Type: "text", Text: fmt.Sprint(i)}
		for range 3 {
			wg.Go(func() {
				if _, err := messages.Send(t.Context(), user, c.ID, req); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	page, err := messages.History(t.Context(), peer, c.ID, 0, 0, 100)
	if err != nil || len(page.Items) != 12 {
		t.Fatalf("count %d: %v", len(page.Items), err)
	}
	for i, m := range page.Items {
		if m.Seq != int64(i+1) {
			t.Fatal(m)
		}
	}
}
