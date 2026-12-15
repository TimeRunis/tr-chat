package group

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group/role"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
)

const (
	JoinApproval = "approval"
	JoinOpen     = "open"
)

var (
	ErrJoinPending = errors.New("join request already pending")
	ErrJoinClosed  = errors.New("join request closed")
)

func validJoinPolicy(mode string) bool {
	return mode == JoinApproval || mode == JoinOpen
}

func validJoinText(text string) bool {
	return utf8.ValidString(text) && utf8.RuneCountInString(text) <= 256 && strings.IndexFunc(text, unicode.IsControl) < 0
}

type GroupInfo struct {
	GroupID    int64  `json:"groupId,string"`
	Title      string `json:"title"`
	JoinPolicy string `json:"joinPolicy"`
	Joined     bool   `json:"joined"`
	PendingID  int64  `json:"pendingRequestId,string,omitempty"`
}

type JoinRequest struct {
	ID                 int64      `json:"joinRequestId,string"`
	GroupID            int64      `json:"groupId,string"`
	Title              string     `json:"title,omitempty"`
	ApplicantID        int64      `json:"applicantId,string"`
	ApplicantName      string     `json:"applicantName,omitempty"`
	ApplicantAvatarURL string     `json:"applicantAvatarUrl,omitempty"`
	Message            string     `json:"message,omitempty"`
	State              string     `json:"state"`
	Remark             string     `json:"remark,omitempty"`
	CreatedAt          time.Time  `json:"createdAt"`
	ResolvedAt         *time.Time `json:"resolvedAt,omitempty"`
	Membership         string     `json:"membershipId,omitempty"`
}

func joinResult(r query.GroupJoinRequest) JoinRequest {
	out := JoinRequest{ID: r.ID, GroupID: r.ConversationID, ApplicantID: r.ApplicantID,
		Message: r.Message, State: r.State, Remark: r.Remark, CreatedAt: time.UnixMilli(r.CreatedAt).UTC()}
	if r.ResolvedAt.Valid {
		resolved := time.UnixMilli(r.ResolvedAt.Int64).UTC()
		out.ResolvedAt = &resolved
	}
	return out
}

func joinTarget(ctx context.Context, q *query.Queries, uid, cid int64) (query.JoinTargetRow, error) {
	if cid <= 0 {
		return query.JoinTargetRow{}, core.ErrInvalid
	}
	row, err := q.JoinTarget(ctx, query.JoinTargetParams{Uid: uid, Cid: cid})
	if errors.Is(err, sql.ErrNoRows) {
		return row, core.ErrNotFound
	}
	return row, err
}

func (s *Service) FindGroup(ctx context.Context, uid, cid int64) (GroupInfo, error) {
	r, err := joinTarget(ctx, s.db.Read, uid, cid)
	if err != nil {
		return GroupInfo{}, err
	}
	return GroupInfo{GroupID: cid, Title: r.Title.String, JoinPolicy: r.JoinPolicy, Joined: r.MembershipID.Valid, PendingID: r.PendingID.Int64}, nil
}

func cancelJoins(ctx context.Context, q *query.Queries, cid, applicant int64) error {
	return q.CancelJoins(ctx, query.CancelJoinsParams{ConversationID: cid, Applicant: applicant, ResolvedAt: store.Millis(time.Now())})
}

func (s *Service) SetJoinPolicy(ctx context.Context, uid, cid int64, membership, mode string) (conversation.Summary, error) {
	if !validJoinPolicy(mode) {
		return conversation.Summary{}, core.ErrInvalid
	}
	err := s.editGroup(ctx, uid, cid, membership, setJoinPolicy, func(q *query.Queries, actor query.GroupActorRow) error {
		if actor.JoinPolicy == mode {
			return nil
		}
		if err := q.SetJoinPolicy(ctx, query.SetJoinPolicyParams{ID: cid, JoinPolicy: mode}); err != nil {
			return err
		}
		// Switching to open never enrolls a backlog of applicants implicitly.
		if mode == JoinOpen {
			if err := cancelJoins(ctx, q, cid, 0); err != nil {
				return err
			}
		}
		return conversation.Changed(ctx, q, cid)
	})
	if err != nil {
		return conversation.Summary{}, err
	}
	return s.conversations.Summary(ctx, uid, cid)
}

func (s *Service) PendingJoins(ctx context.Context, uid, cid, cursor, limit int64) (core.Page[JoinRequest], error) {
	page := core.Page[JoinRequest]{Items: []JoinRequest{}}
	if cid <= 0 || cursor < 0 || !core.ValidLimit(limit) {
		return page, core.ErrInvalid
	}
	actor, err := s.db.Read.GroupActor(ctx, query.GroupActorParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) {
		return page, core.ErrNotFound
	}
	if err != nil {
		return page, err
	}
	if !role.CanManage(actor.Role) {
		return page, ErrForbidden
	}
	rows, err := s.db.Read.PendingJoins(ctx, query.PendingJoinsParams{Uid: uid, Cid: cid, Cursor: cursor, PageSize: limit + 1})
	if err != nil {
		return page, err
	}
	for _, r := range rows {
		item := joinResult(r.GroupJoinRequest)
		item.ApplicantName = r.DisplayName
		item.ApplicantAvatarURL = user.AvatarURL(item.ApplicantID, r.AvatarID)
		page.Items = append(page.Items, item)
	}
	return core.TrimPage(page.Items, limit, joinCursor), nil
}

func (s *Service) MyJoins(ctx context.Context, uid, cursor, limit int64) (core.Page[JoinRequest], error) {
	page := core.Page[JoinRequest]{Items: []JoinRequest{}}
	if cursor < 1 || !core.ValidLimit(limit) {
		return page, core.ErrInvalid
	}
	rows, err := s.db.Read.MyJoins(ctx, query.MyJoinsParams{Uid: uid, Cursor: cursor, PageSize: limit + 1})
	if err != nil {
		return page, err
	}
	for _, r := range rows {
		item := joinResult(r.GroupJoinRequest)
		item.Title = r.Title.String
		if r.CurrentMembership == r.GroupJoinRequest.JoinedMembership {
			item.Membership = r.CurrentMembership.String
		}
		page.Items = append(page.Items, item)
	}
	return core.TrimPage(page.Items, limit, joinCursor), nil
}

func joinCursor(item JoinRequest) string { return strconv.FormatInt(item.ID, 10) }
