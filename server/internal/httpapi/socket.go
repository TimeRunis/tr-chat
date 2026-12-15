package httpapi

import (
	"net/http"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
)

func (a *API) connect(w http.ResponseWriter, r *http.Request, s auth.Session) {
	token, cookie := credentials(r)
	if cookie && r.Header.Get("Origin") == "" {
		problem(w, 403, "ORIGIN_REJECTED", "缺少浏览器来源")
		return
	}

	a.Hub.Connect(w, r, s, token, a.Accounts)
}
