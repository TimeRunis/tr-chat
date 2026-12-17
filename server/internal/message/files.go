package message

import (
	"context"
	"database/sql"
	"errors"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

var ErrFile = errors.New("attachment not ready or already used")

type File struct {
	ID           int64  `json:"fileId,string"`
	Name         string `json:"name"`
	Size         int64  `json:"size,string"`
	MediaType    string `json:"mediaType"`
	IsAnimated   bool   `json:"isAnimated"`
	IsSticker    bool   `json:"isSticker"`
	SHA256       string `json:"sha256,omitempty"`
	SHA256Source string `json:"sha256Source,omitempty"`
	IsInvalid    bool   `json:"isInvalid,omitempty"`
}

// A direct uploader's claim must never replace a server-computed digest.
func (f *File) SetDigest(verified, claimed sql.NullString) {
	if verified.Valid {
		f.SHA256, f.SHA256Source = verified.String, "server"
	} else if claimed.Valid {
		f.SHA256, f.SHA256Source = claimed.String, "client"
	}
}

type ForwardRequest struct {
	SourceFileID string `json:"sourceFileId"`
	Membership   string `json:"membershipId"`
	ClientID     string `json:"clientMessageId"`
}

// The media service checks source visibility and quota in the send transaction.
type FileForwarder interface {
	ForwardAttachment(context.Context, *query.Queries, query.ForwardAttachmentParams) (int64, error)
}

func (s *Service) ForwardFile(ctx context.Context, uid, cid int64, r ForwardRequest, files FileForwarder) (Message, error) {
	if files == nil {
		return Message{}, core.ErrInvalid
	}
	return s.send(ctx, uid, cid, MessageRequest{
		Membership: r.Membership, ClientID: r.ClientID, Type: "file", FileID: r.SourceFileID,
	}, files)
}

func (r MessageRequest) bindFile(ctx context.Context, q *query.Queries, uid, cid, id, now int64, forwarder FileForwarder) (int64, error) {
	if r.Type == "sticker" {
		fileID, err := q.SendSticker(ctx, query.SendStickerParams{
			SenderID: uid, TargetID: cid, MembershipID: r.Membership, FavoriteID: id,
			InternalID: "sticker:" + r.Membership + ":" + r.ClientID, CreatedAt: now,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return 0, core.ErrNotFound
		}
		return fileID, err
	}
	if forwarder != nil {
		return forwarder.ForwardAttachment(ctx, q, query.ForwardAttachmentParams{
			SenderID: uid, TargetID: cid, MembershipID: r.Membership, SourceID: id,
			InternalID: "forward:" + r.Membership + ":" + r.ClientID,
		})
	}
	n, err := q.BindAttachment(ctx, query.BindAttachmentParams{
		ID: id, UploaderID: uid, ConversationID: cid, MembershipID: r.Membership,
		ExpiresAt: sql.NullInt64{Int64: now, Valid: true},
	})
	if err == nil && n != 1 {
		return 0, ErrFile
	}
	return id, err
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
		files[r.ID] = &File{ID: r.ID, Name: r.OriginalName, Size: r.ByteSize.Int64, MediaType: r.MediaType,
			IsAnimated: r.IsAnimated, IsSticker: r.StickerFileID.Valid, IsInvalid: r.State != "bound"}
		files[r.ID].SetDigest(r.Sha256, r.ClientSha256)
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
