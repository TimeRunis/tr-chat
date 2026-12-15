package media

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/google/uuid"
)

func (s *Service) CleanFiles(ctx context.Context) {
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

func (s *Service) cleanOne(ctx context.Context) (bool, error) {
	lease := store.Present(uuid.NewString())
	var a query.Attachment
	err := s.db.Write(ctx, func(q *query.Queries) error {
		var err error
		now := time.Now()
		a, err = q.ClaimExpiredFile(ctx, query.ClaimExpiredFileParams{Until: store.Millis(now.Add(s.stores.Timeout + time.Minute)), Token: lease, NowMs: store.Millis(now)})
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := s.deleteObject(ctx, a.StorageConfigID, a.Provider, a.ObjectRef); err != nil {
		return true, err
	}
	return true, s.db.Write(ctx, func(q *query.Queries) error {
		return q.DeleteFileRecord(ctx, query.DeleteFileRecordParams{ID: a.ID, LeaseToken: lease})
	})
}

func (s *Service) cleanAvatar(ctx context.Context) (bool, error) {
	var a query.Avatar
	err := s.db.Write(ctx, func(q *query.Queries) error {
		var err error
		now := time.Now()
		a, err = q.ClaimExpiredAvatar(ctx, query.ClaimExpiredAvatarParams{NowMs: store.Millis(now), Until: store.Millis(now.Add(s.stores.Timeout + time.Minute))})
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := s.deleteObject(ctx, a.StorageConfigID, a.Provider, a.ObjectRef); err != nil {
		return true, err
	}
	return true, s.db.Write(ctx, func(q *query.Queries) error { return q.DeleteAvatarRecord(ctx, a.ID) })
}

func (s *Service) deleteObject(ctx context.Context, configID, provider, objectRef string) error {
	driver, ref, err := locateObject(s.stores, configID, provider, objectRef)
	if err != nil {
		return err
	}
	timeout, cancel := context.WithTimeout(ctx, s.stores.Timeout)
	defer cancel()
	return driver.Delete(timeout, ref)
}
