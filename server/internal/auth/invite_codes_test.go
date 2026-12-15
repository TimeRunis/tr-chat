package auth

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/google/uuid"
)

func TestInviteListWithLegacyAndEncryptedCodes(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	const oldCode = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	err = db.Write(ctx, func(q *query.Queries) error {
		_, err := q.CreateInvite(ctx, query.CreateInviteParams{
			CodeDigest: digest(oldCode), MaxUses: 1, ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := s.CreateInvite(ctx, 1, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Read.ListInvites(ctx)
	if err != nil || len(raw) != 2 || len(raw[0].CodeCiphertext) == 0 || bytes.Contains(raw[0].CodeCiphertext, []byte(inv.Code)) {
		t.Fatal("expected encrypted storage", err)
	}
	check := func(want string) {
		t.Helper()
		items, err := s.ListInvites(ctx)
		if err != nil || len(items) != 2 || items[0].ID != 2 || items[0].Code != want || items[1].Code != "[legacy]" || items[0].UsedCount != 0 {
			t.Fatal("incorrect code or status for mixed invite list", err)
		}
	}
	check(inv.Code)
	path := filepath.Join(dir, "invite.key")
	key, err := os.ReadFile(path)
	if err != nil || len(key) != 32 {
		t.Fatal("missing key", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check("[unavailable]")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("listing must not create a replacement key")
	}
	wrong := bytes.Clone(key)
	wrong[0] ^= 1
	if err := os.WriteFile(path, wrong, 0600); err != nil {
		t.Fatal(err)
	}
	check("[unavailable]")
	if err := os.WriteFile(path, key, 0600); err != nil {
		t.Fatal(err)
	}
	check(inv.Code)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for account, code := range map[string]string{"old": oldCode, "new": inv.Code} {
		_, err := s.Register(ctx, RegistrationInvite, Registration{Account: account, Password: uuid.NewString(), InviteCode: code})
		if err != nil {
			t.Fatal("registration should only depend on the digest", err)
		}
	}
}
