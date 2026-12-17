package media

import (
	"context"

	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

// ForwardAttachment publishes a separate file ID without opening or copying the object.
// The caller has already checked the target membership and message idempotency.
func (s *Service) ForwardAttachment(ctx context.Context, q *query.Queries, p query.ForwardAttachmentParams) (int64, error) {
	source, err := visibleFile(ctx, q, p.SenderID, p.SourceID)
	if err != nil {
		return 0, err
	}
	if !source.StickerFileID.Valid && source.ByteSize.Int64 > s.stores.MaxBytes {
		return 0, ErrTooLarge
	}
	if _, _, err := locateObject(s.stores, source.StorageConfigID, source.Provider, source.ObjectRef); err != nil {
		return 0, err
	}
	id, err := q.ForwardAttachment(ctx, p)
	if err != nil {
		return 0, err
	}
	// Count the new row together with prior references to the same object.
	// A quota failure rolls back both the reference and the send.
	if !source.StickerFileID.Valid {
		if err := s.checkQuota(ctx, q, p.SenderID, 0); err != nil {
			return 0, err
		}
	}
	return id, nil
}
