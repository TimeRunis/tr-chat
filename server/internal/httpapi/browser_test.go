package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/google/uuid"
)

func TestBrowserSession(t *testing.T) {
	f := start(t, t.TempDir())
	password := uuid.NewString()
	if _, err := auth.New(f.db).CreateUser(t.Context(), "web", "browser", password); err != nil {
		t.Fatal(err)
	}
	login, err := json.Marshal(object{"account": "web", "password": password, "deviceName": "test-browser"})
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://chat.example"
	var cookie *http.Cookie
	request := func(method, csrf string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, origin+"/api/v1/session", bytes.NewReader(login))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		w := httptest.NewRecorder()
		f.api.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: got %d, want %d", method, w.Code, status)
		}
		return w
	}
	w := request("POST", "", 200)
	var reply struct{ Data auth.Session }
	if err = json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Data.Token != "" || reply.Data.CSRF == "" {
		t.Fatal("unexpected browser credentials")
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("bad session cookie")
	}
	cookie = cookies[0]
	request("GET", "", 200)
	request("DELETE", "", 403)
	request("DELETE", reply.Data.CSRF, 200)
	request("GET", "", 401)
}
