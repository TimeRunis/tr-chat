package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/invitation"
	"github.com/TimeRunis/tr-chat/server/internal/media"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/realtime"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"github.com/go-chi/chi/v5"
)

// API holds already constructed services. Router has no worker lifecycle.
type API struct {
	Accounts      *auth.Service
	Registration  auth.RegistrationMode
	Users         *user.Service
	Groups        *group.Service
	Conversations *conversation.Service
	Invitations   *invitation.Service
	Messages      *message.Service
	Media         *media.Service
	Hub           *realtime.Hub
	Files         *storage.Stores
	Ping          func(context.Context) error
}

func (a *API) Router() http.Handler {
	r := chi.NewRouter()

	r.Use(headers)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) { failure(w, core.ErrNotFound) })
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		problem(w, 405, "METHOD_NOT_ALLOWED", "请求方法不支持")
	})
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if err := a.Ping(ctx); err != nil {
			failure(w, store.ErrBusy)
			return
		}
		success(w, map[string]string{"status": "ok"})
	})
	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/registration", func(w http.ResponseWriter, r *http.Request) {
			success(w, map[string]auth.RegistrationMode{"mode": a.Registration})
		})
		r.Post("/register", a.register)
		r.Post("/session", a.login)
		r.Get("/session", a.auth(func(w http.ResponseWriter, r *http.Request, s auth.Session) {
			s.Online = a.Hub.Online(s.ID)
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
		r.Delete("/conversations/{id}/direct", a.auth(a.deleteDirect))
		r.Get("/conversations/{id}/members", a.auth(a.members))
		r.Post("/conversations/{id}/invitations", a.auth(a.inviteMember))
		r.Post("/conversations/{id}/leave", a.auth(a.leave))
		r.Delete("/conversations/{id}/members/{uid}", a.auth(a.removeMember))
		r.Put("/conversations/{id}/members/{uid}/role", a.auth(a.setRole))
		r.Get("/conversations", a.auth(a.list))
		r.Get("/sync/conversations", a.auth(a.progress))
		r.Get("/conversations/{id}/files", a.auth(a.groupFiles))
		if a.Files != nil {
			r.Get("/stickers", a.auth(a.listStickers))
			r.Post("/stickers", a.auth(a.saveSticker))
			r.Get("/stickers/{id}/content", a.auth(a.stickerContent))
			r.Delete("/stickers/{id}", a.auth(a.deleteSticker))
			r.Post("/stickers/batch-delete", a.auth(a.deleteStickers))
			r.Delete("/users/me/avatar", a.auth(a.deleteAvatar))
			r.Get("/users/{uid}/avatar", a.auth(a.avatar))
			r.Delete("/conversations/{id}/avatar", a.auth(a.deleteGroupAvatar))
			r.Get("/conversations/{id}/avatar", a.auth(a.avatar))
			r.Post("/conversations/{id}/uploads", a.auth(a.beginFile))
			r.Put("/conversations/{id}/uploads/{upload}/content/{ticket}", a.auth(a.putFile))
			r.Post("/conversations/{id}/uploads/{upload}/complete", a.auth(a.completeFile))
			for _, base := range []string{"/users/me/avatar", "/conversations/{id}/avatar"} {
				r.Post(base+"/uploads", a.auth(a.beginAvatar))
				r.Put(base+"/uploads/{upload}/content/{ticket}", a.auth(a.putAvatar))
				r.Post(base+"/uploads/{upload}/complete", a.auth(a.completeAvatar))
			}
			r.Get("/conversations/{id}/uploads/{upload}", a.auth(a.uploadStatus))
			r.Get("/files/{file}/content", a.auth(a.download))
			r.Get("/files/{file}/thumbnail", a.auth(a.thumbnail))
			r.Post("/conversations/{id}/messages/forward", a.auth(a.forwardFile))
		}
		r.Get("/conversations/{id}/messages", a.auth(a.history))
		r.Post("/conversations/{id}/messages", a.auth(a.send))
		r.Get("/conversations/{id}/messages/changes", a.auth(a.messageChanges))
		r.Patch("/conversations/{id}/messages/{message}", a.auth(a.editMessage))
		r.Post("/conversations/{id}/messages/{message}/recall", a.auth(a.recallMessage))
		r.Put("/conversations/{id}/read", a.auth(a.read))
	})
	r.Get("/ws/v1", a.auth(a.connect))

	return r
}
