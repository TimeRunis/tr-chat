package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/google/uuid"
)

func TestInviteCommandsWhileServing(t *testing.T) {
	isolateConfig(t)
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := auth.New(db)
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
	if got := command("invite-list"); !strings.Contains(got, "active") || !strings.Contains(got, code) || !strings.Contains(got, "CODE") {
		t.Fatal("unexpected invite list")
	}
	var checked bytes.Buffer
	if err := checkInvite(ctx, svc, code, &checked); err != nil || !strings.Contains(checked.String(), "ID=1") || strings.Contains(checked.String(), code) {
		t.Fatal("expected a non-consuming ID check", err)
	}
	if err := checkInvite(ctx, svc, strings.Repeat("a", 64), io.Discard); err == nil || !strings.Contains(err.Error(), "摘要") {
		t.Fatal("expected a digest-specific error")
	}
	_, err = svc.Register(ctx, auth.RegistrationInvite, auth.Registration{Account: "alex", Password: uuid.NewString(), InviteCode: code})
	if err != nil {
		t.Fatal(err)
	}
	second := command("invite-create", "-uses", "3", "-ttl", "2h")
	_, code2, _ := strings.Cut(second, "CODE=")
	if got := command("invite-list"); !strings.Contains(got, strings.TrimSpace(code2)) || !strings.Contains(got, "0/3") {
		t.Fatal("missing new invite")
	}
	command("invite-revoke", "-id", "2")
	command("invite-revoke", "-id", "2")
	listing := command("invite-list")
	if !strings.Contains(listing, "exhausted") || !strings.Contains(listing, "revoked") || !strings.Contains(listing, "0/3") || !strings.Contains(listing, code) {
		t.Fatal("expected exhausted and revoked invites")
	}
	for _, args := range [][]string{{"invite-create", "-uses", "0"}, {"invite-create", "-ttl", "0s"}, {"invite-revoke", "-id", "999"}, {"invite-revoke"}} {
		if err := runWithOutput(ctx, append(args, "-data", dir), io.Discard); err == nil {
			t.Fatal("accepted invalid command", args)
		}
	}
}

func TestRejectUnknownRegistrationMode(t *testing.T) {
	isolateConfig(t)
	t.Setenv("TR_CHAT_REGISTRATION", "invalid")
	for _, args := range [][]string{{"serve"}, {"serve", "-registration", "public"}} {
		if err := run(t.Context(), append(args, "-data", t.TempDir(), "-addr", "bad-address")); err == nil || !strings.Contains(err.Error(), "注册模式") {
			t.Fatal(err)
		}
	}
}
