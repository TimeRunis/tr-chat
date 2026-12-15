package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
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

func (b Backend) clientSecret() (string, error) {
	if b.Secret != "" && b.SecretEnv != "" {
		return "", errors.New("clientSecret 和 clientSecretEnv 只能配置一项")
	}
	if b.SecretEnv != "" {
		value := os.Getenv(b.SecretEnv)
		if strings.TrimSpace(value) == "" {
			return "", errors.New("未设置 SharePoint 应用密钥环境变量")
		}
		return value, nil
	}
	if strings.TrimSpace(b.Secret) == "" {
		return "", errors.New("请配置 SharePoint 应用密钥 clientSecret 或 clientSecretEnv")
	}
	return b.Secret, nil
}

func newGraph(b Backend) (*graph, error) {
	for _, v := range []string{b.Tenant, b.Client, b.Drive} {
		if strings.TrimSpace(v) == "" || strings.ContainsAny(v, "/?#\\") || v == "." || v == ".." {
			return nil, errors.New("请配置 tenantId、clientId 和 driveId")
		}
	}
	if _, err := b.clientSecret(); err != nil {
		return nil, err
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
	secret, err := g.cfg.clientSecret()
	if err != nil {
		return "", err
	}
	form := url.Values{
		"client_id": {g.cfg.Client}, "client_secret": {secret},
		"scope": {"https://graph.microsoft.com/.default"}, "grant_type": {"client_credentials"},
	}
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
