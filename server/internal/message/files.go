package message

import (
	"context"
	"database/sql"
	"errors"

	"github.com/TimeRunis/tr-chat/server/internal/core"
)

var ErrFile = errors.New("attachment not ready or already used")

type File struct {
	ID         int64  `json:"fileId,string"`
	Name       string `json:"name"`
	Size       int64  `json:"size,string"`
	MediaType  string `json:"mediaType"`
	IsAnimated bool   `json:"isAnimated"`
}

// Load all attachment metadata for a history or conversation page together.
func (s *Service) PopulateFiles(ctx context.Context, messages []*Message) error {
	ids := make([]int64, 0, len(messages))
	for _, m := range messages {
		if m.File != nil {
			ids = append(ids, m.File.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.db.Read.FileDetails(ctx, ids)
	if err != nil {
		return err
	}
	files := map[int64]*File{}
	for _, r := range rows {
		files[r.ID] = &File{ID: r.ID, Name: r.OriginalName, Size: r.ByteSize.Int64, MediaType: r.MediaType, IsAnimated: r.IsAnimated}
	}
	for _, m := range messages {
		if m.File == nil {
			continue
		}
		if file := files[m.File.ID]; file != nil {
			m.File = file
			continue
		}
		// A recall or direct deletion may commit while loading a page.
		current, err := s.db.Read.ByID(ctx, m.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return core.ErrNotFound
		}
		if err != nil {
			return err
		}
		if !current.RecalledAt.Valid {
			return ErrFile
		}
		*m = FromRow(current)
	}
	return nil
}
