package media

import (
	"context"
	"log/slog"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

// RunRetention schedules one pass at a time in the configured storage time zone.
// A restart does not trigger an extra pass.
func (s *Service) RunRetention(ctx context.Context) {
	cfg := s.stores.Retention
	if !cfg.CheckMissing && cfg.KeepDays == 0 {
		return
	}
	for ctx.Err() == nil {
		next := s.stores.NextRetention(time.Now())
		slog.Info("附件维护计划", "next", next, "checkMissing", cfg.CheckMissing, "keepDays", cfg.KeepDays, "batchSize", cfg.BatchSize)
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		stats, err := s.runRetention(ctx, time.Now())
		if ctx.Err() != nil {
			return
		}
		log := slog.With("objects", stats.objects, "missing", stats.missing, "expired", stats.expired, "failed", stats.failed)
		if err != nil {
			log.Warn("附件维护中断", "error", err)
		} else if stats.failed > 0 {
			log.Warn("附件维护完成，部分原件未能处理，保留至下次核查")
		} else {
			log.Info("附件维护完成")
		}
	}
}

type retentionStats struct {
	objects, missing, expired, failed int
}

func (s *Service) runRetention(ctx context.Context, now time.Time) (retentionStats, error) {
	var stats retentionStats
	cfg := s.stores.Retention
	if !cfg.CheckMissing && cfg.KeepDays == 0 {
		return stats, nil
	}
	cutoff := now.Add(-time.Duration(cfg.KeepDays) * 24 * time.Hour).UnixMilli()
	p := query.AttachmentObjectsParams{BatchSize: int64(cfg.BatchSize), Cutoff: cutoff}
	if cfg.CheckMissing {
		p.Cutoff = now.UnixMilli()
	}
	for {
		rows, err := s.db.Read.AttachmentObjects(ctx, p)
		if err != nil {
			return stats, err
		}
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return stats, err
			}
			p.AfterID = row.ObjectID
			stats.objects++
			expired := cfg.KeepDays > 0 && row.CreatedAt <= cutoff
			if !expired {
				exists, err := s.objectExists(ctx, row.StorageConfigID, row.Provider, row.ObjectRef)
				if err != nil {
					stats.failed++
					continue
				}
				if exists {
					continue
				}
			}
			changed, err := s.invalidateObject(ctx, row.ObjectID, expired)
			switch {
			case err != nil:
				stats.failed++
			case !changed: // Recalled or retired while checking the provider.
			case expired:
				stats.expired++
			default:
				stats.missing++
			}
		}
		if len(rows) < cfg.BatchSize {
			return stats, ctx.Err()
		}
	}
}

func (s *Service) objectExists(ctx context.Context, config, provider, raw string) (bool, error) {
	d, ref, err := locateObject(s.stores, config, provider, raw)
	if err != nil {
		return false, err
	}
	driver, ok := d.(storage.ExistenceDriver)
	if !ok {
		return false, ErrStorage
	}
	probe, cancel := context.WithTimeout(ctx, min(s.stores.Timeout, 10*time.Second))
	defer cancel()
	return driver.Exists(probe, ref)
}

// Re-read references under the write lock so a concurrent forward is included.
// Only expiry queues a physical delete. A confirmed missing object has nothing
// left to delete and releases quota immediately.
func (s *Service) invalidateObject(ctx context.Context, objectID int64, expired bool) (bool, error) {
	var changed bool
	err := s.db.WriteEvent(ctx, func(q *query.Queries) error {
		rows, err := q.AttachmentMessages(ctx, objectID)
		if err != nil || len(rows) == 0 {
			return err
		}
		if expired {
			err = q.ExpireObject(ctx, objectID)
		} else {
			err = q.MarkObjectMissing(ctx, objectID)
		}
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		for _, row := range rows {
			if err := notifyFileInvalid(ctx, q, row.ConversationID, row.ID, now); err != nil {
				return err
			}
		}
		changed = true
		return nil
	})
	return changed && err == nil, err
}

func notifyFileInvalid(ctx context.Context, q *query.Queries, cid, id, now int64) error {
	seq, err := q.AdvanceChange(ctx, cid)
	if err != nil {
		return err
	}
	if err := q.ChangeFileMessage(ctx, query.ChangeFileMessageParams{ID: id, ChangeSeq: seq}); err != nil {
		return err
	}
	return q.EnqueueMessage(ctx, query.EnqueueMessageParams{
		EventType: "message.file_invalidated", ResourceID: id, AvailableAt: now, CreatedAt: now,
	})
}
