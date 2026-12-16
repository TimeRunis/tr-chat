package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/media"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/go-chi/chi/v5"
)

func avatarFailure(w http.ResponseWriter, stage string, err error) {
	// Only local labels are safe here. Upstream errors may contain signed URLs.
	var reason string
	switch {
	case errors.Is(err, media.ErrAvatarHeaderRead):
		reason = "header_unavailable"
	case errors.Is(err, media.ErrStorage):
		reason = "storage_unavailable"
	case errors.Is(err, storage.ErrPending):
		reason = "upload_pending"
	}
	if reason != "" {
		slog.Warn("头像上传未完成", "requestId", w.Header().Get("X-Request-ID"), "stage", stage, "reason", reason)
	}

	switch {
	case errors.Is(err, storage.ErrAvatarFormat):
		problem(w, 415, "FILE_TYPE_REJECTED", "头像需要有效的 JPEG、PNG 或静态 WebP 图片")
	case errors.Is(err, storage.ErrAvatarDimensions):
		problem(w, 422, "AVATAR_DIMENSIONS_INVALID", "头像尺寸必须为 512×512 像素")
	case errors.Is(err, storage.ErrAvatarSize):
		problem(w, 413, "FILE_TOO_LARGE", "头像文件过大")
	default:
		failure(w, err)
	}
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
		var content media.Content
		var err error
		if group {
			content, err = a.Media.GroupAvatar(ctx, s.ID, id, version)
		} else {
			content, err = a.Media.Avatar(ctx, id, version)
		}
		writeContent(w, content, err)
	})
}
