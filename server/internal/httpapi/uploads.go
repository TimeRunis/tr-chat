package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/media"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/user"
	"github.com/go-chi/chi/v5"
)

type uploadAddress struct {
	Mode        string    `json:"transferMode"`
	URL         string    `json:"uploadUrl,omitempty"`
	CompleteURL string    `json:"completeUrl"`
	Method      string    `json:"method"`
	ChunkSize   int64     `json:"chunkSize,string"`
	Offset      int64     `json:"offset,string"`
	ExpiresAt   time.Time `json:"uploadExpiresAt"`
}

// Relative paths are always same-origin. Never construct public URLs from Host.
func address(base, id string, size int64, d media.Destination) *uploadAddress {
	if d.Session == nil && d.Ticket == "" {
		return nil
	}
	base += "/" + id
	out := &uploadAddress{Offset: d.Offset, Mode: storage.Proxy, Method: http.MethodPut, CompleteURL: base + "/complete", ExpiresAt: d.ExpiresAt}
	if d.Session != nil {
		out.Mode = storage.Direct
		if d.Offset < size {
			out.URL = d.Session.URL
		}
		out.ChunkSize = d.Session.ChunkSize
	} else {
		out.URL = base + "/content/" + d.Ticket
		out.ChunkSize = storage.ChunkSize
	}
	return out
}

func (a *API) beginFile(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in media.UploadRequest
	if !decode(w, r, &in) {
		return
	}
	a.transfer(w, r, func(ctx context.Context) {
		u, err := a.Media.BeginFile(ctx, s.ID, pathID(r), in)
		if err != nil {
			failure(w, err)
			return
		}
		success(w, struct {
			media.Upload
			*uploadAddress
		}{u, address(r.URL.Path, in.ClientID, in.Size, u.Destination)})
	})
}

func avatarID(r *http.Request) int64 {
	if chi.URLParam(r, "id") == "" {
		return 0
	}
	if id := pathID(r); id > 0 {
		return id
	}
	return -1
}

func (a *API) beginAvatar(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var in media.UploadRequest
	if !decode(w, r, &in) {
		return
	}
	cid := avatarID(r)
	a.transfer(w, r, func(ctx context.Context) {
		u, err := a.Media.BeginAvatar(ctx, s, cid, in)
		if err != nil {
			avatarFailure(w, "begin", err)
			return
		}
		// A lost PUT or complete response makes the client repeat this POST.
		if u.State == "current" {
			a.avatarResult(ctx, w, s, cid, u.State)
			return
		}
		success(w, struct {
			media.AvatarUpload
			*uploadAddress
		}{u, address(r.URL.Path, in.ClientID, in.Size, u.Destination)})
	})
}

// Single sequential ranges use the same Content-Range format as Graph.
func readChunk(r *http.Request) (media.Chunk, error) {
	n := r.ContentLength
	if n > storage.ChunkSize {
		return media.Chunk{}, media.ErrTooLarge
	}
	if n <= 0 || len(r.Header.Values("Content-Range")) > 1 || r.Header.Get("Content-Encoding") != "" {
		return media.Chunk{}, core.ErrInvalid
	}
	part := media.Chunk{Body: r.Body, Total: n, Length: n}
	if value := r.Header.Get("Content-Range"); value != "" {
		raw, ok := strings.CutPrefix(value, "bytes ")
		indices, total, _ := strings.Cut(raw, "/")
		start, end, _ := strings.Cut(indices, "-")
		part.Start = number(start, -1)
		part.Total = number(total, -1)
		last := number(end, -1)
		if !ok || part.Start < 0 || last < part.Start || last >= part.Total || last-part.Start != n-1 {
			return media.Chunk{}, core.ErrInvalid
		}
	}
	return part, nil
}

func progress(w http.ResponseWriter, d media.Destination) {
	w.Header().Set("Upload-Offset", strconv.FormatInt(d.Offset, 10))
	respond(w, http.StatusAccepted, map[string]any{"data": map[string]any{"state": "uploading", "offset": strconv.FormatInt(d.Offset, 10), "uploadExpiresAt": d.ExpiresAt}, "requestId": w.Header().Get("X-Request-ID")})
}

func (a *API) putFile(w http.ResponseWriter, r *http.Request, s auth.Session) {
	chunk, err := readChunk(r)
	if err != nil {
		failure(w, err)
		return
	}
	a.transfer(w, r, func(ctx context.Context) {
		u, err := a.Media.PutFile(ctx, s.ID, pathID(r), chi.URLParam(r, "upload"), chi.URLParam(r, "ticket"), chunk)
		if err == nil && u.State == "uploading" {
			progress(w, u.Destination)
			return
		}
		uploadResponse(w, u, err)
	})
}

func (a *API) putAvatar(w http.ResponseWriter, r *http.Request, s auth.Session) {
	chunk, err := readChunk(r)
	if err != nil {
		failure(w, err)
		return
	}
	cid := avatarID(r)
	a.transfer(w, r, func(ctx context.Context) {
		d, err := a.Media.PutAvatar(ctx, s, cid, chi.URLParam(r, "upload"), chi.URLParam(r, "ticket"), chunk)
		if err != nil {
			avatarFailure(w, "put", err)
			return
		}
		if d.Ticket != "" {
			progress(w, d)
			return
		}
		a.avatarResult(ctx, w, s, cid, "")
	})
}

func (a *API) completeFile(w http.ResponseWriter, r *http.Request, s auth.Session) {
	a.transfer(w, r, func(ctx context.Context) {
		u, err := a.Media.CompleteFile(ctx, s.ID, pathID(r), chi.URLParam(r, "upload"))
		uploadResponse(w, u, err)
	})
}

func (a *API) completeAvatar(w http.ResponseWriter, r *http.Request, s auth.Session) {
	cid := avatarID(r)
	a.transfer(w, r, func(ctx context.Context) {
		if err := a.Media.CompleteAvatar(ctx, s, cid, chi.URLParam(r, "upload")); err != nil {
			avatarFailure(w, "complete", err)
			return
		}
		a.avatarResult(ctx, w, s, cid, "")
	})
}

func (a *API) avatarResult(ctx context.Context, w http.ResponseWriter, s auth.Session, cid int64, state string) {
	if cid > 0 {
		group, err := a.Conversations.Summary(ctx, s.ID, cid)
		if err != nil {
			failure(w, err)
			return
		}
		success(w, struct {
			conversation.Summary
			State string `json:"state,omitempty"`
		}{group, state})
		return
	}
	profile, err := a.Users.Profile(ctx, s.ID)
	if err != nil {
		failure(w, err)
		return
	}
	profile.Online = a.Hub.Online(s.ID)
	success(w, struct {
		user.User
		State string `json:"state,omitempty"`
	}{profile, state})
}
