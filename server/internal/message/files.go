package message

import (
	"context"
	"errors"
)

var ErrFile = errors.New("attachment not ready or already used")

type File struct {
	ID        int64  `json:"fileId,string"`
	Name      string `json:"name"`
	Size      int64  `json:"size,string"`
	MediaType string `json:"mediaType"`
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
		files[r.ID] = &File{r.ID, r.OriginalName, r.ByteSize.Int64, r.MediaType}
	}
	for _, m := range messages {
		if m.File == nil {
			continue
		}
		if file := files[m.File.ID]; file != nil {
			m.File = file
			continue
		}
		// A recall can commit between reading a page and loading its attachments.
		current, err := s.db.Read.ByID(ctx, m.ID)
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
