package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/media"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/go-chi/chi/v5"
)

func (a *API) groupFiles(w http.ResponseWriter, r *http.Request, s auth.Session) {
	cid := pathID(r)
	q := r.URL.Query()
	cursor, limit := number(q.Get("cursor"), 0), pageSize(q)
	if q.Has("cursor") && cursor <= 0 {
		failure(w, core.ErrInvalid)
		return
	}
	page, err := a.Media.GroupFiles(r.Context(), s.ID, cid, q.Get("category"), cursor, limit)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}

func (a *API) transfer(w http.ResponseWriter, r *http.Request, fn func(context.Context)) {
	if !a.Files.Acquire() {
		failure(w, store.ErrBusy)
		return
	}
	defer a.Files.Release()
	ctx, cancel := context.WithTimeout(r.Context(), a.Files.Timeout)
	defer cancel()
	control := http.NewResponseController(w)
	until := time.Now().Add(a.Files.Timeout)
	_ = control.SetReadDeadline(until)
	_ = control.SetWriteDeadline(until)
	fn(ctx)
}

func uploadResponse(w http.ResponseWriter, u media.Upload, err error) {
	if err != nil {
		failure(w, err)
		return
	}
	if u.State == "uploading" {
		w.Header().Set("Retry-After", "2")
		respond(w, 202, map[string]any{"data": u, "requestId": w.Header().Get("X-Request-ID")})
		return
	}
	success(w, u)
}

func (a *API) uploadStatus(w http.ResponseWriter, r *http.Request, s auth.Session) {
	u, err := a.Media.UploadStatus(r.Context(), s.ID, pathID(r), chi.URLParam(r, "upload"), r.URL.Query().Get("membershipId"))
	uploadResponse(w, u, err)
}

func (a *API) download(w http.ResponseWriter, r *http.Request, s auth.Session) {
	a.fileContent(w, r, s, false)
}

func (a *API) thumbnail(w http.ResponseWriter, r *http.Request, s auth.Session) {
	a.fileContent(w, r, s, true)
}

func (a *API) fileContent(w http.ResponseWriter, r *http.Request, s auth.Session, thumbnail bool) {
	id := number(chi.URLParam(r, "file"), 0)
	if id <= 0 {
		failure(w, core.ErrInvalid)
		return
	}
	a.transfer(w, r, func(ctx context.Context) {
		var selectRange media.SelectRange
		etag := fmt.Sprintf(`"file-%d"`, id)
		if value := strings.Join(r.Header.Values("Range"), ","); !thumbnail && value != "" && (r.Header.Get("If-Range") == "" || r.Header.Get("If-Range") == etag) {
			selectRange = func(size int64) (int64, int64, bool) { return byteRange(value, size) }
		}
		content, err := a.Media.Download(ctx, s.ID, id, thumbnail, selectRange)
		if detail, ok := errors.AsType[*storage.LinkError](err); ok {
			slog.Warn("SharePoint 获取附件直连地址失败", "requestId", w.Header().Get("X-Request-ID"),
				"fileId", id, "stage", detail.Stage, "upstreamStatus", detail.Status, "reason", detail.Reason)
		}
		if errors.Is(err, media.ErrRange) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", content.Size))
			problem(w, 416, "RANGE_NOT_SATISFIABLE", "请求的文件区间无效")
			return
		}
		if err == nil && content.URL == "" && !thumbnail {
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", etag)
		}
		writeContent(w, content, err)
	})
}

func writeContent(w http.ResponseWriter, content media.Content, err error) {
	if err != nil {
		failure(w, err)
		return
	}
	if content.URL != "" {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Location", content.URL)
		w.WriteHeader(http.StatusFound)
		return
	}
	defer content.Body.Close()
	disposition := "inline"
	if content.Name != "" {
		disposition = mime.FormatMediaType("attachment", map[string]string{"filename": content.Name})
	}
	w.Header().Set("Content-Type", content.MediaType)
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Length", strconv.FormatInt(content.Size, 10))
	w.Header().Set("Content-Security-Policy", "sandbox")
	if content.Range != "" {
		w.Header().Set("Content-Range", content.Range)
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	_, _ = io.CopyN(w, content.Body, content.Size)
}

// Only single byte ranges are supported. An open end and a suffix are valid.
func byteRange(value string, size int64) (int64, int64, bool) {
	raw, ok := strings.CutPrefix(value, "bytes=")
	left, right, sep := strings.Cut(raw, "-")
	if !ok || !sep || size <= 0 {
		return 0, 0, false
	}
	if left == "" {
		length := min(number(right, -1), size)
		return size - length, length, length > 0
	}
	start := number(left, -1)
	end := min(number(right, size-1), size-1)
	return start, end - start + 1, start >= 0 && end >= start
}
