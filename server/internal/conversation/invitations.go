package conversation

import (
	"context"
	"strconv"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/store/query"
	"github.com/TimeRunis/tr-chat/server/internal/user"
)

type Invitation struct {
	GroupID          int64      `json:"groupId,string,omitempty"`
	Kind             string     `json:"kind"`
	InviteeID        int64      `json:"inviteeId,string,omitempty"`
	ID               int64      `json:"invitationId,string"`
	ConversationID   int64      `json:"conversationId,string"`
	State            string     `json:"state"`
	Title            string     `json:"title,omitempty"`
	InviterID        int64      `json:"inviterId,string,omitempty"`
	InviterName      string     `json:"inviterName,omitempty"`
	InviterAvatarURL string     `json:"inviterAvatarUrl,omitempty"`
	CreatedAt        *time.Time `json:"createdAt,omitempty"`
	Membership       string     `json:"membershipId,omitempty"`
}

func (s *Service) Invitations(ctx context.Context, uid, cursor, limit int64) (core.Page[Invitation], error) {
	var page core.Page[Invitation]
	if cursor < 0 || !core.ValidLimit(limit) {
		return page, core.ErrInvalid
	}
	rows, err := s.db.Read.InvitationInbox(ctx, query.InvitationInboxParams{InviteeID: uid, ID: cursor, Limit: limit + 1})
	if err != nil {
		return page, err
	}
	items := make([]Invitation, len(rows))
	for i, r := range rows {
		created := time.UnixMilli(r.CreatedAt).UTC()
		item := Invitation{
			ID: r.ID, ConversationID: r.ConversationID, Kind: r.Kind, Title: r.Title.String, State: "pending",
			InviterID: r.InviterID, InviterName: r.DisplayName, CreatedAt: &created,
			InviterAvatarURL: user.AvatarURL(r.InviterID, r.AvatarID),
		}
		if r.Kind == "group" {
			item.GroupID = r.ConversationID
		}
		items[i] = item
	}
	return core.TrimPage(items, limit, func(v Invitation) string { return strconv.FormatInt(v.ID, 10) }), nil
}
