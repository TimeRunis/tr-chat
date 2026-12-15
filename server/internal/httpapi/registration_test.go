package httpapi_test

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/chat"
	"github.com/google/uuid"
)

func TestRegistrationModes(t *testing.T) {
	dir := t.TempDir()
	f := startWithMode(t, dir, chat.RegistrationOpen)
	if mode := f.request(t, "GET", "/api/v1/registration", "", nil, 200)["mode"]; mode != "open" {
		t.Fatal(mode)
	}
	inv, err := chat.New(f.db).CreateInvite(t.Context(), 1, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	req := object{"account": " Café ", "displayName": "春天", "password": uuid.NewString(), "inviteCode": inv.Code}
	registered := f.request(t, "POST", "/api/v1/register", "", req, 200)
	if registered["displayName"] != "春天" || registered["userId"] == nil || len(registered) != 2 {
		t.Fatal("expected only user ID and display name")
	}
	req["account"] = "CAFe\u0301"
	if code := f.request(t, "POST", "/api/v1/register", "", req, 409)["code"]; code != "ACCOUNT_EXISTS" {
		t.Fatal(code)
	}
	f.close()

	f = startWithMode(t, dir, chat.RegistrationClosed)
	if mode := f.request(t, "GET", "/api/v1/registration", "", nil, 200)["mode"]; mode != "closed" {
		t.Fatal(mode)
	}
	req["account"] = "private"
	if code := f.request(t, "POST", "/api/v1/register", "", req, 403)["code"]; code != "REGISTRATION_CLOSED" {
		t.Fatal(code)
	}
	// The local administrator path and existing accounts remain available.
	f.user(t, "private")
	login := object{"account": "café", "password": req["password"], "deviceName": "mobile", "deviceType": "mobile"}
	if got := f.request(t, "POST", "/api/v1/session", "", login, 200); got["userId"] != registered["userId"] || got["token"] == nil {
		t.Fatal("existing user cannot log in")
	}
	f.close()

	f = start(t, dir)
	if mode := f.request(t, "GET", "/api/v1/registration", "", nil, 200)["mode"]; mode != "invite" {
		t.Fatal(mode)
	}
	req["account"] = "new"
	req["inviteCode"] = " " + strings.ToLower(inv.Code) + " "
	delete(req, "displayName")
	if name := f.request(t, "POST", "/api/v1/register", "", req, 200)["displayName"]; name != "new" {
		t.Fatal(name)
	}
	req["account"] = "another"
	if code := f.request(t, "POST", "/api/v1/register", "", req, 403)["code"]; code != "INVITE_INVALID" {
		t.Fatal(code)
	}
	login["account"] = "new"
	f.request(t, "POST", "/api/v1/session", "", login, 200)
}

func TestInviteRegistrationValidation(t *testing.T) {
	f := start(t, t.TempDir())
	ctx := t.Context()
	s := chat.New(f.db)
	req := object{"account": "alex", "password": uuid.NewString()}
	check := func(status int, expected string) {
		t.Helper()
		if code := f.request(t, "POST", "/api/v1/register", "", req, status)["code"]; code != expected {
			t.Fatalf("got %v, want %s", code, expected)
		}
	}
	check(400, "INVITE_REQUIRED")
	req["inviteCode"] = "not-valid"
	check(403, "INVITE_INVALID")
	revoked, err := s.CreateInvite(ctx, 1, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RevokeInvite(ctx, revoked.ID); err != nil {
		t.Fatal(err)
	}
	req["inviteCode"] = revoked.Code
	check(403, "INVITE_INVALID")

	inv, err := s.CreateInvite(ctx, 2, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	req["inviteCode"] = fmt.Sprintf("%x", sha256.Sum256([]byte(inv.Code)))
	check(400, "INVITE_FORMAT")
	req["inviteCode"] = "CODE= " + inv.Code[:8] + "\u200b\n" + inv.Code[8:] + "\ufeff"
	req["password"] = "short"
	check(400, "INVALID_REQUEST")
	req["password"] = uuid.NewString()
	req["mode"] = "open"
	check(400, "INVALID_REQUEST")
	delete(req, "mode")
	f.request(t, "POST", "/api/v1/register", "", req, 200)
	check(409, "ACCOUNT_EXISTS")
	row, err := f.db.Read.ListInvites(ctx)
	if err != nil || len(row) != 2 || row[0].UsedCount != 1 || row[1].UsedCount != 0 {
		t.Fatal("incorrect invite consumption", err)
	}
	req["account"] = "sam"
	f.request(t, "POST", "/api/v1/register", "", req, 200)
	req["account"] = "overflow"
	check(403, "INVITE_INVALID")
	row, err = f.db.Read.ListInvites(ctx)
	if err != nil || row[0].UsedCount != 2 {
		t.Fatal("invite limit was not enforced")
	}
}

func TestRegisterClosedOnInvalidMode(t *testing.T) {
	f := startWithMode(t, t.TempDir(), chat.RegistrationMode("typo"))
	f.request(t, "POST", "/api/v1/register", "", object{"account": "bad", "password": uuid.NewString()}, 403)
	if mode := f.request(t, "GET", "/api/v1/registration", "", nil, 200)["mode"]; mode != "closed" {
		t.Fatal(mode)
	}
}
