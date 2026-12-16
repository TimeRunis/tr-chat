package media

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/google/uuid"
)

func (s *Service) CleanFiles(ctx context.Context) {
	if err := s.cleanOrphanParts(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("检查上传暂存文件失败", "error", err)
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for ctx.Err() == nil {
		for range 32 {
			if !s.stores.Acquire() {
				break
			}
			more, err := s.cleanOne(ctx)
			avatars, avatarErr := s.cleanAvatar(ctx)
			s.stores.Release()
			if avatarErr != nil && ctx.Err() == nil {
				slog.Warn("清理头像失败", "error", avatarErr)
			}
			if err != nil && ctx.Err() == nil {
				slog.Warn("清理附件失败", "error", err)
			}
			if (!more && !avatars) || ctx.Err() != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// A crash after publication can leave an unreferenced spool. List the
// directory before reading pending rows so a new reservation cannot be lost.
func (s *Service) cleanOrphanParts(ctx context.Context) error {
	entries, err := os.ReadDir(filepath.Join(s.db.DataDir(), "uploads"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || len(entries) == 0 {
		return err
	}
	refs, err := s.db.Read.PendingUploadRefs(ctx)
	if err != nil {
		return err
	}
	live := make(map[string]bool, len(refs))
	for _, raw := range refs {
		var ref storage.Ref
		if err := json.Unmarshal([]byte(raw), &ref); err != nil {
			return err
		}
		live[ref.ProxyID] = true
	}
	for _, entry := range entries {
		ticket, part := strings.CutSuffix(entry.Name(), ".part")
		if !part || !entry.Type().IsRegular() || live[ticket] || s.lockUpload(ticket) != nil {
			continue
		}
		err = s.removePart(ticket)
		s.uploads.Delete(ticket)
		if err != nil {
			return err
		}
	}
	return nil
}

// Check for provider-side extensions before claiming an expired direct upload.
// No network calls occur inside a SQLite transaction. If the provider cannot
// confirm expiry, postpone the check instead of deleting an active upload.
func (s *Service) renewDirect(ctx context.Context, state, config, provider, raw string, size int64) (string, sql.NullInt64) {
	if state != "uploading" {
		return raw, sql.NullInt64{}
	}
	d, ref, err := locateObject(s.stores, config, provider, raw)
	driver, ok := d.(storage.DirectDriver)
	if err != nil || !ok || ref.ProxyID != "" || ref.Session == nil {
		return raw, sql.NullInt64{}
	}
	probe, cancel := context.WithTimeout(ctx, min(s.stores.Timeout, 10*time.Second))
	defer cancel()
	_, expiry, err := driver.Progress(probe, *ref.Session, size)
	if errors.Is(err, storage.ErrSessionGone) {
		return raw, sql.NullInt64{}
	}
	if err != nil {
		return raw, store.Millis(time.Now().Add(time.Minute))
	}
	ref.Session.ExpiresAt = expiry
	data, _ := json.Marshal(ref)
	return string(data), store.Millis(s.directLease(expiry))
}

func (s *Service) cleanOne(ctx context.Context) (bool, error) {
	return s.cleanOneAt(ctx, time.Now())
}

func (s *Service) cleanOneAt(ctx context.Context, at time.Time) (bool, error) {
	now := store.Millis(at)
	a, err := s.db.Read.ExpiredFile(ctx, now)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	progress, extended := s.renewDirect(ctx, a.State, a.StorageConfigID, a.Provider, a.ObjectRef, a.ByteSize.Int64)
	lease := store.Present(uuid.NewString())
	finish := func(q *query.Queries) error {
		if err := q.DeleteFileRecord(ctx, query.DeleteFileRecordParams{ID: a.ID, LeaseToken: lease}); err != nil {
			return err
		}
		return q.ForgetPurgedDirectFile(ctx, a.ID)
	}
	var deleteObject bool
	err = s.db.Write(ctx, func(q *query.Queries) error {
		if extended.Valid {
			return q.ExtendFileLease(ctx, query.ExtendFileLeaseParams{ID: a.ID, Original: a.ObjectRef, NowMs: now, Progress: progress, Until: extended})
		}
		claimed, err := q.ClaimExpiredFile(ctx, query.ClaimExpiredFileParams{ID: a.ID, Original: a.ObjectRef, Until: store.Millis(time.Now().Add(s.stores.Timeout + time.Minute)), Token: lease, NowMs: now})
		if err != nil || claimed != 1 {
			return err
		}
		// Drop a shared reference atomically. Count other pending deletions
		// too, so exactly one last row remains responsible for provider I/O.
		shared, err := q.HasOtherFileReference(ctx, a.ID)
		if err != nil {
			return err
		}
		if shared {
			return finish(q)
		}
		deleteObject = true
		return nil
	})
	if err != nil || !deleteObject {
		return err == nil, err
	}
	if err := s.deleteObject(ctx, a.StorageConfigID, a.Provider, a.ObjectRef, a.ByteSize.Int64); err != nil {
		return true, err
	}
	return true, s.db.Write(ctx, finish)
}

func (s *Service) cleanAvatar(ctx context.Context) (bool, error) {
	now := store.Millis(time.Now())
	a, err := s.db.Read.ExpiredAvatar(ctx, now)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	progress, extended := s.renewDirect(ctx, a.State, a.StorageConfigID, a.Provider, a.ObjectRef, a.ByteSize)
	var claimed int64
	err = s.db.Write(ctx, func(q *query.Queries) error {
		if extended.Valid {
			return q.ExtendAvatarLease(ctx, query.ExtendAvatarLeaseParams{ID: a.ID, Original: a.ObjectRef, NowMs: now, Progress: progress, Until: extended})
		}
		var err error
		claimed, err = q.ClaimExpiredAvatar(ctx, query.ClaimExpiredAvatarParams{ID: a.ID, Original: a.ObjectRef, Until: store.Millis(time.Now().Add(s.stores.Timeout + time.Minute)), NowMs: now})
		return err
	})
	if err != nil || claimed != 1 {
		return err == nil, err
	}
	if err := s.deleteObject(ctx, a.StorageConfigID, a.Provider, a.ObjectRef, a.ByteSize); err != nil {
		return true, err
	}
	return true, s.db.Write(ctx, func(q *query.Queries) error { return q.DeleteAvatarRecord(ctx, a.ID) })
}

func (s *Service) deleteObject(ctx context.Context, configID, provider, objectRef string, size int64) error {
	driver, ref, err := locateObject(s.stores, configID, provider, objectRef)
	if err != nil {
		return err
	}
	if ref.ProxyID != "" {
		if err := s.lockUpload(ref.ProxyID); err != nil {
			return err
		}
		defer s.uploads.Delete(ref.ProxyID)
		if err := s.removePart(ref.ProxyID); err != nil {
			return err
		}
		if ref.Offset < size {
			return nil
		}
	}
	timeout, cancel := context.WithTimeout(ctx, s.stores.Timeout)
	defer cancel()
	return driver.Delete(timeout, ref)
}
