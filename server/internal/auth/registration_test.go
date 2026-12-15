package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"github.com/google/uuid"
)

func TestSingleUseInviteConcurrent(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	inv, err := s.CreateInvite(ctx, 1, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, name := range []string{"first", "second"} {
		go func() {
			<-start
			_, err := s.Register(ctx, RegistrationInvite, Registration{Account: name, Password: uuid.NewString(), InviteCode: inv.Code})
			results <- err
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrInvalidInvite) {
		t.Fatalf("unexpected results: %v %v", a, b)
	}
	var created int
	for _, name := range []string{"first", "second"} {
		if _, err := user.New(db).Lookup(ctx, name); err == nil {
			created++
		} else if !errors.Is(err, core.ErrNotFound) {
			t.Fatal(err)
		}
	}
	if created != 1 {
		t.Fatalf("%d accounts created", created)
	}
	rows, err := db.Read.ListInvites(ctx)
	if err != nil || len(rows) != 1 || rows[0].UsedCount != 1 {
		t.Fatal("invalid counter", err)
	}
}

func TestExpiredInvite(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	code := "EXPIRED"
	now := time.Now().UnixMilli()
	err = db.Write(ctx, func(q *query.Queries) error {
		_, err := q.CreateInvite(ctx, query.CreateInviteParams{CodeDigest: digest(code), MaxUses: 1, ExpiresAt: now, CreatedAt: now - 60000})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(db).Register(ctx, RegistrationInvite, Registration{Account: "alice", Password: uuid.NewString(), InviteCode: code})
	if !errors.Is(err, ErrInvalidInvite) {
		t.Fatal(err)
	}
}
