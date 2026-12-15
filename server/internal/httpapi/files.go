package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/media"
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

func (a *API) upload(w http.ResponseWriter, r *http.Request, s auth.Session) {
	cid := pathID(r)
	if err := a.Media.CanUpload(r.Context(), s.ID, cid); err != nil {
		failure(w, err)
		return
	}
	a.transfer(w, r, func(ctx context.Context) {
		header, file := multipartFile(w, r, a.Files.MaxBytes, "clientUploadId", "membershipId")
		if file == nil {
			return
		}
		defer file.Close()
		form := r.MultipartForm
		var buf [512]byte
		n, err := file.ReadAt(buf[:], 0)
		if err != nil && err != io.EOF {
			failure(w, media.ErrStorage)
			return
		}
		hash := sha256.New()
		if _, err := io.Copy(hash, file); err != nil {
			failure(w, media.ErrStorage)
			return
		}
		mediaType := http.DetectContentType(buf[:n])
		if n >= 12 && bytes.Equal(buf[4:12], []byte("ftypqt  ")) {
			mediaType = "video/quicktime"
		}
		in := media.IncomingFile{ClientID: form.Value["clientUploadId"][0], Membership: form.Value["membershipId"][0],
			Name: header.Filename, MediaType: mediaType, Size: header.Size, Source: file, Checksum: hex.EncodeToString(hash.Sum(nil))}
		u, err := a.Media.Upload(ctx, s.ID, cid, in)
		uploadResponse(w, u, err)
	})
}

// net/http removes multipart temporary files after the handler returns.
func multipartFile(w http.ResponseWriter, r *http.Request, maxBytes int64, fields ...string) (*multipart.FileHeader, multipart.File) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes+(128<<10))
	if err := r.ParseMultipartForm(64 << 10); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) || errors.Is(err, multipart.ErrMessageTooLarge) {
			problem(w, 413, "FILE_TOO_LARGE", "文件或表单过大")
		} else {
			failure(w, core.ErrInvalid)
		}
		return nil, nil
	}
	form := r.MultipartForm
	if len(form.Value) != len(fields) || len(form.File) != 1 || len(form.File["file"]) != 1 {
		failure(w, core.ErrInvalid)
		return nil, nil
	}
	for _, field := range fields {
		if len(form.Value[field]) != 1 {
			failure(w, core.ErrInvalid)
			return nil, nil
		}
	}
	header := form.File["file"][0]
	if header.Size > maxBytes {
		problem(w, 413, "FILE_TOO_LARGE", "文件过大")
		return nil, nil
	}
	if header.Size == 0 {
		failure(w, core.ErrInvalid)
		return nil, nil
	}
	file, err := header.Open()
	if err != nil {
		failure(w, media.ErrStorage)
		return nil, nil
	}
	return header, file
}

func (a *API) uploadStatus(w http.ResponseWriter, r *http.Request, s auth.Session) {
	u, err := a.Media.UploadStatus(r.Context(), s.ID, pathID(r), chi.URLParam(r, "upload"), r.URL.Query().Get("membershipId"))
	uploadResponse(w, u, err)
}

func (a *API) download(w http.ResponseWriter, r *http.Request, s auth.Session) {
	id := number(chi.URLParam(r, "file"), 0)
	if id <= 0 {
		failure(w, core.ErrInvalid)
		return
	}
	a.transfer(w, r, func(ctx context.Context) {
		file, body, err := a.Media.Download(ctx, s.ID, id)
		if err != nil {
			failure(w, err)
			return
		}
		defer body.Close()
		w.Header().Set("Content-Type", file.MediaType)
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Name}))
		w.Header().Set("Content-Length", strconv.FormatInt(file.Size, 10))
		w.Header().Set("Content-Security-Policy", "sandbox")
		w.WriteHeader(200)
		_, _ = io.CopyN(w, body, file.Size)
	})
}

func (a *API) thumbnail(w http.ResponseWriter, r *http.Request, s auth.Session) {
	id := number(chi.URLParam(r, "file"), 0)
	if id <= 0 {
		failure(w, core.ErrInvalid)
		return
	}
	a.transfer(w, r, func(ctx context.Context) {
		data, err := a.Media.Thumbnail(ctx, s.ID, id)
		if err != nil {
			failure(w, err)
			return
		}
		w.Header().Set("Content-Type", http.DetectContentType(data))
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Header().Set("Content-Disposition", "inline")
		w.Header().Set("Content-Security-Policy", "sandbox")
		_, _ = w.Write(data)
	})
}
