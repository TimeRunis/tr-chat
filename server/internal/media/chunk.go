package media

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

// Each PUT contains one contiguous range. Commit retries finalization after a
// disconnect following the last durable write, with no new request body.
type Chunk struct {
	Start, Length, Total int64
	Body                 io.Reader
	Commit               bool
}

var ErrOffset = errors.New("unexpected upload offset")

type progressWriter func(storage.Ref, time.Time) error

// Each checkpoint compares the exact prior reservation inside the transaction.
// A stale request cannot rewind a completed upload or replace its session.
func (s *Service) checkpoint(ctx context.Context, raw string, save func(*query.Queries, string, string, sql.NullInt64, sql.NullInt64) (int64, error)) progressWriter {
	return func(ref storage.Ref, expires time.Time) error {
		data, err := json.Marshal(ref)
		if err != nil {
			return ErrStorage
		}
		next := string(data)
		err = s.db.Write(ctx, func(q *query.Queries) error {
			n, err := save(q, raw, next, store.Millis(time.Now()), store.Millis(expires))
			if err == nil && n != 1 {
				return message.ErrFile
			}
			return err
		})
		if err == nil {
			raw = next
		}
		return err
	}
}

func (s *Service) partPath(ticket string) string {
	return filepath.Join(s.db.DataDir(), "uploads", ticket+".part")
}

func (s *Service) removePart(ticket string) error {
	if !core.ValidUUID(ticket) {
		return ErrStorage
	}
	err := os.Remove(s.partPath(ticket))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Serialize per ticket before looking up its committed offset. This server
// supports a single process per SQLite data directory.
func (s *Service) lockUpload(ticket string) error {
	if !core.ValidUUID(ticket) {
		return message.ErrFile
	}
	if _, loaded := s.uploads.LoadOrStore(ticket, struct{}{}); loaded {
		return store.ErrBusy
	}
	return nil
}

func (s *Service) stage(ctx context.Context, ref *storage.Ref, size int64, chunk Chunk, save progressWriter) (*os.File, Destination, error) {
	var next Destination
	if chunk.Commit {
		if ref.Offset != size {
			return nil, next, storage.ErrPending
		}
	} else {
		if chunk.Total != size || chunk.Length <= 0 || chunk.Start < 0 || chunk.Length > size-chunk.Start || chunk.Body == nil {
			return nil, next, core.ErrInvalid
		}
		if chunk.Length > storage.ChunkSize {
			return nil, next, ErrTooLarge
		}
		if chunk.Start != ref.Offset {
			return nil, next, ErrOffset
		}
	}
	path := s.partPath(ref.ProxyID)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, next, ErrStorage
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, next, ErrStorage
	}
	keep := false
	defer func() {
		if !keep {
			f.Close()
		}
	}()
	// A crash between fsync and SQLite commit may leave an unacknowledged tail.
	info, err := f.Stat()
	if err != nil || info.Size() < ref.Offset {
		return nil, next, ErrStorage
	}
	if info.Size() != ref.Offset && f.Truncate(ref.Offset) != nil {
		return nil, next, ErrStorage
	}
	if !chunk.Commit {
		if _, err = f.Seek(ref.Offset, io.SeekStart); err != nil {
			return nil, next, ErrStorage
		}
		n, err := io.CopyN(f, chunk.Body, chunk.Length)
		if err != nil || n != chunk.Length {
			_ = f.Truncate(ref.Offset)
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, next, core.ErrInvalid
			}
			return nil, next, ErrStorage
		}
		if f.Sync() != nil {
			return nil, next, ErrStorage
		}
		ref.Offset += n
	}
	now := time.Now()
	expires := now.Add(s.stores.ResumeTTL)
	if ref.Offset == size && expires.Before(now.Add(s.stores.Timeout+time.Minute)) {
		expires = now.Add(s.stores.Timeout + time.Minute)
	}
	if err = save(*ref, expires); err != nil {
		return nil, next, err
	}
	next = Destination{Ticket: ref.ProxyID, Offset: ref.Offset, ExpiresAt: expires.UTC()}
	if ref.Offset < size {
		return nil, next, nil
	}
	keep = true
	return f, next, nil
}
