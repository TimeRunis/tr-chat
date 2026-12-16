package storage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

const (
	Direct = "direct"
	Proxy  = "proxy"
	Auto   = "auto"
)

var (
	ErrPending  = errors.New("upload not committed")
	ErrMismatch = errors.New("stored file does not match reservation")
)

// UploadSession is scoped to a single random object. Keep it out of message DTOs.
type UploadSession struct {
	URL       string    `json:"uploadUrl"`
	ExpiresAt time.Time `json:"expirationDateTime"`
	ChunkSize int64     `json:"chunkSize,string"`
}

type Metadata struct {
	Ref           Ref
	MediaType     string
	Width, Height int
}

// DirectDriver is optional. Local storage only implements Driver.
type DirectDriver interface {
	Driver
	Begin(context.Context, string) (UploadSession, error)
	Cancel(UploadSession)
	Progress(context.Context, UploadSession, int64) (int64, time.Time, error)
	Inspect(context.Context, string, int64) (Metadata, error)
	Link(context.Context, Ref, int64) (string, error)
	ThumbnailLink(context.Context, Ref, int) (string, error)
}

type TransferPolicy struct {
	Mode            string `json:"mode"`
	DirectThreshold Size   `json:"directThreshold,omitempty"`
}

func (p *TransferPolicy) resolve(kind string) error {
	if p.Mode == "" {
		p.Mode = Direct
		if kind == "local" {
			p.Mode = Proxy
		}
	}
	if kind == "local" && p.Mode != Proxy {
		return errors.New("本地存储仅支持 proxy")
	}
	switch p.Mode {
	case Direct, Proxy:
	case Auto:
		if p.DirectThreshold <= 0 {
			return errors.New("auto 模式需要正数 directThreshold，例如 10MB")
		}
	default:
		return errors.New("mode 只能为 direct、proxy 或 auto")
	}
	return nil
}

func (p TransferPolicy) UsesDirect(size int64) bool {
	return p.Mode == Direct || p.Mode == Auto && size >= int64(p.DirectThreshold)
}

func validLink(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func (g *graph) createSession(ctx context.Context, key string) (UploadSession, error) {
	payload := strings.NewReader(`{"item":{"@microsoft.graph.conflictBehavior":"fail"}}`)
	res, err := g.request(ctx, "POST", g.byPath(key)+":/createUploadSession", true, payload, 0, payload.Size(), 0)
	if err != nil {
		return UploadSession{}, err
	}
	defer res.Body.Close()
	var session UploadSession
	if res.StatusCode != http.StatusOK || decodeResponse(res, &session) != nil || !validLink(session.URL) {
		return UploadSession{}, fmt.Errorf("createUploadSession failed (HTTP %d)", res.StatusCode)
	}
	session.ChunkSize = ChunkSize
	return session, nil
}

func (g *graph) Begin(ctx context.Context, key string) (UploadSession, error) {
	if !validGraphKey(key) {
		return UploadSession{}, ErrMismatch
	}
	if _, err := g.ensureFolder(ctx, path.Dir(key)); err != nil {
		return UploadSession{}, err
	}
	session, err := g.createSession(ctx, key)
	if err == nil && !session.ExpiresAt.After(time.Now()) {
		return UploadSession{}, errors.New("missing or expired upload session")
	}
	return session, err
}

// Inspect resolves the reserved path independently of the client's PUT response.
func (g *graph) Inspect(ctx context.Context, key string, size int64) (Metadata, error) {
	if !validGraphKey(key) {
		return Metadata{}, ErrMismatch
	}
	// Use the default driveItem, as in Link. Some providers omit media
	// properties when $select is used. Never persist a returned download URL.
	res, err := g.request(ctx, "GET", g.byPath(key), true, nil, 0, 0, 0)
	if err != nil {
		return Metadata{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return Metadata{}, ErrPending
	}
	var item struct {
		driveItem
		Name  string
		File  *struct{ MimeType string }
		Image struct{ Width, Height int }
	}
	if res.StatusCode != 200 || decodeResponse(res, &item) != nil {
		return Metadata{}, errors.New("cannot inspect uploaded file")
	}
	if item.ID == "" || item.File == nil || item.Name != path.Base(key) || item.Size != size {
		return Metadata{}, ErrMismatch
	}
	return Metadata{Ref: Ref{Key: key, Item: item.ID, ETag: item.ETag}, MediaType: strings.ToLower(item.File.MimeType), Width: item.Image.Width, Height: item.Image.Height}, nil
}

// LinkError only carries local diagnostic labels. Never include a Graph
// response body, a signed URL or an object identifier.
type LinkError struct {
	Stage  string
	Status int
	Reason string
}

func (e *LinkError) Error() string {
	return fmt.Sprintf("SharePoint %s: %s (status %d)", e.Stage, e.Reason, e.Status)
}

func (g *graph) Link(ctx context.Context, ref Ref, size int64) (string, error) {
	if ref.Item == "" || !validGraphKey(ref.Key) {
		return "", ErrMismatch
	}
	// With $select, Graph can return 200 for a video but omit its download
	// URL even when explicitly selected. Use the default driveItem response.
	res, err := g.request(ctx, "GET", g.item(ref), true, nil, 0, 0, 0)
	if err != nil {
		return "", &LinkError{"metadata", 0, "request_failed"}
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return "", &LinkError{"metadata", res.StatusCode, "unexpected_status"}
	}
	var item struct {
		driveItem
		URL string `json:"@microsoft.graph.downloadUrl"`
	}
	err = decodeResponse(res, &item)
	res.Body.Close()
	switch {
	case err != nil:
		return "", &LinkError{"metadata", res.StatusCode, "invalid_json"}
	case item.ID != ref.Item:
		return "", &LinkError{"metadata", res.StatusCode, "item_mismatch"}
	case item.Size != size:
		return "", &LinkError{"metadata", res.StatusCode, "size_mismatch"}
	case item.URL == "":
		return g.contentLink(ctx, ref)
	case !validLink(item.URL):
		return "", &LinkError{"metadata", res.StatusCode, "invalid_url"}
	}
	return item.URL, nil
}

// Graph /content returns the same preauthenticated URL in Location. The
// Graph client stops at the redirect so the file stays on the direct path.
func (g *graph) contentLink(ctx context.Context, ref Ref) (string, error) {
	res, err := g.request(ctx, "GET", g.item(ref)+"/content", true, nil, 0, 0, 0)
	if err != nil {
		return "", &LinkError{"content", 0, "request_failed"}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusFound && res.StatusCode != http.StatusTemporaryRedirect {
		return "", &LinkError{"content", res.StatusCode, "unexpected_status"}
	}
	link := res.Header.Get("Location")
	if !validLink(link) {
		return "", &LinkError{"content", res.StatusCode, "invalid_location"}
	}
	return link, nil
}

func (g *graph) ThumbnailLink(ctx context.Context, ref Ref, edge int) (string, error) {
	if ref.Item == "" || !validGraphKey(ref.Key) {
		return "", ErrMismatch
	}
	variant := fmt.Sprintf("c%dx%d", edge, edge)
	res, err := g.request(ctx, "GET", g.item(ref)+"/thumbnails?$select="+variant+",large", true, nil, 0, 0, 0)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 202, 204, 404, 415:
		return "", ErrNoThumbnail
	case 200:
	default:
		return "", errors.New("cannot get thumbnail metadata")
	}
	var list struct {
		Value []map[string]struct{ URL string }
	}
	if decodeResponse(res, &list) != nil {
		return "", errors.New("invalid thumbnail metadata")
	}
	for _, set := range list.Value {
		for _, k := range []string{variant, "large"} {
			if link := set[k].URL; validLink(link) {
				return link, nil
			}
		}
	}
	return "", ErrNoThumbnail
}

func (s *Stores) DirectThumbnail(ctx context.Context, d DirectDriver, ref Ref, mediaType string) (string, error) {
	if s.thumbnails == nil || formats[mediaType].suffix == "" {
		return "", ErrNoThumbnail
	}
	ctx, cancel := context.WithTimeout(ctx, s.thumbnails.timeout)
	defer cancel()
	return d.ThumbnailLink(ctx, ref, s.thumbnails.cfg.MaxEdge)
}
