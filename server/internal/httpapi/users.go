package httpapi

import (
	"net/http"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"github.com/go-chi/chi/v5"
)

func (a *API) lookup(w http.ResponseWriter, r *http.Request, s auth.Session) {
	u, err := a.Users.Lookup(r.Context(), r.URL.Query().Get("account"))
	if err != nil {
		failure(w, err)
		return
	}
	a.showProfile(w, r, s.ID, u)
}

func (a *API) profile(w http.ResponseWriter, r *http.Request, s auth.Session) {
	uid := number(chi.URLParam(r, "uid"), 0)
	if uid <= 0 {
		failure(w, core.ErrInvalid)
		return
	}
	user, err := a.Users.Profile(r.Context(), uid)
	if err != nil {
		failure(w, err)
		return
	}
	a.showProfile(w, r, s.ID, user)
}

func (a *API) showProfile(w http.ResponseWriter, r *http.Request, viewer int64, user user.User) {
	allowed, err := a.Users.CanSeePresence(r.Context(), viewer, user.ID)
	if err != nil {
		failure(w, err)
		return
	}
	if allowed {
		user.Online = a.Hub.Online(user.ID)
	}
	success(w, user)
}

func (a *API) renameSelf(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in struct {
		DisplayName string `json:"displayName"`
	}
	if !decode(w, r, &in) {
		return
	}
	user, err := a.Users.RenameSelf(r.Context(), s.ID, in.DisplayName)
	if err != nil {
		failure(w, err)
		return
	}
	user.Online = a.Hub.Online(s.ID)
	success(w, user)
}
