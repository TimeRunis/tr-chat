package httpapi

import (
	"context"
	"net/http"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
)

func (a *API) listStickers(w http.ResponseWriter, r *http.Request, s auth.Session) {
	q := r.URL.Query()
	page, err := a.Media.Stickers(r.Context(), s.ID, number(q.Get("cursor"), 0), pageSize(q))
	if err != nil {
		failure(w, err)
		return
	}
	success(w, page)
}

func (a *API) saveSticker(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var req struct {
		SourceFileID string `json:"sourceFileId"`
	}
	if !decode(w, r, &req) {
		return
	}
	a.transfer(w, r, func(ctx context.Context) {
		item, err := a.Media.SaveSticker(ctx, s.ID, number(req.SourceFileID, 0))
		if err != nil {
			failure(w, err)
			return
		}
		success(w, item)
	})
}

func (a *API) stickerContent(w http.ResponseWriter, r *http.Request, s auth.Session) {
	a.transfer(w, r, func(ctx context.Context) {
		content, err := a.Media.DownloadSticker(ctx, s.ID, pathID(r))
		writeContent(w, content, err)
	})
}

func (a *API) deleteSticker(w http.ResponseWriter, r *http.Request, s auth.Session) {
	a.removeFavorites(w, r, s, []int64{pathID(r)})
}

func (a *API) deleteStickers(w http.ResponseWriter, r *http.Request, s auth.Session) {
	var req struct {
		IDs []string `json:"stickerIds"`
	}
	if !decode(w, r, &req) {
		return
	}
	ids := make([]int64, len(req.IDs))
	for i, id := range req.IDs {
		ids[i] = number(id, 0)
	}
	a.removeFavorites(w, r, s, ids)
}

func (a *API) removeFavorites(w http.ResponseWriter, r *http.Request, s auth.Session, ids []int64) {
	n, err := a.Media.RemoveStickers(r.Context(), s.ID, ids)
	if err != nil {
		failure(w, err)
		return
	}
	success(w, map[string]int64{"removed": n})
}
