package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
)

type Service struct {
	db       *store.DB
	messages *message.Service
}

func New(db *store.DB, messages *message.Service) *Service {
	return &Service{db: db, messages: messages}
}

func groupAvatarURL(cid int64, id sql.NullInt64) string {
	if !id.Valid {
		return ""
	}
	return fmt.Sprintf("/api/v1/conversations/%d/avatar?v=%d", cid, id.Int64)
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
	ReadOnly      bool           `json:"readOnly"`
	Visible       int64          `json:"visibleFromSeq,string"`
	Latest        int64          `json:"latestSeq,string"`
	LatestChange  int64          `json:"latestChangeSeq,string"`
	Read          int64          `json:"readSeq,string"`
	Unread        int64          `json:"unreadCount,string"`
}

type Summary struct {
	Progress
	Peer     *user.User       `json:"peer,omitempty"`
	Kind     string           `json:"kind"`
	Last     *message.Message `json:"lastMessage"`
	ActiveAt time.Time        `json:"lastActivityAt"`
}

func progress(id int64, membership string, visible, latest, change, read, sent, atRead, recalled int64) Progress {
	return Progress{
		ID: id, Membership: membership, Visible: visible, Latest: latest, LatestChange: change,
		Read: read, Unread: message.Unread(latest, read, sent, atRead, recalled),
	}
}

func (p *Progress) setGroup(title, role, policy string, history, avatar sql.NullInt64) {
	p.GroupID, p.JoinPolicy = p.ID, policy
	p.Title, p.Role = title, role
	p.HistoryPolicy = historyPolicy(history)
	p.AvatarURL = groupAvatarURL(p.ID, avatar)
}

func (s *Service) Sync(ctx context.Context, uid, cursor, limit int64) (core.Page[Progress], error) {
	var out core.Page[Progress]
	if cursor < 0 || !core.ValidLimit(limit) {
		return out, core.ErrInvalid
	}
	rows, err := s.db.Read.Progress(ctx, query.ProgressParams{UserID: uid, ConversationID: cursor, Limit: limit + 1})
	if err != nil {
		return out, err
	}
	items := make([]Progress, len(rows))
	for i, r := range rows {
		p := progress(r.ID, r.MembershipID, r.VisibleFromSeq, r.LatestSeq, r.LatestChangeSeq, r.ReadSeq, r.SentCount, r.SentAtRead, r.RecalledUnread)
		p.ReadOnly = r.ReadOnly
		if r.Kind == "group" {
			p.setGroup(r.Title.String, r.Role, r.JoinPolicy, r.HistoryLimit, r.GroupAvatarID)
		}
		items[i] = p
	}
	return core.TrimPage(items, limit, func(p Progress) string { return strconv.FormatInt(p.ID, 10) }), nil
}

func (s *Service) List(ctx context.Context, uid int64, targets []int64, stamp, cursor, limit int64) (core.Page[Summary], error) {
	var out core.Page[Summary]
	if !core.ValidLimit(limit) {
		return out, core.ErrInvalid
	}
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
	items := make([]Summary, len(rows))
	for i, r := range rows {
		p := progress(r.ID, r.MembershipID, r.VisibleFromSeq, r.LatestSeq, r.LatestChangeSeq, r.ReadSeq, r.SentCount, r.SentAtRead, r.RecalledUnread)
		p.ReadOnly = r.ReadOnly
		item := Summary{Progress: p, Kind: r.Kind, ActiveAt: time.UnixMilli(r.LastActivityAt).UTC()}
		if r.Kind == "group" {
			item.setGroup(r.DisplayName, r.Role, r.JoinPolicy, r.HistoryLimit, r.GroupAvatarID)
		} else if r.PeerID.Valid {
			item.Title = r.DisplayName
			peer := user.FromRow(r.PeerID.Int64, r.DisplayName, r.AvatarID)
			item.Peer = &peer
		}
		if r.LastID.Valid {
			last := message.FromRow(query.Message{
				ID: r.LastID.Int64, ConversationID: r.ID, Seq: r.LatestSeq, SenderID: r.SenderID.Int64,
				ClientMessageID: r.ClientMessageID.String, Kind: r.LastKind.String, Body: r.Body,
				CreatedAt: r.CreatedAt.Int64, FileID: r.FileID, ChangeSeq: r.ChangeSeq.Int64,
				EditedAt: r.EditedAt, RecalledAt: r.RecalledAt, RecalledBy: r.RecalledBy,
			})
			item.Last = &last
		}
		items[i] = item
	}
	out = core.TrimPage(items, limit, func(v Summary) string {
		return fmt.Sprintf("%d.%d", v.ActiveAt.UnixMilli(), v.ID)
	})
	var files []*message.Message
	for _, item := range out.Items {
		if item.Last != nil && item.Last.File != nil {
			files = append(files, item.Last)
		}
	}
	return out, s.messages.PopulateFiles(ctx, files)
}

func (s *Service) Summary(ctx context.Context, uid, cid int64) (Summary, error) {
	result, err := s.List(ctx, uid, []int64{cid}, math.MaxInt64, math.MaxInt64, 1)
	if err != nil {
		return Summary{}, err
	}
	if len(result.Items) == 0 {
		return Summary{}, core.ErrNotFound
	}
	return result.Items[0], nil
}
