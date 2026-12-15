// Package store owns the SQLite connection pools and serializes short writes.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

var ErrBusy = errors.New("write queue unavailable")

type write struct {
	ctx  context.Context
	fn   func(*query.Queries) error
	done chan error
}

type DB struct {
	dir          string
	read, writer *sql.DB
	Read         *query.Queries
	queue        chan write
	mu           sync.RWMutex
	closed       bool
	stopped      chan struct{}
	events       chan struct{}
}

func Open(ctx context.Context, dir string) (*DB, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("empty data directory")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	path := filepath.ToSlash(filepath.Join(abs, "chat.db"))
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path}
	base := uri.String() + "?_pragma=busy_timeout(3000)&_pragma=foreign_keys(1)"
	writer, err := sql.Open("sqlite", base+"&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	writer.SetMaxOpenConns(1)
	if err = migrate(ctx, writer); err != nil {
		writer.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	reader, err := sql.Open("sqlite", base+"&mode=ro&_pragma=query_only(1)")
	if err != nil {
		writer.Close()
		return nil, err
	}
	reader.SetMaxOpenConns(4)
	if err = reader.PingContext(ctx); err != nil {
		reader.Close()
		writer.Close()
		return nil, err
	}
	db := &DB{dir: abs, read: reader, writer: writer, Read: query.New(reader), queue: make(chan write, 128), stopped: make(chan struct{}), events: make(chan struct{}, 1)}
	go db.run()
	return db, nil
}

func (db *DB) DataDir() string { return db.dir }

func migrate(ctx context.Context, db *sql.DB) error {
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > len(files) {
		return fmt.Errorf("unsupported schema version %d", version)
	}
	for i, f := range files {
		if !strings.HasPrefix(f.Name(), fmt.Sprintf("%03d_", i+1)) {
			return fmt.Errorf("unexpected migration %s", f.Name())
		}
		if i < version {
			continue
		}
		data, err := migrations.ReadFile("migrations/" + f.Name())
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, string(data)); err != nil {
			return fmt.Errorf("%s: %w", f.Name(), err)
		}
		if _, err = tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Write waits for the final transaction result, even if the request is
// cancelled. Callers may safely collect results in variables captured by fn.
func (db *DB) Write(ctx context.Context, fn func(*query.Queries) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	job := write{ctx, fn, make(chan error, 1)}
	db.mu.RLock()
	if db.closed {
		db.mu.RUnlock()
		return ErrBusy
	}
	select {
	case db.queue <- job:
		db.mu.RUnlock()
		return <-job.done
	default:
		db.mu.RUnlock()
		return ErrBusy
	}
}

func (db *DB) run() {
	defer close(db.stopped)
	for job := range db.queue {
		job.done <- db.transaction(job)
	}
}

func (db *DB) transaction(job write) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("write transaction panic: %v", p)
		}
	}()
	tx, err := db.writer.BeginTx(job.ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = job.fn(query.New(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) Ping(ctx context.Context) error {
	var n int
	return db.read.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM chat_user)").Scan(&n)
}

func (db *DB) Close() error {
	db.mu.Lock()
	if !db.closed {
		db.closed = true
		close(db.queue)
	}
	db.mu.Unlock()
	<-db.stopped
	return errors.Join(db.read.Close(), db.writer.Close())
}

// WriteEvent wakes the local outbox consumer only after the transaction commits.
// The persistent outbox remains authoritative if the wakeup is coalesced.
func (db *DB) WriteEvent(ctx context.Context, fn func(*query.Queries) error) error {
	if err := db.Write(ctx, fn); err != nil {
		return err
	}
	select {
	case db.events <- struct{}{}:
	default:
	}
	return nil
}

func (db *DB) Events() <-chan struct{} { return db.events }
