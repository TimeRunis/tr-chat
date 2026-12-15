package media

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

func locate(stores *storage.Stores, a query.Attachment) (storage.Driver, storage.Ref, error) {
	return locateObject(stores, a.StorageConfigID, a.Provider, a.ObjectRef)
}

func locateObject(stores *storage.Stores, configID, provider, objectRef string) (storage.Driver, storage.Ref, error) {
	target, ok := stores.Targets[configID]
	var ref storage.Ref
	if !ok || target.Driver == nil || target.Kind != provider || json.Unmarshal([]byte(objectRef), &ref) != nil {
		return nil, ref, ErrStorage
	}
	return target.Driver, ref, nil
}

func (s *Service) visibleFile(ctx context.Context, uid, id int64) (query.Attachment, error) {
	a, err := s.db.Read.DownloadFile(ctx, query.DownloadFileParams{ID: id, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) {
		return a, core.ErrNotFound
	}
	return a, err
}

func (s *Service) Thumbnail(ctx context.Context, uid, id int64) ([]byte, error) {
	// Always check message visibility, including on a cache hit.
	a, err := s.visibleFile(ctx, uid, id)
	if err != nil {
		return nil, err
	}
	driver, ref, err := locate(s.stores, a)
	if err != nil {
		return nil, err
	}
	data, err := s.stores.Thumbnail(ctx, driver, ref, a.ByteSize.Int64, a.MediaType)
	if errors.Is(err, storage.ErrNoThumbnail) {
		return nil, core.ErrNotFound
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("缩略图获取失败", "fileId", id, "provider", a.Provider, "error", err)
		}
		return nil, ErrStorage
	}
	return data, nil
}

func (s *Service) Download(ctx context.Context, uid, id int64) (message.File, io.ReadCloser, error) {
	a, err := s.visibleFile(ctx, uid, id)
	if err != nil {
		return message.File{}, nil, err
	}
	driver, ref, err := locate(s.stores, a)
	if err != nil {
		return message.File{}, nil, err
	}
	stream, err := driver.Open(ctx, ref, a.ByteSize.Int64)
	if err != nil {
		slog.Warn("附件下载失败", "fileId", id, "provider", a.Provider, "error", err)
		return message.File{}, nil, ErrStorage
	}
	return uploadInfo(a).File, stream, nil
}
