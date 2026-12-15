package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ResumableDriver can resume the second leg of a proxied upload. The caller
// must durably store the private session before the driver sends any bytes.
type ResumableDriver interface {
	PutResumable(context.Context, Ref, io.ReaderAt, int64, func(UploadSession) error) (Ref, error)
}

var ErrSessionGone = errors.New("upload session expired or completed")

// A session may outlive its original expiry as Graph accepts more fragments.
// The pre-authorized URL is the source of truth for the next offset.
func (g *graph) Progress(ctx context.Context, session UploadSession, size int64) (int64, time.Time, error) {
	var status struct {
		Next    []string  `json:"nextExpectedRanges"`
		Expires time.Time `json:"expirationDateTime"`
	}
	res, err := g.request(ctx, http.MethodGet, session.URL, false, nil, 0, 0, 0)
	if err != nil {
		return 0, time.Time{}, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 404, 410:
		return 0, time.Time{}, ErrSessionGone
	case 401, 403:
		if !session.ExpiresAt.After(time.Now()) {
			return 0, time.Time{}, ErrSessionGone
		}
	}
	if res.StatusCode != 200 || decodeResponse(res, &status) != nil || len(status.Next) != 1 || status.Expires.IsZero() {
		return 0, time.Time{}, fmt.Errorf("invalid SharePoint upload progress (HTTP %d)", res.StatusCode)
	}
	if !status.Expires.After(time.Now()) {
		return 0, time.Time{}, ErrSessionGone
	}
	start, end, ok := strings.Cut(status.Next[0], "-")
	pos, err := strconv.ParseInt(start, 10, 64)
	if !ok || err != nil || pos < 0 || pos >= size || end != "" && end != strconv.FormatInt(size-1, 10) {
		return 0, time.Time{}, errors.New("unexpected SharePoint resume range")
	}
	return pos, status.Expires, nil
}

func (g *graph) PutResumable(ctx context.Context, ref Ref, src io.ReaderAt, size int64, save func(UploadSession) error) (Ref, error) {
	if !validGraphKey(ref.Key) || size < 1 {
		return Ref{}, ErrMismatch
	}
	if size <= ChunkSize {
		return g.Put(ctx, ref.Key, src, size)
	}
	if ref.Session != nil {
		pos, _, err := g.Progress(ctx, *ref.Session, size)
		if err == nil {
			return g.sendParts(ctx, ref.Key, ref.Session.URL, src, pos, size)
		}
		if !errors.Is(err, ErrSessionGone) {
			return Ref{}, err
		}
		// The last response may have been lost after Graph committed the file.
		info, err := g.Inspect(ctx, ref.Key, size)
		if err == nil {
			return info.Ref, nil
		}
		if !errors.Is(err, ErrPending) {
			return Ref{}, err
		}
	}
	session, err := g.Begin(ctx, ref.Key)
	if err != nil {
		return Ref{}, err
	}
	if err = save(session); err != nil {
		g.Cancel(session)
		return Ref{}, err
	}
	return g.sendParts(ctx, ref.Key, session.URL, src, 0, size)
}

// Cancel only this unpublished session. Another attempt may own the same key.
func (g *graph) Cancel(session UploadSession) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if resp, err := g.request(ctx, "DELETE", session.URL, false, nil, 0, 0, 0); err == nil {
		resp.Body.Close()
	}
}
