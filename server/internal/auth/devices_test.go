package auth

import (
	"errors"
	"sync"
	"testing"

	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/google/uuid"
)

func TestConcurrentLoginOneSessionPerType(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := New(db)
	password := uuid.NewString()
	if _, err := svc.CreateUser(ctx, "test", "name", password); err != nil {
		t.Fatal(err)
	}
	var results [2]Session
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			session, err := svc.Login(ctx, "test", password, Device{Type: "mobile", Name: uuid.NewString()})
			if err != nil {
				t.Error(err)
			}
			results[i] = session
		})
	}
	wg.Wait()
	old, current := results[0], results[1]
	if old.DeviceID > current.DeviceID {
		old, current = current, old
	}
	if current.ReplacedID != old.DeviceID || old.ReplacedID != 0 {
		t.Fatal("invalid replacement order")
	}
	if _, err := svc.Authenticate(ctx, old.Token); !errors.Is(err, ErrExpired) {
		t.Fatal("stale session", err)
	}
	if _, err := svc.Authenticate(ctx, current.Token); err != nil {
		t.Fatal(err)
	}
}
