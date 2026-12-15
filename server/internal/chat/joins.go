package chat

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TimeRunis/tr-chat/server/internal/store/query"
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
		return query.JoinTargetRow{}, ErrInvalid
	}
	row, err := q.JoinTarget(ctx, query.JoinTargetParams{Uid: uid, Cid: cid})
	if errors.Is(err, sql.ErrNoRows) {
		return row, ErrNotFound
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
	return q.CancelJoins(ctx, query.CancelJoinsParams{ConversationID: cid, Applicant: applicant, ResolvedAt: millis(time.Now())})
}

func (s *Service) SetJoinPolicy(ctx context.Context, uid, cid int64, membership, mode string) (Summary, error) {
	if !validJoinPolicy(mode) {
		return Summary{}, ErrInvalid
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
		return changed(ctx, q, cid)
	})
	if err != nil {
		return Summary{}, err
	}
	return s.summary(ctx, uid, cid)
}

// Invitations, direct joins and approvals freeze the same history window at entry.
func groupHistoryStart(latest int64, limit sql.NullInt64) int64 {
	if limit.Valid {
		return max(1, latest-limit.Int64+1)
	}
	return 1
}

func admit(ctx context.Context, q *query.Queries, uid, cid, latest int64, limit sql.NullInt64) (sql.NullString, error) {
	if err := activeUser(ctx, q, uid); err != nil {
		return sql.NullString{}, err
	}
	membership, err := join(ctx, q, cid, uid, latest, groupHistoryStart(latest, limit), Member)
	if err != nil {
		return sql.NullString{}, err
	}
	return present(membership), nil
}

func (s *Service) JoinGroup(ctx context.Context, uid, cid int64, clientID, message string) (JoinRequest, error) {
	message = strings.TrimSpace(message)
	if !validUUID(clientID) || !validJoinText(message) {
		return JoinRequest{}, ErrInvalid
	}
	var result JoinRequest
	err := s.db.Write(ctx, func(q *query.Queries) error {
		group, err := joinTarget(ctx, q, uid, cid)
		if err != nil {
			return err
		}
		prior, err := q.PreviousJoin(ctx, query.PreviousJoinParams{ApplicantID: uid, ClientRequestID: clientID})
		if err == nil {
			if prior.ConversationID != cid || prior.Message != message {
				return ErrConflict
			}
			if prior.JoinedMembership.Valid && prior.JoinedMembership != group.MembershipID {
				return ErrJoinClosed
			}
			result = joinResult(prior)
			result.Membership = prior.JoinedMembership.String
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if group.MembershipID.Valid {
			return ErrAlreadyMember
		}
		if group.PendingID.Valid {
			return ErrJoinPending
		}
		now := time.Now()
		in := query.InsertJoinParams{ConversationID: cid, ApplicantID: uid, ClientRequestID: clientID,
			Message: message, State: "pending", CreatedAt: now.UnixMilli()}
		if group.JoinPolicy == JoinOpen {
			in.JoinedMembership, err = admit(ctx, q, uid, cid, group.LatestSeq, group.HistoryLimit)
			if err != nil {
				return err
			}
			in.State, in.ResolvedAt = "approved", millis(now)
			if err := q.CancelGroupInvite(ctx, query.CancelGroupInviteParams{ConversationID: cid, InviteeID: uid, ResolvedAt: in.ResolvedAt}); err != nil {
				return err
			}
		}
		row, err := q.InsertJoin(ctx, in)
		if err != nil {
			return err
		}
		result = joinResult(row)
		if row.JoinedMembership.Valid {
			result.Membership = row.JoinedMembership.String
			return changed(ctx, q, cid)
		}
		return nil
	})
	if err == nil {
		s.signal()
	}
	return result, err
}

func (s *Service) ReviewJoin(ctx context.Context, uid, cid, id int64, membership, decision, remark string) (JoinRequest, error) {
	remark = strings.TrimSpace(remark)
	if id <= 0 || (decision != "approve" && decision != "reject") || !validJoinText(remark) {
		return JoinRequest{}, ErrInvalid
	}
	state := "rejected"
	if decision == "approve" {
		state = "approved"
	}
	var result JoinRequest
	err := s.editGroup(ctx, uid, cid, membership, reviewJoin, func(q *query.Queries, actor query.GroupActorRow) error {
		row, err := q.ReviewTarget(ctx, query.ReviewTargetParams{ConversationID: cid, ID: id})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if row.State != "pending" {
			if row.ReviewerID.Int64 != uid || row.State != state || row.Remark != remark {
				return ErrJoinClosed
			}
			result = joinResult(row)
			return nil
		}
		update := query.ResolveJoinParams{ID: id, State: state, Remark: remark, ReviewerID: sql.NullInt64{Int64: uid, Valid: true}, ResolvedAt: millis(time.Now())}
		if state == "approved" {
			update.JoinedMembership, err = admit(ctx, q, row.ApplicantID, cid, actor.LatestSeq, actor.HistoryLimit)
			if err != nil {
				return err
			}
		}
		// An older invitation cannot override a manager's latest decision.
		if err := q.CancelGroupInvite(ctx, query.CancelGroupInviteParams{ConversationID: cid, InviteeID: row.ApplicantID, ResolvedAt: update.ResolvedAt}); err != nil {
			return err
		}
		row, err = q.ResolveJoin(ctx, update)
		if err != nil {
			return err
		}
		result = joinResult(row)
		if state == "approved" {
			return changed(ctx, q, cid)
		}
		return nil
	})
	return result, err
}

func (s *Service) PendingJoins(ctx context.Context, uid, cid, cursor, limit int64) (Page[JoinRequest], error) {
	page := Page[JoinRequest]{Items: []JoinRequest{}}
	if cid <= 0 {
		return page, ErrInvalid
	}
	actor, err := s.db.Read.GroupActor(ctx, query.GroupActorParams{ConversationID: cid, UserID: uid})
	if errors.Is(err, sql.ErrNoRows) {
		return page, ErrNotFound
	}
	if err != nil {
		return page, err
	}
	if actor.Role != Owner && actor.Role != Admin {
		return page, ErrForbidden
	}
	rows, err := s.db.Read.PendingJoins(ctx, query.PendingJoinsParams{Uid: uid, Cid: cid, Cursor: cursor, PageSize: limit + 1})
	if err != nil {
		return page, err
	}
	for _, r := range rows {
		item := joinResult(r.GroupJoinRequest)
		item.ApplicantName = r.DisplayName
		item.ApplicantAvatarURL = avatarURL(item.ApplicantID, r.AvatarID)
		page.Items = append(page.Items, item)
	}
	return joinPage(page, limit), nil
}

func (s *Service) MyJoins(ctx context.Context, uid, cursor, limit int64) (Page[JoinRequest], error) {
	page := Page[JoinRequest]{Items: []JoinRequest{}}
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
	return joinPage(page, limit), nil
}

func joinPage(page Page[JoinRequest], limit int64) Page[JoinRequest] {
	if int64(len(page.Items)) > limit {
		page.Items = page.Items[:limit]
		next := strconv.FormatInt(page.Items[limit-1].ID, 10)
		page.Next = &next
		page.More = true
	}
	return page
}
