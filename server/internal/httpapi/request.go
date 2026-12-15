package httpapi

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"

	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/go-chi/chi/v5"
)

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	d.DisallowUnknownFields()
	if media != "application/json" || d.Decode(dst) != nil || d.Decode(&struct{}{}) != io.EOF {
		failure(w, core.ErrInvalid)
		return false
	}
	return true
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

func pathID(r *http.Request) int64 { return number(chi.URLParam(r, "id"), 0) }
func pageSize(q url.Values) int64  { return number(q.Get("limit"), core.DefaultPageSize) }
