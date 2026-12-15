package httpapi

import (
	"net/http"
	"strconv"

	"github.com/TimeRunis/tr-chat/server/internal/chat"
	"github.com/go-chi/chi/v5"
)

func (a *API) members(w http.ResponseWriter, r *http.Request, s chat.Session) {
	cid := number(chi.URLParam(r, "id"), 0)
	if cid <= 0 {
		failure(w, chat.ErrInvalid)
		return
	}
	members, err := a.service.Members(r.Context(), s.ID, cid)
	if err != nil {
		failure(w, err)
		return
	}
	for i := range members.Items {
		members.Items[i].Online = a.hub.online(members.Items[i].UserID)
	}
	success(w, members)
}

func (a *API) inviteMember(w http.ResponseWriter, r *http.Request, s chat.Session) {
	var in struct {
		Membership string `json:"membershipId"`
		UserID     int64  `json:"userId,string"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.UserID <= 0 {
		failure(w, chat.ErrInvalid)
		return
	}
	cid := number(chi.URLParam(r, "id"), 0)
	member, err := a.service.InviteMember(r.Context(), s.ID, cid, in.UserID, in.Membership)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, member)
}

func (a *API) removeMember(w http.ResponseWriter, r *http.Request, s chat.Session) {
	cid := number(chi.URLParam(r, "id"), 0)
	target := number(chi.URLParam(r, "uid"), 0)
	if target <= 0 || target == s.ID {
		failure(w, chat.ErrInvalid)
		return
	}
	if err := a.service.RemoveMember(r.Context(), s.ID, cid, target, r.URL.Query().Get("membershipId")); err != nil {
		failure(w, err)
		return
	}
	success(w, chat.GroupMember{ConversationID: cid, UserID: target, Active: false})
}

func (a *API) setRole(w http.ResponseWriter, r *http.Request, s chat.Session) {
	var in struct {
		Membership string `json:"membershipId"`
		Role       string `json:"role"`
	}
	if !decode(w, r, &in) {
		return
	}
	cid := number(chi.URLParam(r, "id"), 0)
	target := number(chi.URLParam(r, "uid"), 0)
	if target <= 0 {
		failure(w, chat.ErrInvalid)
		return
	}
	member, err := a.service.SetRole(r.Context(), s.ID, cid, target, in.Membership, in.Role)
	if err != nil {
		failure(w, err)
		return
	}
	member.Online = a.hub.online(member.UserID)
	success(w, member)
}

func (a *API) renameGroup(w http.ResponseWriter, r *http.Request, s chat.Session) {
	var in struct {
		Membership string `json:"membershipId"`
		Title      string `json:"title"`
	}
	if !decode(w, r, &in) {
		return
	}
	cid := number(chi.URLParam(r, "id"), 0)
	group, err := a.service.Rename(r.Context(), s.ID, cid, in.Membership, in.Title)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, group)
}

func (a *API) setHistoryPolicy(w http.ResponseWriter, r *http.Request, s chat.Session) {
	var in struct {
		Membership string             `json:"membershipId"`
		Policy     chat.HistoryPolicy `json:"historyPolicy"`
	}
	if !decode(w, r, &in) {
		return
	}
	cid := number(chi.URLParam(r, "id"), 0)
	group, err := a.service.SetHistoryPolicy(r.Context(), s.ID, cid, in.Membership, in.Policy)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, group)
}

func (a *API) dissolveGroup(w http.ResponseWriter, r *http.Request, s chat.Session) {
	cid := number(chi.URLParam(r, "id"), 0)
	if err := a.service.Dissolve(r.Context(), s.ID, cid, r.URL.Query().Get("membershipId")); err != nil {
		failure(w, err)
		return
	}
	success(w, map[string]any{"conversationId": strconv.FormatInt(cid, 10), "active": false})
}
func (a *API) renameSelf(w http.ResponseWriter, r *http.Request, s chat.Session) {
	var in struct {
		DisplayName string `json:"displayName"`
	}
	if !decode(w, r, &in) {
		return
	}
	user, err := a.service.RenameSelf(r.Context(), s.ID, in.DisplayName)
	if err != nil {
		failure(w, err)
		return
	}
	user.Online = a.hub.online(s.ID)
	success(w, user)
}
func (a *API) leave(w http.ResponseWriter, r *http.Request, s chat.Session) {
	var in struct {
		Membership string `json:"membershipId"`
	}
	if !decode(w, r, &in) {
		return
	}
	cid := number(chi.URLParam(r, "id"), 0)
	if err := a.service.RemoveMember(r.Context(), s.ID, cid, s.ID, in.Membership); err != nil {
		failure(w, err)
		return
	}
	success(w, chat.GroupMember{ConversationID: cid, UserID: s.ID, Active: false, Membership: in.Membership})
}
func (a *API) invitations(w http.ResponseWriter, r *http.Request, s chat.Session) {
	q := r.URL.Query()
	cursor, limit := number(q.Get("cursor"), 0), number(q.Get("limit"), 30)
	if cursor < 0 || limit < 1 || limit > 100 {
		failure(w, chat.ErrInvalid)
		return
	}
	page, err := a.service.Invitations(r.Context(), s.ID, cursor, limit)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}
func (a *API) decideInvitation(w http.ResponseWriter, r *http.Request, s chat.Session) {
	var in struct {
		Decision string `json:"decision"`
	}
	if !decode(w, r, &in) {
		return
	}
	result, err := a.service.DecideInvitation(r.Context(), s.ID, number(chi.URLParam(r, "invitation"), 0), in.Decision)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, result)
}
