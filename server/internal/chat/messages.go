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
	File           *File     `json:"file"`
	CreatedAt      time.Time `json:"createdAt"`
}

func messageFrom(m query.Message) Message {
	var file *File
	if m.FileID.Valid {
		file = &File{ID: m.FileID.Int64}
	}
	return Message{File: file, ID: m.ID, ConversationID: m.ConversationID, Seq: m.Seq, SenderID: m.SenderID, ClientID: m.ClientMessageID, Type: m.Kind, Text: m.Body.String, CreatedAt: time.UnixMilli(m.CreatedAt).UTC()}
}

type MessageRequest struct {
	FileID     string `json:"fileId"`
	Membership string `json:"membershipId"`
	ClientID   string `json:"clientMessageId"`
	Type       string `json:"type"`
	Text       string `json:"text"`
}

func validUUID(v string) bool {
	id, err := uuid.Parse(v)
	return err == nil && id != uuid.Nil && id.String() == v
}

// Encode a missing text or file field with an all-ones length marker.
func (r MessageRequest) digest(cid int64) string {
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

func (s *Service) Send(ctx context.Context, uid, cid int64, r MessageRequest) (Message, error) {
	fileID, _ := strconv.ParseInt(r.FileID, 10, 64)
	validFile := r.Type == "file" && r.Text == "" && fileID > 0 && strconv.FormatInt(fileID, 10) == r.FileID
	validText := r.Type == "text" && r.FileID == "" && strings.TrimSpace(r.Text) != "" && utf8.ValidString(r.Text) && len(r.Text) <= 16384
	if !validUUID(r.ClientID) || !validUUID(r.Membership) || !validFile && !validText {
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
		if validFile {
			n, err := q.BindAttachment(ctx, query.BindAttachmentParams{ID: fileID, UploaderID: uid, ConversationID: cid, MembershipID: r.Membership, ExpiresAt: sql.NullInt64{Int64: now, Valid: true}})
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrFile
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
		m, err = q.InsertMessage(ctx, query.InsertMessageParams{Kind: r.Type, ConversationID: cid, Seq: seq, SenderID: uid, MembershipID: r.Membership,
			SenderOrdinal: ordinal, ClientMessageID: r.ClientID, RequestDigest: hash, Body: sql.NullString{String: r.Text, Valid: validText}, FileID: sql.NullInt64{Int64: fileID, Valid: validFile}, CreatedAt: now})
		if err != nil {
			return err
		}
		return q.EnqueueMessage(ctx, query.EnqueueMessageParams{ResourceID: m.ID, AvailableAt: now, CreatedAt: now})
	})
	if err != nil {
		return Message{}, err
	}
	s.signal()
	msg := messageFrom(m)
	err = s.populateFiles(ctx, []*Message{&msg})
	return msg, err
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
	var files []*Message
	for i, m := range rows {
		out.Items[i] = messageFrom(m)
		if m.FileID.Valid {
			files = append(files, &out.Items[i])
		}
	}
	return out, s.populateFiles(ctx, files)
}

type Progress struct {
	GroupID       int64          `json:"groupId,string,omitempty"`
	JoinPolicy    string         `json:"joinPolicy,omitempty"`
	AvatarURL     string         `json:"avatarUrl,omitempty"`
	HistoryPolicy *HistoryPolicy `json:"historyPolicy,omitempty"`
	ID            int64          `json:"conversationId,string"`
	Role          string         `json:"role,omitempty"`
	Title         string         `json:"title,omitempty"`
	Membership    string         `json:"membershipId"`
	Visible       int64          `json:"visibleFromSeq,string"`
	Latest        int64          `json:"latestSeq,string"`
	Read          int64          `json:"readSeq,string"`
	Unread        int64          `json:"unreadCount,string"`
}

type Summary struct {
	Progress
	Peer     *User     `json:"peer,omitempty"`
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
			p.GroupID, p.JoinPolicy = r.ID, r.JoinPolicy
			p.Role = r.Role
			p.HistoryPolicy = historyPolicy(r.HistoryLimit)
			p.AvatarURL = groupAvatarURL(r.ID, r.GroupAvatarID)
			p.Title = r.Title.String
		}
		out.Items = append(out.Items, p)
	}
	return out, nil
}

func (s *Service) List(ctx context.Context, uid int64, targets []int64, stamp, cursor, limit int64) (Page[Summary], error) {
	out := Page[Summary]{Items: []Summary{}}
	var files []*Message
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
			item.GroupID, item.JoinPolicy = r.ID, r.JoinPolicy
			item.Role = r.Role
			item.HistoryPolicy = historyPolicy(r.HistoryLimit)
			item.AvatarURL = groupAvatarURL(r.ID, r.GroupAvatarID)
		} else if r.PeerID.Valid {
			peer := profile(r.PeerID.Int64, r.DisplayName, r.AvatarID)
			item.Peer = &peer
		}
		if r.LastID.Valid {
			item.Last = &Message{ID: r.LastID.Int64, ConversationID: r.ID, Seq: r.LatestSeq, SenderID: r.SenderID.Int64, ClientID: r.ClientMessageID.String, Type: "text", Text: r.Body.String, CreatedAt: time.UnixMilli(r.CreatedAt.Int64).UTC()}
			if r.FileID.Valid {
				item.Last.Type = "file"
				item.Last.File = &File{ID: r.FileID.Int64}
				files = append(files, item.Last)
			}
		}
		out.Items = append(out.Items, item)
	}
	return out, s.populateFiles(ctx, files)
}

// Direct returns an active conversation or a request awaiting the peer's decision.
func (s *Service) Direct(ctx context.Context, uid, peer int64, requestID string) (Summary, *Invitation, error) {
	if uid == peer || peer < 1 || !validUUID(requestID) {
		return Summary{}, nil, ErrInvalid
	}
	key := sql.NullString{String: fmt.Sprintf("%d/%d", min(uid, peer), max(uid, peer)), Valid: true}
	rid := sql.NullString{String: requestID, Valid: true}
	var cid int64
	var pending *Invitation
	err := s.db.Write(ctx, func(q *query.Queries) error {
		if err := activeUser(ctx, q, peer); err != nil {
			return err
		}
		prior, err := q.CreatedConversation(ctx, query.CreatedConversationParams{CreatorID: uid, ClientRequestID: requestID})
		if err == nil && prior.DirectKey != key {
			return ErrConflict
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		prev, err := q.PreviousInvitation(ctx, query.PreviousInvitationParams{InviterID: uid, ClientRequestID: rid})
		if err == nil && prev.InviteeID != peer {
			return ErrConflict
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := time.Now().UnixMilli()
		cid, err = q.DirectID(ctx, key)
		if errors.Is(err, sql.ErrNoRows) {
			if err = q.CreateDirect(ctx, query.CreateDirectParams{CreatorID: uid, ClientRequestID: requestID, DirectKey: key, CreatedAt: now, LastActivityAt: now}); err != nil {
				return err
			}
			cid, err = q.DirectID(ctx, key)
		}
		if err != nil {
			return err
		}
		if _, err = q.Member(ctx, query.MemberParams{ConversationID: cid, UserID: uid}); err == nil {
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		pending = &Invitation{Kind: "direct", ConversationID: cid, State: "pending", InviteeID: peer}
		if prev.ID != 0 {
			pending.ID = prev.ID
			pending.State = prev.State
			return nil
		}
		existing, err := q.DirectPending(ctx, cid)
		if err == nil {
			pending.ID = existing.ID
			pending.InviteeID = existing.InviteeID
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err = q.CreateInvitation(ctx, query.CreateInvitationParams{ConversationID: cid, InviterID: uid, InviteeID: peer, CreatedAt: now, ClientRequestID: rid}); err != nil {
			return err
		}
		pending.ID, err = q.PendingInvitation(ctx, query.PendingInvitationParams{ConversationID: cid, InviteeID: peer})
		return err
	})
	if err != nil {
		return Summary{}, nil, err
	}
	if pending != nil {
		s.signal()
		return Summary{}, pending, nil
	}
	summary, err := s.summary(ctx, uid, cid)
	return summary, nil, err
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
