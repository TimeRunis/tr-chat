package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/TimeRunis/tr-chat/server/internal/chat"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/go-chi/chi/v5"
)

func (a *API) uploadAvatar(w http.ResponseWriter, r *http.Request, s chat.Session) {
	a.transfer(w, r, func(ctx context.Context) {
		header, file := multipartFile(w, r, a.files.Avatars.MaxBytes)
		if file == nil {
			return
		}
		defer file.Close()
		user, err := a.service.UploadAvatar(ctx, a.files, s, file, header.Size)
		switch {
		case errors.Is(err, storage.ErrAvatarFormat):
			problem(w, 415, "FILE_TYPE_REJECTED", "头像需要有效的 JPEG、PNG 或静态 WebP 图片")
		case errors.Is(err, storage.ErrAvatarSize):
			problem(w, 413, "FILE_TOO_LARGE", "头像文件或像素数过大")
		case err != nil:
			failure(w, err)
		default:
			user.Online = a.hub.online(s.ID)
			success(w, user)
		}
	})
}

func (a *API) deleteAvatar(w http.ResponseWriter, r *http.Request, s chat.Session) {
	user, err := a.service.DeleteAvatar(r.Context(), s)
	if err != nil {
		failure(w, err)
		return
	}
	user.Online = a.hub.online(s.ID)
	success(w, user)
}

func (a *API) avatar(w http.ResponseWriter, r *http.Request, _ chat.Session) {
	uid := number(chi.URLParam(r, "uid"), 0)
	q := r.URL.Query()
	version := number(q.Get("v"), 0)
	if uid < 1 || q.Has("v") && (version < 1 || len(q["v"]) != 1) {
		failure(w, chat.ErrInvalid)
		return
	}
	a.transfer(w, r, func(ctx context.Context) {
		body, size, err := a.service.Avatar(ctx, a.files, uid, version)
		if err != nil {
			failure(w, err)
			return
		}
		defer body.Close()
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("Content-Disposition", "inline")
		w.Header().Set("Content-Security-Policy", "sandbox")
		_, _ = io.CopyN(w, body, size)
	})
}
