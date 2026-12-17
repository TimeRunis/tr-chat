package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

func TestWriteEventWakesOnlyAfterCommit(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rollback := errors.New("rollback")
	if err := db.WriteEvent(ctx, func(*query.Queries) error { return rollback }); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	quiet := func(*query.Queries) error {
		select {
		case <-db.Events():
			return errors.New("unexpected wakeup before commit")
		default:
			return nil
		}
	}
	if err := db.Write(ctx, quiet); err != nil {
		t.Fatal(err)
	}
	if err := db.WriteEvent(ctx, quiet); err != nil {
		t.Fatal(err)
	}
	select {
	case <-db.Events():
	default:
		t.Fatal("missing wakeup after commit")
	}
}

func TestOpenAndRollback(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir() + "/中文 #1"
	db, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var mode string
	if err = db.read.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatal(mode, err)
	}
	for sql, want := range map[string]int{
		"PRAGMA foreign_keys": 1, "PRAGMA user_version": 15, "PRAGMA query_only": 1,
		"SELECT count(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'": 13,
	} {
		var n int
		if err = db.read.QueryRow(sql).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: %d %v", sql, n, err)
		}
	}
	rollback := errors.New("rollback")
	if err = db.Write(ctx, func(q *query.Queries) error {
		_, err := q.CreateUser(ctx, query.CreateUserParams{AccountKey: "test", DisplayName: "test", PasswordHash: "dummy"})
		if err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	var n int
	if err = db.read.QueryRow("SELECT count(*) FROM chat_user").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err = db.writer.Exec("PRAGMA user_version=999"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if other, err := Open(ctx, dir); err == nil {
		other.Close()
		t.Fatal("opened an unknown schema")
	}
}

func TestUpgradePreservesDirectChat(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "chat.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	schema, err := migrations.ReadFile("migrations/001_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = legacy.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	if _, err = legacy.Exec(`
	INSERT INTO chat_user(account_key,display_name,password_hash,created_at)
	VALUES ('a','A','unused',1), ('b','B','unused',1);
	INSERT INTO conversation(kind,direct_key,creator_id,client_request_id,latest_seq,last_activity_at,created_at)
	VALUES ('direct','1/2',1,'request',1,2,1);
	INSERT INTO conversation_member(conversation_id,user_id,role,membership_id,visible_from_seq,read_seq,sent_count,created_at)
	VALUES (1,1,'member','first',1,0,1,1),(1,2,'member','second',1,1,0,1);
	INSERT INTO message(conversation_id,seq,sender_id,membership_id,sender_ordinal,client_message_id,request_digest,kind,body,created_at)
	VALUES (1,1,1,'first',1,'client-1','digest','text','原有单聊',2);
	PRAGMA user_version=1;`); err != nil {
		t.Fatal(err)
	}
	if err = legacy.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Previous test data had no recorded consent. Both sides must opt in again.
	var count int
	if err := db.read.QueryRow("SELECT count(*) FROM conversation_member WHERE conversation_id=1 AND active=0").Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	msg, err := db.Read.ByID(ctx, 1)
	if err != nil || msg.Body.String != "原有单聊" {
		t.Fatal(msg, err)
	}
}

func TestUpgradeFromV2PreservesGroupAndRevokesUntypedSession(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "chat.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, file := range []string{"001_initial.sql", "002_group_roles.sql"} {
		migration, err := migrations.ReadFile("migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(migration)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec(`
	INSERT INTO chat_user(account_key,display_name,password_hash,created_at) VALUES ('alice','Alice','unused',1);
	INSERT INTO device_session(user_id,token_digest,device_name,expires_at,created_at) VALUES (1,'old-digest','phone',99,1);
	INSERT INTO chat_user(account_key,display_name,password_hash,created_at) VALUES ('bob','Bob','unused',1);
	INSERT INTO conversation(kind,title,creator_id,client_request_id,last_activity_at,created_at,latest_seq) VALUES ('group','群聊',1,'request',2,1,8);
	INSERT INTO conversation_member(conversation_id,user_id,role,membership_id,visible_from_seq,read_seq,created_at)
	VALUES (1,1,'owner','old-member',1,0,1),(1,2,'member','later-member',5,7,2);
	PRAGMA user_version=2;`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	current, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer current.Close()
	session, err := current.Read.CurrentSession(ctx, query.CurrentSessionParams{TokenDigest: "old-digest", ExpiresAt: 2})
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(session, err)
	}
	actor, err := current.Read.GroupActor(ctx, query.GroupActorParams{ConversationID: 1, UserID: 1})
	if err != nil || actor.Role != "owner" || actor.MembershipID != "old-member" || actor.JoinPolicy != "approval" {
		t.Fatal(actor, err)
	}
	var visible, joined, read int64
	if err := current.read.QueryRow("SELECT visible_from_seq,joined_seq,read_seq FROM conversation_member WHERE user_id=2").Scan(&visible, &joined, &read); err != nil || visible != 5 || joined != 4 || read != 7 || actor.HistoryLimit.Valid {
		t.Fatal("incorrect history migration", visible, joined, read, actor.HistoryLimit, err)
	}
	if invites, err := current.Read.ListInvites(ctx); err != nil || len(invites) != 0 {
		t.Fatal(invites, err)
	}
}

func TestUpgradeFromV3PreservesInvites(t *testing.T) {
	dir := t.TempDir()
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "chat.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	for _, file := range []string{"001_initial.sql", "002_group_roles.sql", "003_registration_invites.sql"} {
		migration, err := migrations.ReadFile("migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = legacy.Exec(string(migration)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := legacy.Exec(`
	INSERT INTO registration_invite(code_digest, max_uses, used_count, created_at, expires_at)
	VALUES ('first', 1, 1, 1, 99), ('second', 1, 0, 1, 99);
	PRAGMA user_version=3;`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	db, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Read.ListInvites(ctx)
	if err != nil || len(rows) != 2 || rows[0].CodeCiphertext != nil || rows[0].UsedCount != 0 || rows[1].UsedCount != 1 {
		t.Fatal("incorrect legacy invite state", err)
	}
	if id, err := db.Read.CheckInvite(ctx, query.CheckInviteParams{CodeDigest: "second", ExpiresAt: 2}); err != nil || id != 2 {
		t.Fatal("lost the active invite", err)
	}
}
