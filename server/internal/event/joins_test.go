package event

import (
	"errors"
	"testing"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/group/role"
	"github.com/TimeRunis/tr-chat/server/internal/message"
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
	accounts := auth.New(db)
	messages := message.New(db)
	conversations := conversation.New(db, messages)
	groups := group.New(db, conversations)
	dispatcher := New(db, messages)

	newUser := func(name string) auth.Session {
		t.Helper()
		password := uuid.NewString()
		if _, err := accounts.CreateUser(ctx, name, name, password); err != nil {
			t.Fatal(err)
		}
		session, err := accounts.Login(ctx, name, password, auth.Device{Name: "test", Type: "tablet"})
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	owner, admin, guest := newUser("owner"), newUser("admin"), newUser("guest")
	team, err := groups.CreateGroup(ctx, owner.ID, uuid.NewString(), "group", nil, nil, group.JoinOpen)
	if err != nil {
		t.Fatal(err)
	}
	m, err := groups.JoinGroup(ctx, admin.ID, team.ID, uuid.NewString(), "")
	if err != nil {
		t.Fatal(err)
	}
	setRole := func(role string) {
		t.Helper()
		if _, err := groups.SetRole(ctx, owner.ID, team.ID, admin.ID, team.Membership, role); err != nil {
			t.Fatal(err)
		}
	}
	setRole(role.Admin)
	if _, err := groups.SetJoinPolicy(ctx, admin.ID, team.ID, m.Membership, group.JoinApproval); err != nil {
		t.Fatal(err)
	}
	request, err := groups.JoinGroup(ctx, guest.ID, team.ID, uuid.NewString(), "hello")
	if err != nil {
		t.Fatal(err)
	}
	setRole(role.Member)
	// The manager no longer has access when the outbox is drained.
	var seen []int64
	_, err = dispatcher.dispatchBatch(ctx, func(device, _ int64, kind string, _ time.Time, data any) {
		if kind == "join_request.changed" {
			seen = append(seen, device)
		}
	})
	if err != nil || len(seen) != 1 || seen[0] != owner.DeviceID {
		t.Fatal(seen, err)
	}
	setRole(role.Admin)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, actor := range []struct {
		uid                  int64
		membership, decision string
	}{{admin.ID, m.Membership, "approve"}, {owner.ID, team.Membership, "reject"}} {
		go func() {
			<-start
			_, err := groups.ReviewJoin(ctx, actor.uid, team.ID, request.ID, actor.membership, actor.decision, actor.decision)
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if !(first == nil && errors.Is(second, group.ErrJoinClosed) || second == nil && errors.Is(first, group.ErrJoinClosed)) {
		t.Fatal(first, second)
	}
	history, err := groups.MyJoins(ctx, guest.ID, request.ID+1, 10)
	if err != nil || len(history.Items) != 1 {
		t.Fatal(history, err)
	}
	got := history.Items[0]
	info, err := groups.FindGroup(ctx, guest.ID, team.ID)
	if err != nil || info.PendingID != 0 || info.Joined != (got.State == "approved") || info.Joined != (got.Membership != "") {
		t.Fatal(info, got, err)
	}
	if got.State == "approved" && got.Remark != "approve" || got.State == "rejected" && got.Remark != "reject" {
		t.Fatal("decision changed during review", got)
	}
}
