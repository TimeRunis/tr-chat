package httpapi

import (
	"math"
	"net/http"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/go-chi/chi/v5"
)

func (a *API) findGroup(w http.ResponseWriter, r *http.Request, s auth.Session) {
	group, err := a.Groups.FindGroup(r.Context(), s.ID, pathID(r))
	if err != nil {
		failure(w, err)
		return
	}
	success(w, group)
}

func (a *API) joinGroup(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in struct {
		ClientID string `json:"clientRequestId"`
		Message  string `json:"message"`
	}
	if !decode(w, r, &in) {
		return
	}
	result, err := a.Groups.JoinGroup(r.Context(), s.ID, pathID(r), in.ClientID, in.Message)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, result)
}

func (a *API) setJoinPolicy(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in struct {
		Membership string `json:"membershipId"`
		JoinPolicy string `json:"joinPolicy"`
	}
	if !decode(w, r, &in) {
		return
	}
	group, err := a.Groups.SetJoinPolicy(r.Context(), s.ID, pathID(r), in.Membership, in.JoinPolicy)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, group)
}

func (a *API) reviewJoin(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in struct {
		Membership string `json:"membershipId"`
		Decision   string `json:"decision"`
		Remark     string `json:"remark"`
	}
	if !decode(w, r, &in) {
		return
	}
	cid, id := pathID(r), number(chi.URLParam(r, "request"), 0)
	result, err := a.Groups.ReviewJoin(r.Context(), s.ID, cid, id, in.Membership, in.Decision, in.Remark)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, result)
}

func (a *API) myJoins(w http.ResponseWriter, r *http.Request, s auth.Session) {
	q := r.URL.Query()
	cursor, limit := number(q.Get("cursor"), math.MaxInt64), pageSize(q)
	page, err := a.Groups.MyJoins(r.Context(), s.ID, cursor, limit)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}

func (a *API) pendingJoins(w http.ResponseWriter, r *http.Request, s auth.Session) {
	q := r.URL.Query()
	cursor, limit := number(q.Get("cursor"), 0), pageSize(q)
	page, err := a.Groups.PendingJoins(r.Context(), s.ID, pathID(r), cursor, limit)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}
