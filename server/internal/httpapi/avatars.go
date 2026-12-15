package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/go-chi/chi/v5"
)

func (a *API) uploadAvatar(w http.ResponseWriter, r *http.Request, s auth.Session) {
	a.transfer(w, r, func(ctx context.Context) {
		header, file := multipartFile(w, r, a.Files.Avatars.MaxBytes)
		if file == nil {
			return
		}
		defer file.Close()
		user, err := a.Media.UploadAvatar(ctx, s, file, header.Size)
		if err != nil {
			avatarFailure(w, err)
			return
		}
		user.Online = a.Hub.Online(s.ID)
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

func (a *API) uploadGroupAvatar(w http.ResponseWriter, r *http.Request, s auth.Session) {
	cid := pathID(r)
	if cid < 1 {
		failure(w, core.ErrInvalid)
		return
	}
	a.transfer(w, r, func(ctx context.Context) {
		header, file := multipartFile(w, r, a.Files.Avatars.MaxBytes, "membershipId")
		if file == nil {
			return
		}
		defer file.Close()
		group, err := a.Media.UploadGroupAvatar(ctx, s, cid, r.MultipartForm.Value["membershipId"][0], file, header.Size)
		if err != nil {
			avatarFailure(w, err)
			return
		}
		success(w, group)
	})
}

func (a *API) deleteGroupAvatar(w http.ResponseWriter, r *http.Request, s auth.Session) {
	group, err := a.Media.DeleteGroupAvatar(r.Context(), s, pathID(r), r.URL.Query().Get("membershipId"))
	if err != nil {
		failure(w, err)
		return
	}
	success(w, group)
}

func (a *API) deleteAvatar(w http.ResponseWriter, r *http.Request, s auth.Session) {
	user, err := a.Media.DeleteAvatar(r.Context(), s)
	if err != nil {
		failure(w, err)
		return
	}
	user.Online = a.Hub.Online(s.ID)
	success(w, user)
}

func (a *API) avatar(w http.ResponseWriter, r *http.Request, s auth.Session) {
	group := chi.URLParam(r, "id") != ""
	id := number(chi.URLParam(r, "uid"), 0)
	if group {
		id = pathID(r)
	}
	q := r.URL.Query()
	version := number(q.Get("v"), 0)
	if id < 1 || q.Has("v") && (version < 1 || len(q["v"]) != 1) {
		failure(w, core.ErrInvalid)
		return
	}
	a.transfer(w, r, func(ctx context.Context) {
		var body io.ReadCloser
		var size int64
		var err error
		if group {
			body, size, err = a.Media.GroupAvatar(ctx, s.ID, id, version)
		} else {
			body, size, err = a.Media.Avatar(ctx, id, version)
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
