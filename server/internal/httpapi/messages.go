package httpapi

import (
	"net/http"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/go-chi/chi/v5"
)

func (a *API) send(w http.ResponseWriter, r *http.Request, s auth.Session) {
	cid := pathID(r)
	if cid <= 0 {
		failure(w, core.ErrInvalid)
		return
	}
	var req message.MessageRequest
	if !decode(w, r, &req) {
		return
	}
	m, err := a.Messages.Send(r.Context(), s.ID, cid, req)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, m)
}

func (a *API) forwardFile(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var req message.ForwardRequest
	if !decode(w, r, &req) {
		return
	}
	m, err := a.Messages.ForwardFile(r.Context(), s.ID, pathID(r), req, a.Media)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, m)
}

func (a *API) history(w http.ResponseWriter, r *http.Request, s auth.Session) {
	cid := pathID(r)
	q := r.URL.Query()
	before, after, limit := number(q.Get("beforeSeq"), 0), number(q.Get("afterSeq"), -1), pageSize(q)
	if cid <= 0 || q.Has("beforeSeq") && before <= 0 || q.Has("afterSeq") && after < 0 {
		failure(w, core.ErrInvalid)
		return
	}
	page, err := a.Messages.History(r.Context(), s.ID, cid, before, after, limit)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}

func (a *API) messageChanges(w http.ResponseWriter, r *http.Request, s auth.Session) {
	q := r.URL.Query()
	page, err := a.Messages.Changes(r.Context(), s.ID, pathID(r), number(q.Get("afterChangeSeq"), 0), pageSize(q))
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}

func (a *API) editMessage(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var req message.EditRequest
	if !decode(w, r, &req) {
		return
	}
	id := number(chi.URLParam(r, "message"), 0)
	m, err := a.Messages.Edit(r.Context(), s.ID, pathID(r), id, req)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, m)
}

func (a *API) recallMessage(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var req struct {
		Membership string `json:"membershipId"`
	}
	if !decode(w, r, &req) {
		return
	}
	id := number(chi.URLParam(r, "message"), 0)
	m, err := a.Messages.Recall(r.Context(), s.ID, pathID(r), id, req.Membership)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, m)
}

func (a *API) read(w http.ResponseWriter, r *http.Request, s auth.Session) {
	cid := pathID(r)
	var req struct {
		Membership string `json:"membershipId"`
		ReadSeq    *int64 `json:"readSeq,string"`
	}
	if !decode(w, r, &req) {
		return
	}
	if cid <= 0 || req.ReadSeq == nil {
		failure(w, core.ErrInvalid)
		return
	}
	out, err := a.Messages.MarkRead(r.Context(), s.ID, cid, req.Membership, *req.ReadSeq)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, out)
}
