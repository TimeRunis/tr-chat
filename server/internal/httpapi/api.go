package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/chat"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type API struct {
	http.Handler
	service      *chat.Service
	registration chat.RegistrationMode
	hub          *hub
	stop         context.CancelFunc
	workers      sync.WaitGroup
	files        *storage.Stores
}

func New(db *store.DB, mode chat.RegistrationMode) *API {
	return WithFiles(db, mode, nil)
}
func WithFiles(db *store.DB, mode chat.RegistrationMode, files *storage.Stores) *API {
	if !mode.Valid() {
		mode = chat.RegistrationClosed
	}
	ctx, cancel := context.WithCancel(context.Background())
	service := chat.New(db)
	a := &API{service: service, registration: mode, hub: newHub(service), stop: cancel, files: files}
	r := chi.NewRouter()
	a.Handler = r
	r.Use(headers)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) { failure(w, chat.ErrNotFound) })
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		problem(w, 405, "METHOD_NOT_ALLOWED", "请求方法不支持")
	})
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			failure(w, store.ErrBusy)
			return
		}
		success(w, map[string]string{"status": "ok"})
	})
	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/registration", func(w http.ResponseWriter, r *http.Request) {
			success(w, map[string]chat.RegistrationMode{"mode": a.registration})
		})
		r.Post("/register", a.register)
		r.Post("/session", a.login)
		r.Get("/session", a.auth(func(w http.ResponseWriter, r *http.Request, s chat.Session) {
			s.Online = a.hub.online(s.ID)
			success(w, s)
		}))
		r.Delete("/session", a.auth(a.logout))
		r.Patch("/users/me", a.auth(a.renameSelf))
		r.Get("/invitations", a.auth(a.invitations))
		r.Put("/invitations/{invitation}", a.auth(a.decideInvitation))
		r.Get("/users", a.auth(a.lookup))
		r.Get("/users/{uid}", a.auth(a.profile))
		r.Post("/conversations", a.auth(a.createConversation))
		r.Get("/groups/{id}", a.auth(a.findGroup))
		r.Post("/groups/{id}/join", a.auth(a.joinGroup))
		r.Get("/join-requests", a.auth(a.myJoins))
		r.Put("/conversations/{id}/join-policy", a.auth(a.setJoinPolicy))
		r.Get("/conversations/{id}/join-requests", a.auth(a.pendingJoins))
		r.Put("/conversations/{id}/join-requests/{request}", a.auth(a.reviewJoin))
		r.Patch("/conversations/{id}", a.auth(a.renameGroup))
		r.Put("/conversations/{id}/history-policy", a.auth(a.setHistoryPolicy))
		r.Delete("/conversations/{id}", a.auth(a.dissolveGroup))
		r.Get("/conversations/{id}/members", a.auth(a.members))
		r.Post("/conversations/{id}/invitations", a.auth(a.inviteMember))
		r.Post("/conversations/{id}/leave", a.auth(a.leave))
		r.Delete("/conversations/{id}/members/{uid}", a.auth(a.removeMember))
		r.Put("/conversations/{id}/members/{uid}/role", a.auth(a.setRole))
		r.Get("/conversations", a.auth(a.list))
		r.Get("/sync/conversations", a.auth(a.progress))
		r.Get("/conversations/{id}/files", a.auth(a.groupFiles))
		if files != nil {
			r.Put("/users/me/avatar", a.auth(a.uploadAvatar))
			r.Delete("/users/me/avatar", a.auth(a.deleteAvatar))
			r.Get("/users/{uid}/avatar", a.auth(a.avatar))
			r.Put("/conversations/{id}/avatar", a.auth(a.uploadGroupAvatar))
			r.Delete("/conversations/{id}/avatar", a.auth(a.deleteGroupAvatar))
			r.Get("/conversations/{id}/avatar", a.auth(a.avatar))
			r.Post("/conversations/{id}/files", a.auth(a.upload))
			r.Get("/conversations/{id}/uploads/{upload}", a.auth(a.uploadStatus))
			r.Get("/files/{file}/content", a.auth(a.download))
			r.Get("/files/{file}/thumbnail", a.auth(a.thumbnail))
		}
		r.Get("/conversations/{id}/messages", a.auth(a.history))
		r.Post("/conversations/{id}/messages", a.auth(a.send))
		r.Put("/conversations/{id}/read", a.auth(a.read))
	})
	r.Get("/ws/v1", a.auth(a.connect))
	a.workers.Go(func() { a.service.Dispatch(ctx, a.hub.notify) })
	if files != nil {
		a.workers.Go(func() { a.service.CleanFiles(ctx, files) })
	}
	return a
}

func (a *API) Close() {
	a.stop()
	a.hub.shutdown()
	a.workers.Wait()
}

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

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func success(w http.ResponseWriter, v any) {
	respond(w, 200, map[string]any{"data": v, "requestId": w.Header().Get("X-Request-ID")})
}
func problem(w http.ResponseWriter, status int, code, msg string) {
	respond(w, status, map[string]string{"code": code, "message": msg, "requestId": w.Header().Get("X-Request-ID")})
}
func failure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, chat.ErrInvalid):
		problem(w, 400, "INVALID_REQUEST", "参数不正确")
	case errors.Is(err, chat.ErrRegistrationClosed):
		problem(w, 403, "REGISTRATION_CLOSED", "当前未开放注册")
	case errors.Is(err, chat.ErrInviteRequired):
		problem(w, 400, "INVITE_REQUIRED", "请输入邀请码")
	case errors.Is(err, chat.ErrInviteDigest):
		problem(w, 400, "INVITE_FORMAT", "请填写创建时 CODE= 后的 26 位邀请码，不能使用 64 位摘要")
	case errors.Is(err, chat.ErrInvalidInvite):
		problem(w, 403, "INVITE_INVALID", "邀请码无效或已失效")
	case errors.Is(err, chat.ErrDuplicate):
		problem(w, 409, "ACCOUNT_EXISTS", "账号已被使用")
	case errors.Is(err, chat.ErrLogin):
		problem(w, 401, "INVALID_CREDENTIALS", "账号或密码错误")
	case errors.Is(err, chat.ErrExpired):
		problem(w, 401, "SESSION_EXPIRED", "请重新登录")
	case errors.Is(err, chat.ErrMember):
		problem(w, 403, "MEMBERSHIP_INVALID", "会话成员身份无效")
	case errors.Is(err, chat.ErrForbidden):
		problem(w, 403, "GROUP_FORBIDDEN", "没有该群管理权限")
	case errors.Is(err, chat.ErrNotFound):
		problem(w, 404, "NOT_FOUND", "资源不可见")
	case errors.Is(err, chat.ErrQuota):
		problem(w, 413, "FILE_QUOTA", "附件总量超出用户配额")
	case errors.Is(err, chat.ErrStorage):
		problem(w, 503, "STORAGE_UNAVAILABLE", "附件存储暂时不可用")
	case errors.Is(err, chat.ErrFile):
		problem(w, 409, "FILE_STATE_CONFLICT", "文件不可绑定、已过期或已使用")
	case errors.Is(err, chat.ErrAlreadyMember):
		problem(w, 409, "ALREADY_MEMBER", "该用户已在群内")
	case errors.Is(err, chat.ErrJoinPending):
		problem(w, 409, "JOIN_REQUEST_PENDING", "已有待审批的入群申请")
	case errors.Is(err, chat.ErrJoinClosed):
		problem(w, 409, "JOIN_REQUEST_CLOSED", "入群申请已处理或已失效")
	case errors.Is(err, chat.ErrInvitation):
		problem(w, 409, "INVITATION_CLOSED", "会话邀请已处理或已失效")
	case errors.Is(err, chat.ErrConflict):
		problem(w, 409, "IDEMPOTENCY_CONFLICT", "请求编号已用于其他内容")
	case errors.Is(err, store.ErrBusy), errors.Is(err, context.DeadlineExceeded):
		w.Header().Set("Retry-After", "1")
		problem(w, 503, "SERVICE_BUSY", "请稍后重试")
	default:
		slog.Error("request failed", "requestId", w.Header().Get("X-Request-ID"), "error", err)
		problem(w, 500, "INTERNAL_ERROR", "服务内部错误")
	}
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	d.DisallowUnknownFields()
	if media != "application/json" || d.Decode(dst) != nil || d.Decode(&struct{}{}) != io.EOF {
		failure(w, chat.ErrInvalid)
		return false
	}
	return true
}

const cookieName = "__Host-trchat"

func csrf(token string) string {
	b := sha256.Sum256([]byte("csrf:" + token))
	return hex.EncodeToString(b[:])
}

func (a *API) register(w http.ResponseWriter, r *http.Request) {
	if a.registration == chat.RegistrationClosed {
		failure(w, chat.ErrRegistrationClosed)
		return
	}
	var in chat.Registration
	if !decode(w, r, &in) {
		return
	}
	user, err := a.service.Register(r.Context(), a.registration, in)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, user)
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Account, Password string
		chat.Device
	}
	if !decode(w, r, &in) {
		return
	}
	cookie := r.Header.Get("Origin") != "" || r.Header.Get("X-Session-Mode") == "cookie" || in.Type == "web"
	if cookie {
		if in.Type != "" && in.Type != "web" {
			failure(w, chat.ErrInvalid)
			return
		}
		in.Type = "web"
	}
	s, err := a.service.Login(r.Context(), in.Account, in.Password, in.Device)
	if err != nil {
		failure(w, err)
		return
	}
	if s.ReplacedID != 0 {
		a.hub.disconnect(s.ReplacedID)
	}
	s.Online = a.hub.online(s.ID)
	if cookie {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.Token, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, Expires: s.ExpiresAt})
		s.CSRF = csrf(s.Token)
		s.Token = ""
	}
	success(w, s)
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

func (a *API) auth(fn func(http.ResponseWriter, *http.Request, chat.Session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, cookie := credentials(r)
		s, err := a.service.Authenticate(r.Context(), token)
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

func (a *API) logout(w http.ResponseWriter, r *http.Request, s chat.Session) {
	if err := a.service.Logout(r.Context(), s.DeviceID); err != nil {
		failure(w, err)
		return
	}
	a.hub.disconnect(s.DeviceID)
	if s.CSRF != "" {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	}
	success(w, struct{}{})
}

func (a *API) lookup(w http.ResponseWriter, r *http.Request, s chat.Session) {
	u, err := a.service.Lookup(r.Context(), r.URL.Query().Get("account"))
	if err != nil {
		failure(w, err)
		return
	}
	a.showProfile(w, r, s.ID, u)
}

func (a *API) profile(w http.ResponseWriter, r *http.Request, s chat.Session) {
	uid := number(chi.URLParam(r, "uid"), 0)
	if uid <= 0 {
		failure(w, chat.ErrInvalid)
		return
	}
	user, err := a.service.Profile(r.Context(), uid)
	if err != nil {
		failure(w, err)
		return
	}
	a.showProfile(w, r, s.ID, user)
}

func (a *API) showProfile(w http.ResponseWriter, r *http.Request, viewer int64, user chat.User) {
	allowed, err := a.service.CanSeePresence(r.Context(), viewer, user.ID)
	if err != nil {
		failure(w, err)
		return
	}
	if allowed {
		user.Online = a.hub.online(user.ID)
	}
	success(w, user)
}

func (a *API) createConversation(w http.ResponseWriter, r *http.Request, s chat.Session) {
	var in struct {
		Kind          string              `json:"kind"`
		PeerID        int64               `json:"peerId,string"`
		ClientID      string              `json:"clientRequestId"`
		Title         string              `json:"title"`
		MemberIDs     []string            `json:"memberIds"`
		HistoryPolicy *chat.HistoryPolicy `json:"historyPolicy"`
		JoinPolicy    string              `json:"joinPolicy"`
	}
	if !decode(w, r, &in) {
		return
	}
	var item chat.Summary
	var err error
	switch {
	case in.Kind == "direct" && in.Title == "" && in.MemberIDs == nil && in.HistoryPolicy == nil && in.JoinPolicy == "":
		var request *chat.Invitation
		item, request, err = a.service.Direct(r.Context(), s.ID, in.PeerID, in.ClientID)
		if err == nil && request != nil {
			success(w, request)
			return
		}
	case in.Kind == "group" && in.PeerID == 0:
		ids := make([]int64, len(in.MemberIDs))
		for i, id := range in.MemberIDs {
			ids[i] = number(id, 0)
		}
		item, err = a.service.CreateGroup(r.Context(), s.ID, in.ClientID, in.Title, ids, in.HistoryPolicy, in.JoinPolicy)
	default:
		failure(w, chat.ErrInvalid)
		return
	}
	if err != nil {
		failure(w, err)
		return
	}
	if item.Peer != nil {
		item.Peer.Online = a.hub.online(item.Peer.ID)
	}
	success(w, item)
}

func number(v string, fallback int64) int64 {
	if v == "" {
		return fallback
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || strconv.FormatInt(n, 10) != v {
		return -1
	}
	return n
}

func (a *API) list(w http.ResponseWriter, r *http.Request, s chat.Session) {
	q := r.URL.Query()
	limit := number(q.Get("limit"), 30)
	stamp, id := int64(math.MaxInt64), int64(math.MaxInt64)
	if c := q.Get("cursor"); c != "" {
		x, y, _ := strings.Cut(c, ".")
		stamp, id = number(x, -1), number(y, -1)
	}
	if limit < 1 || limit > 100 || stamp < 0 || id <= 0 || q.Has("ids") && q.Has("cursor") {
		failure(w, chat.ErrInvalid)
		return
	}
	var ids []int64
	if q.Has("ids") {
		for v := range strings.SplitSeq(q.Get("ids"), ",") {
			target := number(v, 0)
			if target <= 0 || len(ids) >= 100 {
				failure(w, chat.ErrInvalid)
				return
			}
			ids = append(ids, target)
		}
		limit = int64(len(ids))
	}
	page, err := a.service.List(r.Context(), s.ID, ids, stamp, id, limit)
	if err != nil {
		failure(w, err)
		return
	}
	for _, item := range page.Items {
		if item.Peer != nil {
			item.Peer.Online = a.hub.online(item.Peer.ID)
		}
	}
	success(w, page)
}

func (a *API) progress(w http.ResponseWriter, r *http.Request, s chat.Session) {
	q := r.URL.Query()
	limit, cursor := number(q.Get("limit"), 30), number(q.Get("cursor"), 0)
	if limit < 1 || limit > 100 || cursor < 0 {
		failure(w, chat.ErrInvalid)
		return
	}
	page, err := a.service.Sync(r.Context(), s.ID, cursor, limit)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}

func (a *API) send(w http.ResponseWriter, r *http.Request, s chat.Session) {
	cid := number(chi.URLParam(r, "id"), 0)
	if cid <= 0 {
		failure(w, chat.ErrInvalid)
		return
	}
	var req chat.MessageRequest
	if !decode(w, r, &req) {
		return
	}
	m, err := a.service.Send(r.Context(), s.ID, cid, req)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, m)
}

func (a *API) history(w http.ResponseWriter, r *http.Request, s chat.Session) {
	cid := number(chi.URLParam(r, "id"), 0)
	q := r.URL.Query()
	before, after, limit := number(q.Get("beforeSeq"), 0), number(q.Get("afterSeq"), -1), number(q.Get("limit"), 30)
	if cid <= 0 || q.Has("beforeSeq") && before <= 0 || q.Has("afterSeq") && after < 0 {
		failure(w, chat.ErrInvalid)
		return
	}
	page, err := a.service.History(r.Context(), s.ID, cid, before, after, limit)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}

func (a *API) read(w http.ResponseWriter, r *http.Request, s chat.Session) {
	cid := number(chi.URLParam(r, "id"), 0)
	var req struct {
		Membership string `json:"membershipId"`
		ReadSeq    *int64 `json:"readSeq,string"`
	}
	if !decode(w, r, &req) {
		return
	}
	if cid <= 0 || req.ReadSeq == nil {
		failure(w, chat.ErrInvalid)
		return
	}
	out, err := a.service.MarkRead(r.Context(), s.ID, cid, req.Membership, *req.ReadSeq)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, out)
}
