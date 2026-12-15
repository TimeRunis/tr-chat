package httpapi

import (
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/go-chi/chi/v5"
)

func (a *API) createConversation(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in struct {
		Kind          string                      `json:"kind"`
		PeerID        int64                       `json:"peerId,string"`
		ClientID      string                      `json:"clientRequestId"`
		Title         string                      `json:"title"`
		MemberIDs     []string                    `json:"memberIds"`
		HistoryPolicy *conversation.HistoryPolicy `json:"historyPolicy"`
		JoinPolicy    string                      `json:"joinPolicy"`
	}
	if !decode(w, r, &in) {
		return
	}
	var item conversation.Summary
	var err error
	switch {
	case in.Kind == "direct" && in.Title == "" && in.MemberIDs == nil && in.HistoryPolicy == nil && in.JoinPolicy == "":
		var request *conversation.Invitation
		item, request, err = a.Conversations.Direct(r.Context(), s.ID, in.PeerID, in.ClientID)
		if err == nil && request != nil {
			success(w, request)
			return
		}
	case in.Kind == "group" && in.PeerID == 0:
		ids := make([]int64, len(in.MemberIDs))
		for i, id := range in.MemberIDs {
			ids[i] = number(id, 0)
		}
		item, err = a.Groups.CreateGroup(r.Context(), s.ID, in.ClientID, in.Title, ids, in.HistoryPolicy, in.JoinPolicy)
	default:
		failure(w, core.ErrInvalid)
		return
	}
	if err != nil {
		failure(w, err)
		return
	}
	if item.Peer != nil && !item.ReadOnly {
		item.Peer.Online = a.Hub.Online(item.Peer.ID)
	}
	success(w, item)
}

func (a *API) deleteDirect(w http.ResponseWriter, r *http.Request, s auth.Session) {
	cid := pathID(r)
	membership := r.URL.Query().Get("membershipId")
	if err := a.Conversations.DeleteDirect(r.Context(), s.ID, cid, membership); err != nil {
		failure(w, err)
		return
	}
	success(w, map[string]any{"conversationId": strconv.FormatInt(cid, 10), "membershipId": membership, "active": false})
}

func (a *API) list(w http.ResponseWriter, r *http.Request, s auth.Session) {
	q := r.URL.Query()
	limit := pageSize(q)
	stamp, id := int64(math.MaxInt64), int64(math.MaxInt64)
	if c := q.Get("cursor"); c != "" {
		x, y, _ := strings.Cut(c, ".")
		stamp, id = number(x, -1), number(y, -1)
	}
	if !core.ValidLimit(limit) || stamp < 0 || id <= 0 || q.Has("ids") && q.Has("cursor") {
		failure(w, core.ErrInvalid)
		return
	}
	var ids []int64
	if q.Has("ids") {
		for v := range strings.SplitSeq(q.Get("ids"), ",") {
			target := number(v, 0)
			if target <= 0 || len(ids) >= core.MaxPageSize {
				failure(w, core.ErrInvalid)
				return
			}
			ids = append(ids, target)
		}
		limit = int64(len(ids))
	}
	page, err := a.Conversations.List(r.Context(), s.ID, ids, stamp, id, limit)
	if err != nil {
		failure(w, err)
		return
	}
	for _, item := range page.Items {
		if item.Peer != nil && !item.ReadOnly {
			item.Peer.Online = a.Hub.Online(item.Peer.ID)
		}
	}
	success(w, page)
}

func (a *API) progress(w http.ResponseWriter, r *http.Request, s auth.Session) {
	q := r.URL.Query()
	limit, cursor := pageSize(q), number(q.Get("cursor"), 0)
	page, err := a.Conversations.Sync(r.Context(), s.ID, cursor, limit)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}

func (a *API) invitations(w http.ResponseWriter, r *http.Request, s auth.Session) {
	q := r.URL.Query()
	cursor, limit := number(q.Get("cursor"), 0), pageSize(q)
	page, err := a.Conversations.Invitations(r.Context(), s.ID, cursor, limit)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}

func (a *API) decideInvitation(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in struct {
		Decision string `json:"decision"`
	}
	if !decode(w, r, &in) {
		return
	}
	result, err := a.Invitations.DecideInvitation(r.Context(), s.ID, number(chi.URLParam(r, "invitation"), 0), in.Decision)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, result)
}
