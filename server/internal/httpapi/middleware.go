package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strings"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/google/uuid"
)

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := uuid.NewString()
		w.Header().Set("X-Request-ID", id)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		defer func() {
			if recover() != nil {
				slog.Error("handler panic", "requestId", id)
				problem(w, 500, "INTERNAL_ERROR", "服务内部错误")
			}
		}()
		// Browsers must use the public HTTPS origin. A TLS proxy must preserve Host.
		if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, "https://"+r.Host) {
			problem(w, 403, "ORIGIN_REJECTED", "来源不允许")
			return
		}
		next.ServeHTTP(w, r)
	})
}

const cookieName = "__Host-trchat"

func csrf(token string) string {
	b := sha256.Sum256([]byte("csrf:" + token))
	return hex.EncodeToString(b[:])
}

func credentials(r *http.Request) (token string, cookie bool) {
	if auth := r.Header.Get("Authorization"); auth != "" {
		scheme, value, _ := strings.Cut(auth, " ")
		if strings.EqualFold(scheme, "Bearer") {
			return value, false
		}
		return "", false
	}
	if c, err := r.Cookie(cookieName); err == nil {
		return c.Value, true
	}
	return "", false
}

func (a *API) auth(fn func(http.ResponseWriter, *http.Request, auth.Session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, cookie := credentials(r)
		s, err := a.Accounts.Authenticate(r.Context(), token)
		if err != nil {
			failure(w, err)
			return
		}
		if cookie {
			s.CSRF = csrf(token)
			if r.Method != http.MethodGet && subtle.ConstantTimeCompare([]byte(s.CSRF), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
				problem(w, 403, "CSRF_INVALID", "请求校验失败")
				return
			}
		}
		fn(w, r, s)
	}
}
