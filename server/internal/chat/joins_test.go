package chat

import (
	"errors"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/google/uuid"
)

func TestJoinReviewRaceAndDelayedNotification(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	newUser := func(name string) Session {
		t.Helper()
		password := uuid.NewString()
		if _, err := s.CreateUser(ctx, name, name, password); err != nil {
			t.Fatal(err)
		}
		session, err := s.Login(ctx, name, password, Device{Name: "test", Type: "tablet"})
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	owner, admin, guest := newUser("owner"), newUser("admin"), newUser("guest")
	group, err := s.CreateGroup(ctx, owner.ID, uuid.NewString(), "group", nil, nil, JoinOpen)
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.JoinGroup(ctx, admin.ID, group.ID, uuid.NewString(), "")
	if err != nil {
		t.Fatal(err)
	}
	setRole := func(role string) {
		t.Helper()
		if _, err := s.SetRole(ctx, owner.ID, group.ID, admin.ID, group.Membership, role); err != nil {
			t.Fatal(err)
		}
	}
	setRole(Admin)
	if _, err := s.SetJoinPolicy(ctx, admin.ID, group.ID, m.Membership, JoinApproval); err != nil {
		t.Fatal(err)
	}
	request, err := s.JoinGroup(ctx, guest.ID, group.ID, uuid.NewString(), "hello")
	if err != nil {
		t.Fatal(err)
	}
	setRole(Member)
	// The manager no longer has access when the outbox is drained.
	var seen []int64
	_, err = s.dispatchBatch(ctx, func(device, _ int64, kind string, _ time.Time, data any) {
		if kind == "join_request.changed" {
			seen = append(seen, device)
		}
	})
	if err != nil || len(seen) != 1 || seen[0] != owner.DeviceID {
		t.Fatal(seen, err)
	}
	setRole(Admin)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, actor := range []struct {
		uid                  int64
		membership, decision string
	}{{admin.ID, m.Membership, "approve"}, {owner.ID, group.Membership, "reject"}} {
		go func() {
			<-start
			_, err := s.ReviewJoin(ctx, actor.uid, group.ID, request.ID, actor.membership, actor.decision, actor.decision)
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if !(first == nil && errors.Is(second, ErrJoinClosed) || second == nil && errors.Is(first, ErrJoinClosed)) {
		t.Fatal(first, second)
	}
	history, err := s.MyJoins(ctx, guest.ID, request.ID+1, 10)
	if err != nil || len(history.Items) != 1 {
		t.Fatal(history, err)
	}
	got := history.Items[0]
	info, err := s.FindGroup(ctx, guest.ID, group.ID)
	if err != nil || info.PendingID != 0 || info.Joined != (got.State == "approved") || info.Joined != (got.Membership != "") {
		t.Fatal(info, got, err)
	}
	if got.State == "approved" && got.Remark != "approve" || got.State == "rejected" && got.Remark != "reject" {
		t.Fatal("decision changed during review", got)
	}
}
