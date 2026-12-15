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
		if err != nil {
			avatarFailure(w, err)
			return
		}
		user.Online = a.hub.online(s.ID)
		success(w, user)
	})
}

func avatarFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrAvatarFormat):
		problem(w, 415, "FILE_TYPE_REJECTED", "头像需要有效的 JPEG、PNG 或静态 WebP 图片")
	case errors.Is(err, storage.ErrAvatarSize):
		problem(w, 413, "FILE_TOO_LARGE", "头像文件或像素数过大")
	default:
		failure(w, err)
	}
}

func (a *API) uploadGroupAvatar(w http.ResponseWriter, r *http.Request, s chat.Session) {
	cid := number(chi.URLParam(r, "id"), 0)
	if cid < 1 {
		failure(w, chat.ErrInvalid)
		return
	}
	a.transfer(w, r, func(ctx context.Context) {
		header, file := multipartFile(w, r, a.files.Avatars.MaxBytes, "membershipId")
		if file == nil {
			return
		}
		defer file.Close()
		group, err := a.service.UploadGroupAvatar(ctx, a.files, s, cid, r.MultipartForm.Value["membershipId"][0], file, header.Size)
		if err != nil {
			avatarFailure(w, err)
			return
		}
		success(w, group)
	})
}

func (a *API) deleteGroupAvatar(w http.ResponseWriter, r *http.Request, s chat.Session) {
	group, err := a.service.DeleteGroupAvatar(r.Context(), s, number(chi.URLParam(r, "id"), 0), r.URL.Query().Get("membershipId"))
	if err != nil {
		failure(w, err)
		return
	}
	success(w, group)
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

func (a *API) avatar(w http.ResponseWriter, r *http.Request, s chat.Session) {
	group := chi.URLParam(r, "id") != ""
	id := number(chi.URLParam(r, "uid"), 0)
	if group {
		id = number(chi.URLParam(r, "id"), 0)
	}
	q := r.URL.Query()
	version := number(q.Get("v"), 0)
	if id < 1 || q.Has("v") && (version < 1 || len(q["v"]) != 1) {
		failure(w, chat.ErrInvalid)
		return
	}
	a.transfer(w, r, func(ctx context.Context) {
		var body io.ReadCloser
		var size int64
		var err error
		if group {
			body, size, err = a.service.GroupAvatar(ctx, a.files, s.ID, id, version)
		} else {
			body, size, err = a.service.Avatar(ctx, a.files, id, version)
		}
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
