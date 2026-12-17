package media

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"io"
	"os"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	_ "golang.org/x/image/bmp"
)

// Read only a visible, size-bounded original. Keep the exact image bytes,
// including animation frames, even when the source normally uses a redirect.
func (s *Service) stickerImage(ctx context.Context, uid, source int64) (*bytes.Reader, query.ReserveStickerParams, error) {
	var img query.ReserveStickerParams
	a, err := visibleFile(ctx, s.db.Read, uid, source)
	if err != nil {
		return nil, img, err
	}
	if a.ByteSize.Int64 > int64(s.stores.Stickers.MaxBytes) {
		return nil, img, ErrStickerSize
	}
	if a.ByteSize.Int64 < 1 {
		return nil, img, ErrStickerFormat
	}
	// Sent stickers already reference a verified immutable copy.
	if a.StickerFileID.Valid {
		img.MediaType, img.ByteSize = a.MediaType, a.ByteSize.Int64
		img.Sha256, img.IsAnimated = a.Sha256.String, a.IsAnimated
		return nil, img, nil
	}
	d, ref, err := locateObject(s.stores, a.StorageConfigID, a.Provider, a.ObjectRef)
	if err != nil {
		return nil, img, err
	}
	body, err := d.Open(ctx, ref, a.ByteSize.Int64)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, img, s.originalError(ctx, a, fmt.Errorf("%w: %w", ErrStorage, os.ErrNotExist))
		}
		return nil, img, ErrStorage
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, a.ByteSize.Int64+1))
	if err != nil || int64(len(data)) != a.ByteSize.Int64 {
		return nil, img, ErrStorage
	}
	src := bytes.NewReader(data)
	img.ByteSize = int64(len(data))
	img.MediaType, img.Sha256, err = detect(src, img.ByteSize)
	if err != nil {
		return nil, img, err
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || "image/"+format != img.MediaType || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, img, ErrStickerFormat
	}
	img.IsAnimated = animated(src, img.ByteSize, img.MediaType)
	return src, img, nil
}

func (s *Service) SaveSticker(ctx context.Context, uid, source int64) (Sticker, error) {
	if source <= 0 {
		return Sticker{}, core.ErrInvalid
	}
	src, img, err := s.stickerImage(ctx, uid, source)
	if err != nil {
		return Sticker{}, err
	}
	target := s.stores.Default
	now := time.Now()
	key, err := s.stores.StickerKey(img.MediaType, uid, now)
	if err != nil {
		return Sticker{}, err
	}
	raw, _ := json.Marshal(storage.Ref{Key: key})
	img.ObjectRef = string(raw)
	img.LeaseUntil = store.Millis(now.Add(s.stores.Timeout + time.Minute))
	img.StorageConfigID, img.Provider = target.ID, target.Kind

	var pending int64
	var favorite query.StickerFavorite
	// Before the copy, reuse an existing object or reserve a private key.
	// After the copy, repeat permission, duplicate and quota checks under
	// the same write lock as publication. Neither transaction does I/O.
	save := func(q *query.Queries) error {
		a, err := visibleFile(ctx, q, uid, source)
		if err != nil {
			return err
		}
		// The original has already been read and hashed. Fill legacy direct
		// attachments and their forwards without an extra remote download.
		if !a.Sha256.Valid && src != nil {
			objectID := a.ID
			if a.SharedObjectID.Valid {
				objectID = a.SharedObjectID.Int64
			}
			if err := q.RecordOriginalDigest(ctx, query.RecordOriginalDigestParams{ObjectID: objectID, Digest: store.Present(img.Sha256)}); err != nil {
				return err
			}
		}
		id, err := q.PublishedSticker(ctx, img.Sha256)
		if err == nil {
			favorite, err = q.ExistingFavorite(ctx, query.ExistingFavoriteParams{UserID: uid, StickerFileID: id})
			if err == nil {
				return nil
			}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		count, err := q.StickerCount(ctx, uid)
		if err != nil {
			return err
		}
		if count >= s.stores.Stickers.MaxCount {
			return ErrStickerLimit
		}
		if id == 0 {
			if src == nil {
				return ErrFileInvalid
			}
			if pending == 0 {
				if target.Driver == nil {
					return ErrStorage
				}
				pending, err = q.ReserveSticker(ctx, img)
				return err
			}
			n, err := q.PublishSticker(ctx, query.PublishStickerParams{ID: pending, ObjectRef: img.ObjectRef, Reserved: img.LeaseUntil, NowMs: store.Millis(time.Now())})
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrStorage
			}
			id = pending
		}
		favorite, err = q.AddFavorite(ctx, query.AddFavoriteParams{UserID: uid, StickerFileID: id, CreatedAt: time.Now().UnixMilli()})
		return err
	}
	if err = s.db.Write(ctx, save); err != nil {
		return Sticker{}, err
	}
	if pending != 0 {
		// Abandoned keys are also recoverable after a process crash via lease expiry.
		defer func() {
			if err != nil || favorite.StickerFileID != pending {
				cleanup := context.WithoutCancel(ctx)
				_ = s.db.Write(cleanup, func(q *query.Queries) error {
					return q.AbandonSticker(cleanup, query.AbandonStickerParams{ID: pending, Reserved: img.LeaseUntil})
				})
			}
		}()
		var ref storage.Ref
		ref, err = target.Driver.Put(ctx, key, src, img.ByteSize)
		if err != nil {
			return Sticker{}, ErrStorage
		}
		raw, err = json.Marshal(ref)
		if err != nil {
			return Sticker{}, ErrStorage
		}
		img.ObjectRef = string(raw)
		if err = s.db.Write(ctx, save); err != nil {
			return Sticker{}, err
		}
	}
	return Sticker{ID: favorite.ID, CreatedAt: time.UnixMilli(favorite.CreatedAt).UTC(), Size: img.ByteSize, MediaType: img.MediaType, IsAnimated: img.IsAnimated, SHA256: img.Sha256}, nil
}
