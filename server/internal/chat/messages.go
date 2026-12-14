package chat

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/google/uuid"
)

type Message struct {
	ID             int64     `json:"messageId,string"`
	ConversationID int64     `json:"conversationId,string"`
	Seq            int64     `json:"seq,string"`
	SenderID       int64     `json:"senderId,string"`
	ClientID       string    `json:"clientMessageId"`
	Type           string    `json:"type"`
	Text           string    `json:"text"`
	File           any       `json:"file"`
	CreatedAt      time.Time `json:"createdAt"`
}

func messageFrom(m query.Message) Message {
	return Message{ID: m.ID, ConversationID: m.ConversationID, Seq: m.Seq, SenderID: m.SenderID, ClientID: m.ClientMessageID, Type: m.Kind, Text: m.Body.String, CreatedAt: time.UnixMilli(m.CreatedAt).UTC()}
}

type TextRequest struct {
	Membership string `json:"membershipId"`
	ClientID   string `json:"clientMessageId"`
	Type       string `json:"type"`
	Text       string `json:"text"`
}

func validUUID(v string) bool {
	id, err := uuid.Parse(v)
	return err == nil && id != uuid.Nil && id.String() == v
}

// Use the same length-prefixed digest across database engines. The final
// marker is the missing file ID of a text message.
func (r TextRequest) digest(cid int64) string {
	h := sha256.New()
	for _, v := range []string{strconv.FormatInt(cid, 10), r.Membership, r.Type, r.Text} {
		h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(v))))
		h.Write([]byte(v))
	}
	h.Write([]byte{255, 255, 255, 255})
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Service) Send(ctx context.Context, uid, cid int64, r TextRequest) (Message, error) {
	if !validUUID(r.ClientID) || !validUUID(r.Membership) || r.Type != "text" || strings.TrimSpace(r.Text) == "" || !utf8.ValidString(r.Text) || len(r.Text) > 16384 {
		return Message{}, ErrInvalid
	}
	hash := r.digest(cid)
	var m query.Message
	err := s.db.Write(ctx, func(q *query.Queries) error {
		member, err := q.Member(ctx, query.MemberParams{ConversationID: cid, UserID: uid})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMember
		}
		if err != nil {
			return err
		}
		if member.MembershipID != r.Membership {
			return ErrMember
		}
		m, err = q.PriorMessage(ctx, query.PriorMessageParams{SenderID: uid, ClientMessageID: r.ClientID})
		if err == nil {
			if m.RequestDigest != hash || m.Seq < member.VisibleFromSeq {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := time.Now().UnixMilli()
		seq, err := q.AdvanceConversation(ctx, query.AdvanceConversationParams{ID: cid, LastActivityAt: now})
		if err != nil {
			return err
		}
		ordinal, err := q.AdvanceSender(ctx, query.AdvanceSenderParams{ConversationID: cid, UserID: uid})
		if err != nil {
			return err
		}
		m, err = q.InsertText(ctx, query.InsertTextParams{ConversationID: cid, Seq: seq, SenderID: uid, MembershipID: r.Membership,
			SenderOrdinal: ordinal, ClientMessageID: r.ClientID, RequestDigest: hash, Body: sql.NullString{String: r.Text, Valid: true}, CreatedAt: now})
		if err != nil {
			return err
		}
		return q.EnqueueMessage(ctx, query.EnqueueMessageParams{ResourceID: m.ID, AvailableAt: now, CreatedAt: now})
	})
	if err != nil {
		return Message{}, err
	}
	s.signal()
	return messageFrom(m), nil
}

type Page[T any] struct {
	Items []T     `json:"items"`
	Next  *string `json:"nextCursor"`
	More  bool    `json:"hasMore"`
}

func (s *Service) History(ctx context.Context, uid, cid, before, after, limit int64) (Page[Message], error) {
	var out Page[Message]
	if limit < 1 || limit > 100 || before < 0 || after < -1 || before > 0 && after >= 0 {
		return out, ErrInvalid
	}
	member, err := s.db.Read.Member(ctx, query.MemberParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	var rows []query.Message
	if after >= 0 {
		rows, err = s.db.Read.Newer(ctx, query.NewerParams{ConversationID: cid, StartSeq: member.VisibleFromSeq, AfterSeq: after, ViewerMembership: member.MembershipID, PageSize: limit + 1})
	} else {
		if before == 0 {
			before = math.MaxInt64
		}
		rows, err = s.db.Read.Older(ctx, query.OlderParams{ConversationID: cid, StartSeq: member.VisibleFromSeq, BeforeSeq: before, ViewerMembership: member.MembershipID, PageSize: limit + 1})
	}
	if err != nil {
		return out, err
	}
	if int64(len(rows)) > limit {
		rows = rows[:limit]
		cursor := strconv.FormatInt(rows[limit-1].Seq, 10)
		out.Next = &cursor
		out.More = true
	}
	if after < 0 {
		slices.Reverse(rows)
	}
	out.Items = make([]Message, len(rows))
	for i, m := range rows {
		out.Items[i] = messageFrom(m)
	}
	return out, nil
}

type Progress struct {
	ID         int64  `json:"conversationId,string"`
	Role       string `json:"role,omitempty"`
	Title      string `json:"title,omitempty"`
	Membership string `json:"membershipId"`
	Visible    int64  `json:"visibleFromSeq,string"`
	Latest     int64  `json:"latestSeq,string"`
	Read       int64  `json:"readSeq,string"`
	Unread     int64  `json:"unreadCount,string"`
}

type Summary struct {
	Progress
	Kind     string    `json:"kind"`
	Last     *Message  `json:"lastMessage"`
	ActiveAt time.Time `json:"lastActivityAt"`
}

func progress(id int64, membership string, visible, latest, read, sent, atRead int64) Progress {
	return Progress{ID: id, Membership: membership, Visible: visible, Latest: latest, Read: read, Unread: latest - read - (sent - atRead)}
}

func (s *Service) Sync(ctx context.Context, uid, cursor, limit int64) (Page[Progress], error) {
	out := Page[Progress]{Items: []Progress{}}
	rows, err := s.db.Read.Progress(ctx, query.ProgressParams{UserID: uid, ConversationID: cursor, Limit: limit + 1})
	if err != nil {
		return out, err
	}
	for i, r := range rows {
		if int64(i) == limit {
			v := strconv.FormatInt(rows[i-1].ID, 10)
			out.Next = &v
			out.More = true
			break
		}
		p := progress(r.ID, r.MembershipID, r.VisibleFromSeq, r.LatestSeq, r.ReadSeq, r.SentCount, r.SentAtRead)
		if r.Kind == "group" {
			p.Role = r.Role
			p.Title = r.Title.String
		}
		out.Items = append(out.Items, p)
	}
	return out, nil
}

func (s *Service) List(ctx context.Context, uid int64, targets []int64, stamp, cursor, limit int64) (Page[Summary], error) {
	out := Page[Summary]{Items: []Summary{}}
	if len(targets) == 0 {
		targets = []int64{}
	}
	filter, err := json.Marshal(targets)
	if err != nil {
		return out, err
	}
	rows, err := s.db.Read.ConversationRows(ctx, query.ConversationRowsParams{UserID: uid, Targets: string(filter), CursorTime: stamp, CursorID: cursor, PageSize: limit + 1})
	if err != nil {
		return out, err
	}
	for i, r := range rows {
		if int64(i) == limit {
			v := fmt.Sprintf("%d.%d", rows[i-1].LastActivityAt, rows[i-1].ID)
			out.Next = &v
			out.More = true
			break
		}
		item := Summary{Progress: progress(r.ID, r.MembershipID, r.VisibleFromSeq, r.LatestSeq, r.ReadSeq, r.SentCount, r.SentAtRead), Kind: r.Kind, ActiveAt: time.UnixMilli(r.LastActivityAt).UTC()}
		item.Title = r.DisplayName
		if r.Kind == "group" {
			item.Role = r.Role
		}
		if r.LastID.Valid {
			item.Last = &Message{ID: r.LastID.Int64, ConversationID: r.ID, Seq: r.LatestSeq, SenderID: r.SenderID.Int64, ClientID: r.ClientMessageID.String, Type: "text", Text: r.Body.String, CreatedAt: time.UnixMilli(r.CreatedAt.Int64).UTC()}
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

func (s *Service) Direct(ctx context.Context, uid, peer int64, requestID string) (Summary, error) {
	if uid == peer || peer < 1 || !validUUID(requestID) {
		return Summary{}, ErrInvalid
	}
	key := sql.NullString{String: fmt.Sprintf("%d/%d", min(uid, peer), max(uid, peer)), Valid: true}
	var cid int64
	err := s.db.Write(ctx, func(q *query.Queries) error {
		_, err := q.DisplayName(ctx, peer)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		prior, err := q.CreatedConversation(ctx, query.CreatedConversationParams{CreatorID: uid, ClientRequestID: requestID})
		if err == nil && prior.DirectKey != key {
			return ErrConflict
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		cid, err = q.DirectID(ctx, key)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := time.Now().UnixMilli()
		if err = q.CreateDirect(ctx, query.CreateDirectParams{CreatorID: uid, ClientRequestID: requestID, DirectKey: key, CreatedAt: now, LastActivityAt: now}); err != nil {
			return err
		}
		cid, err = q.DirectID(ctx, key)
		if err != nil {
			return err
		}
		for _, id := range []int64{uid, peer} {
			if err = q.AddMember(ctx, query.AddMemberParams{ConversationID: cid, UserID: id, MembershipID: uuid.NewString(), CreatedAt: now}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Summary{}, err
	}
	return s.summary(ctx, uid, cid)
}

func (s *Service) summary(ctx context.Context, uid, cid int64) (Summary, error) {
	result, err := s.List(ctx, uid, []int64{cid}, math.MaxInt64, math.MaxInt64, 1)
	if err != nil {
		return Summary{}, err
	}
	if len(result.Items) == 0 {
		return Summary{}, ErrNotFound
	}
	return result.Items[0], nil
}
