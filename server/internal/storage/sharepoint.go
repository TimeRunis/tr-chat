package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Microsoft Graph v1.0, public cloud. Pre-authorized URLs get a separate
// request with no Authorization header and never leave this package.
const chunkSize int64 = 10 << 20

type graph struct {
	cfg           Backend
	client        *http.Client
	drive, folder string
	mu            sync.Mutex
	token         string
	refresh       time.Time
}

func newGraph(b Backend) (*graph, error) {
	for _, v := range []string{b.Tenant, b.Client, b.Drive, b.SecretEnv} {
		if strings.TrimSpace(v) == "" || strings.ContainsAny(v, "/?#\\") || v == "." || v == ".." {
			return nil, errors.New("请配置 tenantId、clientId、driveId 和 clientSecretEnv")
		}
	}
	if os.Getenv(b.SecretEnv) == "" {
		return nil, errors.New("未设置 SharePoint 应用密钥环境变量")
	}
	drive := "https://graph.microsoft.com/v1.0/drives/" + url.PathEscape(b.Drive)
	folder := drive + "/root"
	if b.Folder != "" {
		if strings.ContainsAny(b.Folder, "/?#\\") || b.Folder == "." || b.Folder == ".." {
			return nil, errors.New("folderId 应为文档库文件夹 ID")
		}
		folder = drive + "/items/" + url.PathEscape(b.Folder)
	}
	return &graph{cfg: b, drive: drive, folder: folder, client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (g *graph) access(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.token != "" && time.Now().Before(g.refresh) {
		return g.token, nil
	}
	form := url.Values{"client_id": {g.cfg.Client}, "client_secret": {os.Getenv(g.cfg.SecretEnv)}, "scope": {"https://graph.microsoft.com/.default"}, "grant_type": {"client_credentials"}}
	endpoint := "https://login.microsoftonline.com/" + url.PathEscape(g.cfg.Tenant) + "/oauth2/v2.0/token"
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := g.client.Do(req)
	if err != nil {
		return "", errors.New("Entra ID request failed")
	}
	defer res.Body.Close()
	var v struct {
		Token    string `json:"access_token"`
		Lifetime int64  `json:"expires_in"`
	}
	if res.StatusCode != 200 || decodeResponse(res, &v) != nil || v.Token == "" || v.Lifetime <= 0 {
		return "", fmt.Errorf("Entra ID token unavailable (HTTP %d)", res.StatusCode)
	}
	g.token = v.Token
	g.refresh = time.Now().Add(time.Duration(v.Lifetime-60) * time.Second)
	return g.token, nil
}

func decodeResponse(res *http.Response, v any) error {
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(v)
}

func retryDelay(header string, attempt int) time.Duration {
	if sec, err := strconv.ParseUint(header, 10, 30); err == nil {
		return time.Duration(sec) * time.Second
	}
	if at, err := http.ParseTime(header); err == nil {
		return max(time.Until(at), 0)
	}
	return time.Second << attempt
}

// Bodies are replayable sections of the bounded multipart spool.
func (g *graph) request(ctx context.Context, method, endpoint string, authorized bool, src io.ReaderAt, offset, length, total int64) (*http.Response, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (authorized && u.Host != "graph.microsoft.com") {
		return nil, errors.New("invalid Graph URL")
	}
	for attempt := 0; ; attempt++ {
		var body io.Reader
		if src != nil {
			body = io.NewSectionReader(src, offset, length)
		}
		req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
		if err != nil {
			return nil, errors.New("invalid Graph request")
		}
		if src != nil {
			req.ContentLength = length
			req.Header.Set("Content-Type", "application/octet-stream")
			if method == "POST" {
				req.Header.Set("Content-Type", "application/json")
			}
			if total > 0 {
				req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+length-1, total))
			}
		}
		var bearer string
		if authorized {
			bearer, err = g.access(ctx)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		res, err := g.client.Do(req)
		if err != nil {
			return nil, errors.New("SharePoint network request failed")
		}
		if attempt == 0 && authorized && res.StatusCode == 401 {
			res.Body.Close()
			g.mu.Lock()
			if g.token == bearer {
				g.token = ""
			}
			g.mu.Unlock()
			continue
		}
		if attempt >= 2 || res.StatusCode != 429 && res.StatusCode != 503 {
			return res, nil
		}
		res.Body.Close()
		delay := retryDelay(res.Header.Get("Retry-After"), attempt)
		if delay > 30*time.Second {
			return nil, errors.New("SharePoint throttled")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}

func (g *graph) item(ref Ref) string {
	if ref.Item != "" {
		return g.drive + "/items/" + url.PathEscape(ref.Item)
	}
	return g.byPath(ref.Key)
}

func (g *graph) byPath(key string) string {
	parts := strings.Split(key, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return g.folder + ":/" + strings.Join(parts, "/")
}

// An existing date directory needs one GET regardless of its depth.
// Only a missing directory requires checking parents.
func (g *graph) ensureFolder(ctx context.Context, dir string) (string, error) {
	if dir == "." {
		return g.folder, nil
	}
	endpoint := g.byPath(dir)
	res, err := g.request(ctx, "GET", endpoint, true, nil, 0, 0, 0)
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusNotFound {
		return g.folderResult(res)
	}
	res.Body.Close()
	parent, err := g.ensureFolder(ctx, path.Dir(dir))
	if err != nil {
		return "", err
	}
	data, _ := json.Marshal(map[string]any{"name": path.Base(dir), "folder": struct{}{}, "@microsoft.graph.conflictBehavior": "fail"})
	res, err = g.request(ctx, "POST", parent+"/children", true, bytes.NewReader(data), 0, int64(len(data)), 0)
	if err != nil {
		return "", err
	}
	if res.StatusCode == http.StatusConflict {
		// Another upload may have created the same directory. Verify it is a folder.
		res.Body.Close()
		res, err = g.request(ctx, "GET", endpoint, true, nil, 0, 0, 0)
		if err != nil {
			return "", err
		}
	}
	return g.folderResult(res)
}

func (g *graph) folderResult(res *http.Response) (string, error) {
	defer res.Body.Close()
	var item struct {
		ID     string    `json:"id"`
		Folder *struct{} `json:"folder"`
	}
	if (res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated) || decodeResponse(res, &item) != nil || item.ID == "" || item.Folder == nil {
		return "", fmt.Errorf("SharePoint folder unavailable (HTTP %d)", res.StatusCode)
	}
	return g.drive + "/items/" + url.PathEscape(item.ID), nil
}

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
	if size <= chunkSize {
		res, err := g.request(ctx, "PUT", endpoint+":/content", true, src, 0, size, 0)
		if err != nil {
			return Ref{}, err
		}
		return result(res, key, size)
	}
	payload := strings.NewReader(`{"item":{"@microsoft.graph.conflictBehavior":"fail"}}`)
	res, err := g.request(ctx, "POST", endpoint+":/createUploadSession", true, payload, 0, payload.Size(), 0)
	if err != nil {
		return Ref{}, err
	}
	var session struct {
		URL string `json:"uploadUrl"`
	}
	err = decodeResponse(res, &session)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 || session.URL == "" {
		return Ref{}, fmt.Errorf("createUploadSession failed (HTTP %d)", res.StatusCode)
	}
	complete := false
	defer func() {
		if !complete {
			clean, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if resp, e := g.request(clean, "DELETE", session.URL, false, nil, 0, 0, 0); e == nil {
				resp.Body.Close()
			}
		}
	}()
	for pos := int64(0); pos < size; {
		n := min(chunkSize, size-pos)
		part, err := g.request(ctx, "PUT", session.URL, false, src, pos, n, size)
		if err != nil {
			return Ref{}, err
		}
		if part.StatusCode != 202 {
			ret, err := result(part, key, size)
			complete = err == nil
			return ret, err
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
	if !validGraphKey(ref.Key) || ref.Item == "" {
		return nil, os.ErrInvalid
	}
	res, err := g.request(ctx, "GET", g.item(ref)+suffix, true, nil, 0, 0, 0)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == 302 || res.StatusCode == 307 {
		res.Body.Close()
		res, err = g.request(ctx, "GET", res.Header.Get("Location"), false, nil, 0, 0, 0)
		if err != nil {
			return nil, err
		}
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
