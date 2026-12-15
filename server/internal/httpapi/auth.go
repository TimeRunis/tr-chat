package httpapi

import (
	"net/http"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/core"
)

func (a *API) register(w http.ResponseWriter, r *http.Request) {
	if a.Registration == auth.RegistrationClosed {
		failure(w, auth.ErrRegistrationClosed)
		return
	}
	var in auth.Registration
	if !decode(w, r, &in) {
		return
	}
	user, err := a.Accounts.Register(r.Context(), a.Registration, in)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, user)
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Account, Password string
		auth.Device
	}
	if !decode(w, r, &in) {
		return
	}
	cookie := r.Header.Get("Origin") != "" || r.Header.Get("X-Session-Mode") == "cookie" || in.Type == "web"
	if cookie {
		if in.Type != "" && in.Type != "web" {
			failure(w, core.ErrInvalid)
			return
		}
		in.Type = "web"
	}
	s, err := a.Accounts.Login(r.Context(), in.Account, in.Password, in.Device)
	if err != nil {
		failure(w, err)
		return
	}
	if s.ReplacedID != 0 {
		a.Hub.Disconnect(s.ReplacedID)
	}
	s.Online = a.Hub.Online(s.ID)
	if cookie {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.Token, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, Expires: s.ExpiresAt})
		s.CSRF = csrf(s.Token)
		s.Token = ""
	}
	success(w, s)
}

func (a *API) logout(w http.ResponseWriter, r *http.Request, s auth.Session) {
	if err := a.Accounts.Logout(r.Context(), s.DeviceID); err != nil {
		failure(w, err)
		return
	}
	a.Hub.Disconnect(s.DeviceID)
	if s.CSRF != "" {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	}
	success(w, struct{}{})
}
