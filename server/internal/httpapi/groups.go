package httpapi

import (
	"net/http"
	"strconv"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/go-chi/chi/v5"
)

func (a *API) members(w http.ResponseWriter, r *http.Request, s auth.Session) {
	cid := pathID(r)
	if cid <= 0 {
		failure(w, core.ErrInvalid)
		return
	}
	members, err := a.Groups.Members(r.Context(), s.ID, cid)
	if err != nil {
		failure(w, err)
		return
	}
	for i := range members.Items {
		members.Items[i].Online = a.Hub.Online(members.Items[i].UserID)
	}
	success(w, members)
}

func (a *API) inviteMember(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in struct {
		Membership string `json:"membershipId"`
		UserID     int64  `json:"userId,string"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.UserID <= 0 {
		failure(w, core.ErrInvalid)
		return
	}
	cid := pathID(r)
	member, err := a.Groups.InviteMember(r.Context(), s.ID, cid, in.UserID, in.Membership)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, member)
}

func (a *API) removeMember(w http.ResponseWriter, r *http.Request, s auth.Session) {
	cid := pathID(r)
	target := number(chi.URLParam(r, "uid"), 0)
	if target <= 0 || target == s.ID {
		failure(w, core.ErrInvalid)
		return
	}
	if err := a.Groups.RemoveMember(r.Context(), s.ID, cid, target, r.URL.Query().Get("membershipId")); err != nil {
		failure(w, err)
		return
	}
	success(w, group.GroupMember{ConversationID: cid, UserID: target, Active: false})
}

func (a *API) setRole(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in struct {
		Membership string `json:"membershipId"`
		Role       string `json:"role"`
	}
	if !decode(w, r, &in) {
		return
	}
	cid := pathID(r)
	target := number(chi.URLParam(r, "uid"), 0)
	if target <= 0 {
		failure(w, core.ErrInvalid)
		return
	}
	member, err := a.Groups.SetRole(r.Context(), s.ID, cid, target, in.Membership, in.Role)
	if err != nil {
		failure(w, err)
		return
	}
	member.Online = a.Hub.Online(member.UserID)
	success(w, member)
}

func (a *API) renameGroup(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in struct {
		Membership string `json:"membershipId"`
		Title      string `json:"title"`
	}
	if !decode(w, r, &in) {
		return
	}
	cid := pathID(r)
	group, err := a.Groups.Rename(r.Context(), s.ID, cid, in.Membership, in.Title)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, group)
}

func (a *API) setHistoryPolicy(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in struct {
		Membership string                     `json:"membershipId"`
		Policy     conversation.HistoryPolicy `json:"historyPolicy"`
	}
	if !decode(w, r, &in) {
		return
	}
	cid := pathID(r)
	group, err := a.Groups.SetHistoryPolicy(r.Context(), s.ID, cid, in.Membership, in.Policy)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, group)
}

func (a *API) dissolveGroup(w http.ResponseWriter, r *http.Request, s auth.Session) {
	cid := pathID(r)
	if err := a.Groups.Dissolve(r.Context(), s.ID, cid, r.URL.Query().Get("membershipId")); err != nil {
		failure(w, err)
		return
	}
	success(w, map[string]any{"conversationId": strconv.FormatInt(cid, 10), "active": false})
}

func (a *API) leave(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in struct {
		Membership string `json:"membershipId"`
	}
	if !decode(w, r, &in) {
		return
	}
	cid := pathID(r)
	if err := a.Groups.RemoveMember(r.Context(), s.ID, cid, s.ID, in.Membership); err != nil {
		failure(w, err)
		return
	}
	success(w, group.GroupMember{ConversationID: cid, UserID: s.ID, Active: false, Membership: in.Membership})
}
