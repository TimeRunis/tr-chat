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

// 10 MiB is an integer multiple of the 320 KiB Graph fragment size.
const ChunkSize int64 = 10 << 20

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
	var problems []string
	for _, field := range []struct{ name, value string }{
		{"tenantId", b.Tenant}, {"clientId", b.Client}, {"driveId", b.Drive}, {"folderId", b.Folder},
	} {
		v := field.value
		if field.name == "folderId" && v == "" {
			continue
		}
		if strings.TrimSpace(v) == "" {
			problems = append(problems, "缺少 "+field.name)
		} else if strings.TrimSpace(v) != v || strings.ContainsAny(v, "/?#\\") || v == "." || v == ".." {
			problems = append(problems, field.name+" 需要填写 ID，不能填写网址或路径")
		}
	}
	if _, err := b.clientSecret(); err != nil {
		problems = append(problems, err.Error())
	}
	if len(problems) != 0 {
		return nil, errors.New(strings.Join(problems, "，"))
	}
	drive := "https://graph.microsoft.com/v1.0/drives/" + url.PathEscape(b.Drive)
	folder := drive + "/root"
	if b.Folder != "" {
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
		return "", errors.New("无法连接 Microsoft Entra，请检查网络和代理")
	}
	defer res.Body.Close()
	var v struct {
		Token    string `json:"access_token"`
		Lifetime int64  `json:"expires_in"`
		Codes    []int  `json:"error_codes"`
	}
	err = decodeResponse(res, &v)
	if res.StatusCode != http.StatusOK || err != nil || v.Token == "" || v.Lifetime <= 0 {
		return "", authError(res.StatusCode, v.Codes)
	}
	g.token = v.Token
	g.refresh = time.Now().Add(time.Duration(v.Lifetime-60) * time.Second)
	return g.token, nil
}

// Only surface known error codes. Entra's error_description can contain identifiers.
func authError(status int, codes []int) error {
	if status == http.StatusTooManyRequests || status >= 500 {
		return fmt.Errorf("Microsoft Entra 暂时不可用 (HTTP %d)，请稍后重试", status)
	}
	if status == http.StatusOK {
		return errors.New("Microsoft Entra 未返回有效的访问令牌")
	}
	hints := map[int]string{
		7000215: "客户端机密无效，请将机密的值填入 clientSecret，勿填写机密 ID",
		7000222: "客户端机密已过期，请更新 clientSecret",
		700016:  "找不到应用，请核对 clientId 和 tenantId",
		90002:   "找不到租户，请核对 tenantId",
	}
	if len(codes) > 0 {
		if hint, ok := hints[codes[0]]; ok {
			return fmt.Errorf("Microsoft Entra 认证失败 (HTTP %d, AADSTS%d)，%s", status, codes[0], hint)
		}
	}
	return fmt.Errorf("Microsoft Entra 认证失败 (HTTP %d)，请核对 tenantId、clientId 和 clientSecret", status)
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

// Bodies are replayable sections of the bounded upload spool.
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
		if method == "GET" && length > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+length-1))
			req.Header.Set("Accept-Encoding", "identity")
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
			return nil, errors.New("SharePoint 网络请求失败，请检查网络和代理")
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
			return nil, fmt.Errorf("SharePoint 暂时不可用，请稍后重试 (HTTP %d)", res.StatusCode)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}
