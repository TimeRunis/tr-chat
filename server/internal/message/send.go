package message

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TimeRunis/tr-chat/server/internal/conversation/access"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

type Service struct {
	db *store.DB
}

func New(db *store.DB) *Service {
	return &Service{db: db}
}

type Message struct {
	ID             int64      `json:"messageId,string"`
	ConversationID int64      `json:"conversationId,string"`
	Seq            int64      `json:"seq,string"`
	SenderID       int64      `json:"senderId,string"`
	ClientID       string     `json:"clientMessageId"`
	Type           string     `json:"type"`
	Text           string     `json:"text"`
	File           *File      `json:"file"`
	CreatedAt      time.Time  `json:"createdAt"`
	ChangeSeq      int64      `json:"changeSeq,string"`
	EditedAt       *time.Time `json:"editedAt,omitempty"`
	RecalledAt     *time.Time `json:"recalledAt,omitempty"`
	RecalledBy     int64      `json:"recalledBy,string,omitempty"`
}

func FromRow(m query.Message) Message {
	msg := Message{
		ID: m.ID, ConversationID: m.ConversationID, Seq: m.Seq, SenderID: m.SenderID,
		ClientID: m.ClientMessageID, Type: m.Kind, CreatedAt: time.UnixMilli(m.CreatedAt).UTC(), ChangeSeq: m.ChangeSeq,
	}
	if m.RecalledAt.Valid {
		at := time.UnixMilli(m.RecalledAt.Int64).UTC()
		msg.Type, msg.RecalledAt, msg.RecalledBy = "recalled", &at, m.RecalledBy.Int64
		return msg
	}
	if m.EditedAt.Valid {
		at := time.UnixMilli(m.EditedAt.Int64).UTC()
		msg.EditedAt = &at
	}
	msg.Text = m.Body.String
	if m.FileID.Valid {
		msg.File = &File{ID: m.FileID.Int64}
	}
	return msg
}

type MessageRequest struct {
	FileID     string `json:"fileId"`
	StickerID  string `json:"stickerId"`
	Membership string `json:"membershipId"`
	ClientID   string `json:"clientMessageId"`
	Type       string `json:"type"`
	Text       string `json:"text"`
}

// Encode a missing text or file field with an all-ones length marker.
func (r MessageRequest) digest(cid int64, forward bool) string {
	// Keep existing send digests stable and separate forwards from upload binds.
	if forward {
		r.Type = "forward"
	}
	h := sha256.New()
	for _, v := range []string{strconv.FormatInt(cid, 10), r.Membership, r.Type, r.Text, r.FileID} {
		if v == "" {
			h.Write([]byte{255, 255, 255, 255})
			continue
		}
		h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(v))))
		h.Write([]byte(v))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func validBody(text string) bool {
	return len(text) <= 16384 && strings.TrimSpace(text) != "" && utf8.ValidString(text)
}

func (s *Service) Send(ctx context.Context, uid, cid int64, r MessageRequest) (Message, error) {
	return s.send(ctx, uid, cid, r, nil)
}

func (s *Service) send(ctx context.Context, uid, cid int64, r MessageRequest, forwarder FileForwarder) (Message, error) {
	// Sticker IDs are private. Resolve them inside the send transaction and
	// only expose the resulting conversation-scoped file ID to recipients.
	kind := r.Type
	if r.Type == "sticker" {
		if r.FileID != "" {
			return Message{}, core.ErrInvalid
		}
		kind, r.FileID = "file", r.StickerID
	} else if r.StickerID != "" {
		return Message{}, core.ErrInvalid
	}
	fileID, _ := strconv.ParseInt(r.FileID, 10, 64)
	validFile := kind == "file" && r.Text == "" && fileID > 0 && strconv.FormatInt(fileID, 10) == r.FileID
	validText := r.Type == "text" && r.FileID == "" && validBody(r.Text)
	if cid < 1 || !core.ValidUUID(r.ClientID) || !core.ValidUUID(r.Membership) || !validFile && !validText {
		return Message{}, core.ErrInvalid
	}
	hash := r.digest(cid, forwarder != nil)
	var m query.Message
	err := s.db.WriteEvent(ctx, func(q *query.Queries) error {
		member, err := access.Writer(ctx, q, uid, cid, r.Membership)
		if err != nil {
			return err
		}
		m, err = q.PriorMessage(ctx, query.PriorMessageParams{SenderID: uid, ClientMessageID: r.ClientID})
		if err == nil {
			if m.RequestDigest != hash || m.Seq < member.VisibleFromSeq {
				return core.ErrConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := time.Now().UnixMilli()
		if validFile {
			fileID, err = r.bindFile(ctx, q, uid, cid, fileID, now, forwarder)
			if err != nil {
				return err
			}
		}
		seq, err := q.AdvanceConversation(ctx, query.AdvanceConversationParams{ID: cid, LastActivityAt: now})
		if err != nil {
			return err
		}
		ordinal, err := q.AdvanceSender(ctx, query.AdvanceSenderParams{ConversationID: cid, UserID: uid})
		if err != nil {
			return err
		}
		m, err = q.InsertMessage(ctx, query.InsertMessageParams{
			Kind: kind, ConversationID: cid, Seq: seq, SenderID: uid, MembershipID: r.Membership,
			SenderOrdinal: ordinal, ClientMessageID: r.ClientID, RequestDigest: hash, CreatedAt: now,
			Body: sql.NullString{String: r.Text, Valid: validText}, FileID: sql.NullInt64{Int64: fileID, Valid: validFile},
		})
		if err != nil {
			return err
		}
		return q.EnqueueMessage(ctx, query.EnqueueMessageParams{EventType: "message.created", ResourceID: m.ID, AvailableAt: now, CreatedAt: now})
	})
	if err != nil {
		return Message{}, err
	}
	msg := FromRow(m)
	err = s.PopulateFiles(ctx, []*Message{&msg})
	return msg, err
}
