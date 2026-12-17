package media

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

var (
	ErrStickerLimit  = errors.New("sticker collection is full")
	ErrStickerSize   = errors.New("sticker too large")
	ErrStickerFormat = errors.New("invalid sticker image")
)

// Sticker IDs identify private favorites, never the shared storage object.
type Sticker struct {
	ID         int64     `json:"stickerId,string"`
	CreatedAt  time.Time `json:"createdAt"`
	Size       int64     `json:"size,string"`
	MediaType  string    `json:"mediaType"`
	IsAnimated bool      `json:"isAnimated"`
	SHA256     string    `json:"sha256"`
}

type StickerPage struct {
	core.Page[Sticker]
	Count    int64 `json:"count"`
	MaxCount int64 `json:"maxCount"`
	MaxBytes int64 `json:"maxBytes,string"`
}

func (s *Service) Stickers(ctx context.Context, uid, cursor, limit int64) (StickerPage, error) {
	var out StickerPage
	if cursor < 0 || !core.ValidLimit(limit) {
		return out, core.ErrInvalid
	}
	if cursor == 0 {
		cursor = math.MaxInt64
	}
	rows, err := s.db.Read.ListStickers(ctx, query.ListStickersParams{UserID: uid, BeforeID: cursor, PageSize: limit + 1})
	if err != nil {
		return out, err
	}
	items := make([]Sticker, len(rows))
	for i, r := range rows {
		items[i] = Sticker{ID: r.ID, CreatedAt: time.UnixMilli(r.CreatedAt).UTC(), Size: r.ByteSize, MediaType: r.MediaType, IsAnimated: r.IsAnimated, SHA256: r.Sha256}
	}
	out.Page = core.TrimPage(items, limit, func(item Sticker) string { return strconv.FormatInt(item.ID, 10) })
	out.MaxCount = s.stores.Stickers.MaxCount
	out.MaxBytes = int64(s.stores.Stickers.MaxBytes)
	out.Count, err = s.db.Read.StickerCount(ctx, uid)
	return out, err
}

func (s *Service) DownloadSticker(ctx context.Context, uid, id int64) (Content, error) {
	if id <= 0 {
		return Content{}, core.ErrInvalid
	}
	file, err := s.db.Read.DownloadSticker(ctx, query.DownloadStickerParams{UserID: uid, ID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return Content{}, core.ErrNotFound
	}
	if err != nil {
		return Content{}, err
	}
	return s.openContent(ctx, file.StorageConfigID, file.Provider, file.ObjectRef, file.ByteSize, file.MediaType, "", false, nil)
}

func (s *Service) RemoveStickers(ctx context.Context, uid int64, ids []int64) (int64, error) {
	if len(ids) == 0 || slices.ContainsFunc(ids, func(id int64) bool { return id <= 0 }) {
		return 0, core.ErrInvalid
	}
	var removed int64
	err := s.db.Write(ctx, func(q *query.Queries) error {
		// Bound SQL parameters independently of the configured collection size.
		for batch := range slices.Chunk(ids, core.MaxPageSize) {
			n, err := q.RemoveFavorites(ctx, query.RemoveFavoritesParams{UserID: uid, Ids: batch})
			if err != nil {
				return err
			}
			removed += n
		}
		return nil
	})
	return removed, err
}

// The sticker clock runs independently from attachment retention.
func (s *Service) CleanStickers(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		for range 32 {
			if ctx.Err() != nil || !s.stores.Acquire() {
				break
			}
			more, err := s.cleanSticker(ctx, time.Now())
			s.stores.Release()
			if err != nil && ctx.Err() == nil {
				slog.Warn("清理收藏表情失败", "error", err)
			}
			if !more {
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

func (s *Service) cleanSticker(ctx context.Context, now time.Time) (bool, error) {
	cutoff := now.Add(-time.Duration(s.stores.Stickers.KeepDays) * 24 * time.Hour)
	p := query.ExpiredStickerParams{NowMs: store.Millis(now), Cutoff: store.Millis(cutoff)}
	row, err := s.db.Read.ExpiredSticker(ctx, p)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	lease := store.Millis(now.Add(s.stores.Timeout + time.Minute))
	var claimed int64
	err = s.db.WriteEvent(ctx, func(q *query.Queries) error {
		var err error
		claimed, err = q.ClaimSticker(ctx, query.ClaimStickerParams{ID: row.ID, Until: lease, NowMs: p.NowMs, Cutoff: p.Cutoff})
		if err != nil || claimed != 1 {
			return err
		}
		return invalidateSticker(ctx, q, row.ID, now.UnixMilli())
	})
	if err != nil || claimed != 1 {
		return false, err
	}
	if err := s.deleteObject(ctx, row.StorageConfigID, row.Provider, row.ObjectRef, row.ByteSize); err != nil {
		return true, err
	}
	return true, s.db.Write(ctx, func(q *query.Queries) error {
		return q.ForgetSticker(ctx, query.ForgetStickerParams{ID: row.ID, LeaseUntil: lease})
	})
}

func invalidateSticker(ctx context.Context, q *query.Queries, id, now int64) error {
	key := sql.NullInt64{Int64: id, Valid: true}
	rows, err := q.StickerMessages(ctx, key)
	if err != nil || len(rows) == 0 {
		return err
	}
	if err := q.InvalidateSticker(ctx, key); err != nil {
		return err
	}
	for _, row := range rows {
		if err := notifyFileInvalid(ctx, q, row.ConversationID, row.ID, now); err != nil {
			return err
		}
	}
	return nil
}
