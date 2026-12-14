package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/TimeRunis/tr-chat/server/internal/chat"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/google/uuid"
)

func TestInviteCommandsWhileServing(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := chat.New(db)
	command := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := runWithOutput(ctx, append(args, "-data", dir), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	created := command("invite-create")
	_, raw, ok := strings.Cut(created, "CODE=")
	code := strings.TrimSpace(raw)
	if !ok || len(code) != 26 || !strings.Contains(created, "ID=1  USES=1") {
		t.Fatal("bad invite output")
	}
	if got := command("invite-list"); !strings.Contains(got, "active") || strings.Contains(got, code) {
		t.Fatal("unexpected invite list")
	}
	_, err = svc.Register(ctx, chat.RegistrationInvite, chat.Registration{Account: "alex", Password: uuid.NewString(), InviteCode: code})
	if err != nil {
		t.Fatal(err)
	}
	command("invite-create", "-uses", "3", "-ttl", "2h")
	command("invite-revoke", "-id", "2")
	command("invite-revoke", "-id", "2")
	listing := command("invite-list")
	if !strings.Contains(listing, "exhausted") || !strings.Contains(listing, "revoked") || !strings.Contains(listing, "0/3") {
		t.Fatal("expected exhausted and revoked invites")
	}
	for _, args := range [][]string{{"invite-create", "-uses", "0"}, {"invite-create", "-ttl", "0s"}, {"invite-revoke", "-id", "999"}, {"invite-revoke"}} {
		if err := runWithOutput(ctx, append(args, "-data", dir), io.Discard); err == nil {
			t.Fatal("accepted invalid command", args)
		}
	}
}

func TestRejectUnknownRegistrationMode(t *testing.T) {
	t.Setenv("TR_CHAT_REGISTRATION", "invalid")
	for _, args := range [][]string{{"serve"}, {"serve", "-registration", "public"}} {
		if err := run(t.Context(), append(args, "-data", t.TempDir(), "-addr", "bad-address")); err == nil || !strings.Contains(err.Error(), "注册模式") {
			t.Fatal(err)
		}
	}
}
