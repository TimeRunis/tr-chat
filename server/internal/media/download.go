package media

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

func locateObject(stores *storage.Stores, configID, provider, objectRef string) (storage.Driver, storage.Ref, error) {
	target, ok := stores.Targets[configID]
	var ref storage.Ref
	if !ok || target.Driver == nil || target.Kind != provider || json.Unmarshal([]byte(objectRef), &ref) != nil {
		return nil, ref, ErrStorage
	}
	return target.Driver, ref, nil
}

func visibleFile(ctx context.Context, q *query.Queries, uid, id int64) (query.Attachment, error) {
	a, err := q.DownloadFile(ctx, query.DownloadFileParams{ID: id, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) {
		return a, core.ErrNotFound
	}
	if err == nil && a.State != "bound" {
		return a, ErrFileInvalid
	}
	return a, err
}

// SelectRange is evaluated only for an authorized, proxied original.
type SelectRange func(size int64) (start, length int64, ok bool)

var ErrRange = errors.New("range not satisfiable")
var ErrFileInvalid = errors.New("attachment is no longer available")

// Content holds either a stream or a short-lived, already authorized URL.
type Content struct {
	Body                 io.ReadCloser
	URL, MediaType, Name string
	Size                 int64
	Range                string
}

func (s *Service) Download(ctx context.Context, uid, id int64, thumbnail bool, selectRange SelectRange) (Content, error) {
	a, err := visibleFile(ctx, s.db.Read, uid, id)
	if err != nil {
		return Content{}, err
	}
	content, err := s.openContent(ctx, a.StorageConfigID, a.Provider, a.ObjectRef, a.ByteSize.Int64, a.MediaType, a.OriginalName, thumbnail, selectRange)
	if err == nil || thumbnail {
		return content, err
	}
	return content, s.originalError(ctx, a, err)
}

func (s *Service) originalError(ctx context.Context, a query.Attachment, err error) error {
	// A missing rendition or an expired temporary link is not proof that
	// the original has disappeared. Recheck the stored object itself.
	link, _ := errors.AsType[*storage.LinkError](err)
	if errors.Is(err, os.ErrNotExist) || link != nil && link.Status == http.StatusNotFound {
		exists, probeErr := s.objectExists(ctx, a.StorageConfigID, a.Provider, a.ObjectRef)
		if probeErr == nil && !exists {
			id := a.ID
			if a.SharedObjectID.Valid {
				id = a.SharedObjectID.Int64
			}
			if _, writeErr := s.invalidateObject(ctx, id, false); writeErr != nil {
				return writeErr
			}
			return ErrFileInvalid
		}
	}
	return err
}

func (s *Service) openContent(ctx context.Context, configID, provider, raw string, size int64, mediaType, name string, thumbnail bool, selectRange SelectRange) (Content, error) {
	driver, ref, err := locateObject(s.stores, configID, provider, raw)
	if err != nil {
		return Content{}, err
	}
	// The origin size is stable and known before fetching a rendition.
	target := s.stores.Targets[configID]
	result := Content{MediaType: mediaType, Size: size, Name: name}
	if target.Download.UsesDirect(size) {
		direct, ok := driver.(storage.DirectDriver)
		if !ok {
			return Content{}, ErrStorage
		}
		if thumbnail {
			result.URL, err = s.stores.DirectThumbnail(ctx, direct, ref, mediaType)
		} else {
			result.URL, err = direct.Link(ctx, ref, size)
			if detail, ok := errors.AsType[*storage.LinkError](err); ok {
				return Content{}, fmt.Errorf("%w: %w", ErrStorage, detail)
			}
		}
		if err == nil && result.URL == "" {
			return Content{}, ErrStorage
		}
	} else if thumbnail {
		var data []byte
		data, err = s.stores.Thumbnail(ctx, driver, ref, size, mediaType)
		if err == nil {
			result = Content{Body: io.NopCloser(bytes.NewReader(data)), MediaType: http.DetectContentType(data), Size: int64(len(data))}
		}
	} else if selectRange != nil {
		start, length, ok := selectRange(size)
		if !ok {
			return result, ErrRange
		}
		ranged, ok := driver.(storage.RangeDriver)
		if !ok {
			return Content{}, ErrStorage
		}
		result.Body, err = ranged.OpenRange(ctx, ref, size, start, length)
		result.Range = fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, size)
		result.Size = length
	} else {
		result.Body, err = driver.Open(ctx, ref, size)
	}
	if errors.Is(err, storage.ErrNoThumbnail) {
		return Content{}, core.ErrNotFound
	}
	if errors.Is(err, os.ErrNotExist) {
		return Content{}, fmt.Errorf("%w: %w", ErrStorage, os.ErrNotExist)
	}
	if err != nil {
		return Content{}, ErrStorage
	}
	return result, nil
}
