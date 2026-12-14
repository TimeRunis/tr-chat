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
	success(w, members)
}

func (a *API) addMember(w http.ResponseWriter, r *http.Request, s chat.Session) {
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
	member, err := a.service.AddMember(r.Context(), s.ID, cid, in.UserID, in.Membership)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, member)
}

func (a *API) removeMember(w http.ResponseWriter, r *http.Request, s chat.Session) {
	cid := number(chi.URLParam(r, "id"), 0)
	target := number(chi.URLParam(r, "uid"), 0)
	if target <= 0 {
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

func (a *API) dissolveGroup(w http.ResponseWriter, r *http.Request, s chat.Session) {
	cid := number(chi.URLParam(r, "id"), 0)
	if err := a.service.Dissolve(r.Context(), s.ID, cid, r.URL.Query().Get("membershipId")); err != nil {
		failure(w, err)
		return
	}
	success(w, map[string]any{"conversationId": strconv.FormatInt(cid, 10), "active": false})
}
