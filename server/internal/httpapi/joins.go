package httpapi

import (
	"math"
	"net/http"

	"github.com/TimeRunis/tr-chat/server/internal/chat"
	"github.com/go-chi/chi/v5"
)

func (a *API) findGroup(w http.ResponseWriter, r *http.Request, s chat.Session) {
	group, err := a.service.FindGroup(r.Context(), s.ID, number(chi.URLParam(r, "id"), 0))
	if err != nil {
		failure(w, err)
		return
	}
	success(w, group)
}

func (a *API) joinGroup(w http.ResponseWriter, r *http.Request, s chat.Session) {
	var in struct {
		ClientID string `json:"clientRequestId"`
		Message  string `json:"message"`
	}
	if !decode(w, r, &in) {
		return
	}
	result, err := a.service.JoinGroup(r.Context(), s.ID, number(chi.URLParam(r, "id"), 0), in.ClientID, in.Message)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, result)
}

func (a *API) setJoinPolicy(w http.ResponseWriter, r *http.Request, s chat.Session) {
	var in struct {
		Membership string `json:"membershipId"`
		JoinPolicy string `json:"joinPolicy"`
	}
	if !decode(w, r, &in) {
		return
	}
	group, err := a.service.SetJoinPolicy(r.Context(), s.ID, number(chi.URLParam(r, "id"), 0), in.Membership, in.JoinPolicy)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, group)
}

func (a *API) reviewJoin(w http.ResponseWriter, r *http.Request, s chat.Session) {
	var in struct {
		Membership string `json:"membershipId"`
		Decision   string `json:"decision"`
		Remark     string `json:"remark"`
	}
	if !decode(w, r, &in) {
		return
	}
	cid, id := number(chi.URLParam(r, "id"), 0), number(chi.URLParam(r, "request"), 0)
	result, err := a.service.ReviewJoin(r.Context(), s.ID, cid, id, in.Membership, in.Decision, in.Remark)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, result)
}

func (a *API) myJoins(w http.ResponseWriter, r *http.Request, s chat.Session) {
	q := r.URL.Query()
	cursor, limit := number(q.Get("cursor"), math.MaxInt64), number(q.Get("limit"), 30)
	if cursor < 1 || limit < 1 || limit > 100 {
		failure(w, chat.ErrInvalid)
		return
	}
	page, err := a.service.MyJoins(r.Context(), s.ID, cursor, limit)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}

func (a *API) pendingJoins(w http.ResponseWriter, r *http.Request, s chat.Session) {
	q := r.URL.Query()
	cursor, limit := number(q.Get("cursor"), 0), number(q.Get("limit"), 30)
	if cursor < 0 || limit < 1 || limit > 100 {
		failure(w, chat.ErrInvalid)
		return
	}
	page, err := a.service.PendingJoins(r.Context(), s.ID, number(chi.URLParam(r, "id"), 0), cursor, limit)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}
