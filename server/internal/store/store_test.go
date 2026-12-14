package store

import (
	"errors"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"testing"
)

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
		"PRAGMA foreign_keys": 1, "PRAGMA user_version": 1, "PRAGMA query_only": 1,
		"SELECT count(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'": 7,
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
