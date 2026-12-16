package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

type driveItem struct {
	ID   string   `json:"id"`
	ETag string   `json:"eTag"`
	Size int64    `json:"size"`
	Next []string `json:"nextExpectedRanges"`
}

func result(res *http.Response, key string, size int64) (Ref, error) {
	defer res.Body.Close()
	var item driveItem
	if (res.StatusCode != 200 && res.StatusCode != 201) || decodeResponse(res, &item) != nil || item.ID == "" || item.Size != size {
		return Ref{}, fmt.Errorf("SharePoint upload failed or size mismatch (HTTP %d)", res.StatusCode)
	}
	return Ref{Key: key, Item: item.ID, ETag: item.ETag}, nil
}

func validGraphKey(key string) bool {
	if validKey(key) {
		return true
	}
	ext := path.Ext(key)
	for _, f := range formats {
		if f.suffix == ext {
			return validKey(strings.TrimSuffix(key, ext))
		}
	}
	return false
}

func (g *graph) Put(ctx context.Context, key string, src io.ReaderAt, size int64) (Ref, error) {
	if !validGraphKey(key) || size <= 0 {
		return Ref{}, os.ErrInvalid
	}
	if _, err := g.ensureFolder(ctx, path.Dir(key)); err != nil {
		return Ref{}, err
	}
	endpoint := g.byPath(key)
	if size <= ChunkSize {
		res, err := g.request(ctx, "PUT", endpoint+":/content", true, src, 0, size, 0)
		if err != nil {
			return Ref{}, err
		}
		return result(res, key, size)
	}
	session, err := g.createSession(ctx, key)
	if err != nil {
		return Ref{}, err
	}
	ref, err := g.sendParts(ctx, key, session.URL, src, 0, size)
	if err != nil {
		g.Cancel(session)
	}
	return ref, err
}

func (g *graph) sendParts(ctx context.Context, key, uploadURL string, src io.ReaderAt, pos, size int64) (Ref, error) {
	for pos < size {
		n := min(ChunkSize, size-pos)
		part, err := g.request(ctx, "PUT", uploadURL, false, src, pos, n, size)
		if err != nil {
			return Ref{}, err
		}
		if part.StatusCode != 202 {
			return result(part, key, size)
		}
		var progress driveItem
		err = decodeResponse(part, &progress)
		part.Body.Close()
		if err != nil || len(progress.Next) == 0 {
			return Ref{}, errors.New("missing SharePoint range")
		}
		start, _, ok := strings.Cut(progress.Next[0], "-")
		next, err := strconv.ParseInt(start, 10, 64)
		if !ok || err != nil || next != pos+n || next >= size {
			return Ref{}, errors.New("unexpected SharePoint range")
		}
		pos = next
	}
	return Ref{}, errors.New("incomplete SharePoint upload")
}

func (g *graph) content(ctx context.Context, ref Ref, suffix string) (*http.Response, error) {
	return g.readContent(ctx, ref, suffix, 0, 0)
}

func (g *graph) readContent(ctx context.Context, ref Ref, suffix string, start, length int64) (*http.Response, error) {
	if !validGraphKey(ref.Key) || ref.Item == "" {
		return nil, os.ErrInvalid
	}
	res, err := g.request(ctx, "GET", g.item(ref)+suffix, true, nil, start, length, 0)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == 302 || res.StatusCode == 307 {
		res.Body.Close()
		res, err = g.request(ctx, "GET", res.Header.Get("Location"), false, nil, start, length, 0)
		if err != nil {
			return nil, err
		}
	}
	if suffix == "/content" && res.StatusCode == http.StatusNotFound {
		res.Body.Close()
		return nil, os.ErrNotExist
	}
	return res, nil
}

func (g *graph) Open(ctx context.Context, ref Ref, size int64) (io.ReadCloser, error) {
	res, err := g.content(ctx, ref, "/content")
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 || res.ContentLength >= 0 && res.ContentLength != size {
		res.Body.Close()
		return nil, fmt.Errorf("SharePoint download failed (HTTP %d)", res.StatusCode)
	}
	return res.Body, nil
}

// Only retrieve the native rendition. Never fall back to downloading the original.
func (g *graph) thumbnail(ctx context.Context, ref Ref, _ int64, _ string, cfg ThumbnailConfig) ([]byte, error) {
	path := fmt.Sprintf("/thumbnails/0/c%dx%d/content", cfg.MaxEdge, cfg.MaxEdge)
	res, err := g.content(ctx, ref, path)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 200:
		if res.ContentLength > int64(cfg.MaxBytes) {
			return nil, ErrNoThumbnail
		}
		return io.ReadAll(io.LimitReader(res.Body, int64(cfg.MaxBytes)+1))
	case 202, 204, 404, 415:
		return nil, ErrNoThumbnail
	default:
		return nil, fmt.Errorf("SharePoint thumbnail failed (HTTP %d)", res.StatusCode)
	}
}

func (g *graph) Delete(ctx context.Context, ref Ref) error {
	if !validGraphKey(ref.Key) {
		return os.ErrInvalid
	}
	if ref.Session != nil {
		// Uploads may extend their expiry while transferring. Cancel before deleting by path.
		resp, err := g.request(ctx, "DELETE", ref.Session.URL, false, nil, 0, 0, 0)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != 204 && resp.StatusCode != 404 && resp.StatusCode != 410 && !(time.Now().After(ref.Session.ExpiresAt) && (resp.StatusCode == 401 || resp.StatusCode == 403)) {
			return fmt.Errorf("SharePoint cancel upload failed (HTTP %d)", resp.StatusCode)
		}
	}
	res, err := g.request(ctx, "DELETE", g.item(ref), true, nil, 0, 0, 0)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 204 && res.StatusCode != 404 {
		return fmt.Errorf("SharePoint delete failed (HTTP %d)", res.StatusCode)
	}
	return nil
}
