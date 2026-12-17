package media

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

type GroupFile struct {
	ConversationID int64        `json:"conversationId,string"`
	MessageID      int64        `json:"messageId,string"`
	Seq            int64        `json:"seq,string"`
	SenderID       int64        `json:"senderId,string"`
	SenderName     string       `json:"senderName"`
	CreatedAt      time.Time    `json:"createdAt"`
	Category       string       `json:"category"`
	File           message.File `json:"file"`
}

func (s *Service) GroupFiles(ctx context.Context, uid, cid int64, category string, cursor, limit int64) (core.Page[GroupFile], error) {
	var page core.Page[GroupFile]
	if cid < 1 || cursor < 0 || !core.ValidLimit(limit) {
		return page, core.ErrInvalid
	}
	switch category {
	case "":
		category = "all"
	case "all", "image", "video", "file":
	default:
		return page, core.ErrInvalid
	}
	if cursor == 0 {
		cursor = math.MaxInt64
	}
	member, err := s.db.Read.GroupActor(ctx, query.GroupActorParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) {
		return page, core.ErrNotFound
	}
	if err != nil {
		return page, err
	}
	rows, err := s.db.Read.GroupFiles(ctx, query.GroupFilesParams{
		Cid: cid, ViewerMembership: member.MembershipID, StartSeq: member.VisibleFromSeq,
		BeforeSeq: cursor, Filter: category, PageSize: limit + 1,
	})
	if err != nil {
		return page, err
	}
	items := make([]GroupFile, len(rows))
	for i, r := range rows {
		items[i] = GroupFile{
			ConversationID: cid, MessageID: r.MessageID, Seq: r.Seq, SenderID: r.SenderID,
			SenderName: r.DisplayName, CreatedAt: time.UnixMilli(r.CreatedAt).UTC(), Category: r.Category,
			File: message.File{ID: r.FileID, Name: r.OriginalName, Size: r.ByteSize.Int64, MediaType: r.MediaType,
				IsAnimated: r.IsAnimated, IsSticker: r.StickerFileID.Valid, IsInvalid: r.State != "bound"},
		}
		items[i].File.SetDigest(r.Sha256, r.ClientSha256)
	}
	return core.TrimPage(items, limit, func(f GroupFile) string { return strconv.FormatInt(f.Seq, 10) }), nil
}
